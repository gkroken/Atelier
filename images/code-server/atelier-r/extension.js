// Atelier: "R File" in File > New File (krarkode adds none): a new untitled editor in R.
"use strict";
const vscode = require("vscode");

exports.activate = function (context) {
  context.subscriptions.push(
    vscode.commands.registerCommand("atelier.r.newFile", async () => {
      const doc = await vscode.workspace.openTextDocument({ language: "r", content: "" });
      await vscode.window.showTextDocument(doc);
    })
  );
};

exports.deactivate = function () {};
