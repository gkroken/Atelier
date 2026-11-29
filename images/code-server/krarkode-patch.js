// Atelier's changes to krarkode (pinned in the Dockerfile), applied at image build:
//   node krarkode-patch.js <krarkode extension folder>
// Each edit must match exactly once, so a new krarkode version that moved the code
// fails the build rather than shipping half-patched. The aim is R in VS Code the way
// Positron does it: running R code just works.
//
// 1. Ark's log level defaults to warn, not "inherit" (Ark's info), which printed a
//    line into the R console for every request. Users can still set it.
// 2. Running R code with no Ark session starts one instead of asking. It is named
//    after the most recently saved workspace in this VS Code session, if any (saved
//    by Atelier before a suspend, and restored by the R profile when a session of that
//    name starts), and otherwise "R". If other sessions' workspaces were saved too, a
//    notification names them (atelier-bccfcfd-N1).
// 3. A session's console gets a terminal of its own. krarkode typed the console
//    command into whichever terminal was active, which could be the user's shell, or
//    a program running in it.
// 4. Code runs in the chosen session's console, not in whichever terminal is active.
// 5. Clicking into a session's console makes that session the active one (status
//    bar, variables, and where code runs), so with several sessions, code goes to the
//    one the user last had open.
"use strict";
const fs = require("fs");
const path = require("path");

const dir = process.argv[2];
if (!dir) {
  console.error("usage: node krarkode-patch.js <krarkode extension folder>");
  process.exit(2);
}

function edit(text, file, from, to) {
  const n = text.split(from).length - 1;
  if (n !== 1) {
    console.error(`krarkode-patch: expected one match in ${file}, found ${n}:\n${from}`);
    process.exit(1);
  }
  return text.replace(from, () => to);
}

// 1. package.json: the log level default.
const pkgFile = path.join(dir, "package.json");
const pkg = JSON.parse(fs.readFileSync(pkgFile, "utf8"));
let found = false;
for (const block of [].concat(pkg.contributes.configuration)) {
  const s = block && block.properties && block.properties["krarkode.ark.logLevel"];
  if (s) {
    s.default = "warn";
    found = true;
  }
}
if (!found) {
  console.error("krarkode-patch: krarkode.ark.logLevel not found in " + pkgFile);
  process.exit(1);
}
fs.writeFileSync(pkgFile, JSON.stringify(pkg, null, 2));

// 2-5. dist/extension.js (an ES module: t is vscode, n is fs, i is path).
const jsFile = path.join(dir, "dist", "extension.js");
let js = fs.readFileSync(jsFile, "utf8");

// 2. createSession takes an optional name (only from code: the palette passes none).
js = edit(js, jsFile,
  `t.commands.registerCommand("krarkode.createArkSession", () => this.createSession()), `,
  `t.commands.registerCommand("krarkode.createArkSession", (e) => this.createSession(e)), ` +
  // 5. Follow the active terminal.
  `t.window.onDidChangeActiveTerminal(async (x) => { let m = x && /^Ark Console: (.+)$/.exec(x.name); ` +
  `if (!m || vt() === m[1]) return; let s = (await bt()).find((e) => e.name === m[1]); s && this.setActiveSession(s); }), `);
js = edit(js, jsFile,
  `\tasync createSession() {\n\t\tlet e = await t.window.showInputBox({`,
  `\tasync createSession(e0) {\n\t\tlet e = typeof e0 == "string" && e0.trim() ? e0 : await t.window.showInputBox({`);
// 2. No session: start one, then carry on running the code.
js = edit(js, jsFile,
  `await t.window.showInformationMessage("No Ark sessions found. Create one now?", "Create", "Cancel") === "Create" && await t.commands.executeCommand("krarkode.createArkSession");\n\t\t\treturn;`,
  `if (await t.commands.executeCommand("krarkode.createArkSession", __atelierArkName()), __atelierOthersSaved(), e = await bt(), e.length === 0) return;`);
// 3. A console terminal of its own.
js = edit(js, jsFile,
  `let t = this.getActiveTerminalOrCreate(\`Ark Console: \${e.name}\`), n = Yt(`,
  `let t = __atelierNewConsole(e.name), n = Yt(`);
// 4. Run in the session's console.
js = edit(js, jsFile,
  `let i = this.getActiveTerminal();`,
  `let i = __atelierConsoleOf(r.name) || this.getActiveTerminal();`);

js += `
// Atelier (krarkode-patch.js)
// Workspaces saved by a suspend (before this container started), newest first.
function __atelierSaved() {
	try {
		const d = i.join(process.env.ATELIER_USER_DATA_DIR || "", "ark-workspaces"), started = Number(process.env.ATELIER_STARTED) * 1000;
		if (!process.env.ATELIER_USER_DATA_DIR || !(started > 0)) return [];
		return n.readdirSync(d).filter((f) => f.endsWith(".RData")).map((f) => [f.slice(0, -6), n.statSync(i.join(d, f)).mtimeMs])
			.filter((s) => s[1] < started && /^[A-Za-z0-9._-]+$/.test(s[0])).sort((a, b) => b[1] - a[1]).map((s) => s[0]);
	} catch { return []; }
}
function __atelierArkName() {
	return __atelierSaved()[0] || "R";
}
function __atelierOthersSaved() {
	const s = __atelierSaved().slice(1);
	s.length && t.window.showInformationMessage(\`Also saved when this session was suspended: \${s.join(", ")}. To get one back, run "Krarkode: Create Ark Session" with that name.\`);
}
function __atelierNewConsole(name) {
	const c = t.window.createTerminal({ name: \`Ark Console: \${name}\` });
	return c.show(!0), c;
}
function __atelierConsoleOf(name) {
	const c = t.window.terminals.filter((x) => x.name === \`Ark Console: \${name}\` && x.exitStatus === void 0).pop();
	return c && c.show(!0), c;
}
`;
fs.writeFileSync(jsFile, js);
console.log("krarkode-patch: applied");
