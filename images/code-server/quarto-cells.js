// Atelier: lets Quarto's Run Cell send R and Python cells to krarkode's Console.
//
// Quarto (quarto.quarto) runs an R cell only through the R extension (its ID,
// r.runSelection) and a Python cell only through the Jupyter extension (its ID,
// jupyter.execSelectionInteractive); without them it says "requires the R/Jupyter
// extension". This edits Quarto's bundle so that an R cell always goes to krarkode's
// Console (krarkode.runSelection), even with the R extension installed: krarkode's
// Console is the R (the user's decision of 2026-12-11), and the R extension would run
// it in a terminal of its own. A Python cell goes to krarkode
// (krarkode.runPythonSelection) when the Jupyter extension isn't installed, and to
// Jupyter, as Quarto always did, when it is. A stand-in extension with those IDs
// would do it without editing Quarto, but it is then built in, and VS Code refuses to
// install the real extension over a built-in one: users couldn't get notebooks.
//
// The bundle is minified, and the Quarto version is pinned (Dockerfile), so each edit
// names the exact text it replaces and how often it occurs; if a new Quarto version
// differs, this fails the build instead of shipping a Quarto that half works.
//
//   node quarto-cells.js <quarto extension dir> <r: 0|1> <python: 0|1>
"use strict";
const fs = require("fs");
const path = require("path");

const [dir, r, python] = process.argv.slice(2);
const file = path.join(dir, "out", "main.js");
let js = fs.readFileSync(file, "utf8");

function edit(from, to, times) {
  const found = js.split(from).length - 1;
  if (found !== times) {
    console.error(`quarto-cells: expected ${times} of ${JSON.stringify(from)} in ${file}, found ${found}`);
    process.exit(1);
  }
  js = js.split(from).join(to);
}

// A helper next to the bundle's vscode import: whether the Jupyter extension is there.
edit(
  'var d1=require("vscode")',
  'var d1=require("vscode"),' +
    '__atelierJupyter=()=>!!d1.extensions.getExtension("ms-toolsai.jupyter")',
  1,
);

if (r === "1") {
  // R cells (and Python cells in a knitr document, through reticulate).
  edit(
    'requiredExtension:["REditorSupport.r","Ikuyadeu.r"]',
    'requiredExtension:void 0',
    2,
  );
  edit(
    'd1.commands.executeCommand("r.runSelection"',
    'd1.commands.executeCommand("krarkode.runSelection"',
    3,
  );
}

if (r === "1" && python === "1") {
  // Python cells (the same executor serves Stata, which stays as it was).
  edit(
    'var OL=e=>({language:e,requiredExtension:["ms-toolsai.jupyter"]',
    'var OL=e=>({language:e,requiredExtension:e==="python"&&!__atelierJupyter()?void 0:["ms-toolsai.jupyter"]',
    1,
  );
  edit(
    'd1.commands.executeCommand("jupyter.execSelectionInteractive",',
    'd1.commands.executeCommand(e==="python"&&!__atelierJupyter()?"krarkode.runPythonSelection":"jupyter.execSelectionInteractive",',
    2,
  );
}

fs.writeFileSync(file, js);
console.log(`quarto-cells: ${file} edited (R ${r}, Python ${python})`);
