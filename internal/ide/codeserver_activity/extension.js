// Atelier activity (internal/ide/codeserver.go): records when the user last typed,
// clicked or ran something, so Atelier's idle timer can tell a person at work from a
// tab left open. code-server's own traffic never stops, so the proxy can't tell.
//
// It writes one number, the Unix time in seconds, to /tmp/atelier-activity in the
// session's container, at most every 10 seconds; the definition's InputCheck reads it.
// It reads no files and sends nothing anywhere. Only events a person causes count: a
// background job rewriting an open file changes the document, not the selection, so it
// doesn't.
"use strict";
const vscode = require("vscode");
const fs = require("fs");

const FILE = "/tmp/atelier-activity";
const EVERY = 10 * 1000;
let last = 0;

function mark() {
  const now = Date.now();
  if (now - last < EVERY) return;
  last = now;
  const tmp = FILE + "." + process.pid;
  try {
    fs.writeFileSync(tmp, Math.floor(now / 1000) + "\n", { mode: 0o600 });
    fs.renameSync(tmp, FILE); // whole or not at all for the reader
  } catch (e) {
    // Best effort: without the file, Atelier doesn't suspend the session.
  }
}

exports.activate = function (ctx) {
  mark(); // a browser connected: someone opened the tab
  const on = (event, f) => {
    if (event) ctx.subscriptions.push(event(f || mark));
  };
  const w = vscode.window;
  // Typing, clicking and commands move the cursor; kind is undefined when an
  // extension or a reload moves it.
  on(w.onDidChangeTextEditorSelection, (e) => { if (e.kind !== undefined) mark(); });
  on(w.onDidChangeWindowState, (s) => { if (s.focused) mark(); });
  on(w.onDidChangeActiveTextEditor);
  on(w.onDidChangeActiveNotebookEditor);
  on(w.onDidChangeNotebookEditorSelection);
  // Terminals: switching to one, the first keystroke, and every command run (shell
  // integration). Typing into a program in the terminal isn't seen here.
  on(w.onDidChangeActiveTerminal);
  on(w.onDidChangeTerminalState);
  on(w.onDidChangeTerminalShellIntegration);
  on(w.onDidStartTerminalShellExecution);
  on(vscode.debug.onDidStartDebugSession);
  on(vscode.tasks.onDidStartTask);
};

exports.deactivate = function () {};
