// Quarto (quarto.quarto) runs an R cell by calling the R extension's r.runSelection
// with the cell's code, and only if an extension with the R extension's ID is there.
// Atelier's VS Code image has krarkode (Ark) instead, so this stands in for it: the
// code goes to krarkode's Console, as Positron sends Quarto cells to its console.
// Without a string (Quarto's "run selection"), krarkode runs the editor's selection.
const vscode = require("vscode");

exports.activate = (context) => {
  context.subscriptions.push(
    vscode.commands.registerCommand("r.runSelection", (code) =>
      vscode.commands.executeCommand("krarkode.runSelection", typeof code === "string" ? code : undefined),
    ),
  );
};

exports.deactivate = () => {};
