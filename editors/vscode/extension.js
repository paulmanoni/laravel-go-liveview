// Starts `live lsp` for HTML templates: completion of component tags and
// props, hover, go-to-definition and diagnostics, read from the Go
// structs of the workspace's module.
const vscode = require("vscode");
const { execFileSync } = require("child_process");
const { LanguageClient } = require("vscode-languageclient/node");

let client;

function serverCommand() {
  const configured = vscode.workspace.getConfiguration("liveview").get("command");
  if (configured && configured.length) return configured;
  try {
    execFileSync(process.platform === "win32" ? "where" : "which", ["live"], { stdio: "ignore" });
    return ["live", "lsp"];
  } catch {
    return ["go", "run", "github.com/paulmanoni/laravel-go-liveview/cmd/live@latest", "lsp"];
  }
}

function activate(context) {
  const [command, ...args] = serverCommand();
  const folder = vscode.workspace.workspaceFolders?.[0]?.uri.fsPath;
  const pattern = vscode.workspace.getConfiguration("liveview").get("templates");
  client = new LanguageClient(
    "liveview",
    "Go LiveView",
    { command, args, options: { cwd: folder } },
    {
      documentSelector: [{ scheme: "file", language: "html", pattern }],
      synchronize: { fileEvents: vscode.workspace.createFileSystemWatcher("**/*.go") },
    },
  );
  client.start().catch((err) => {
    vscode.window.showErrorMessage(
      `Go LiveView: could not start ${command} ${args.join(" ")}: ${err.message}. ` +
        "Install it with: go install github.com/paulmanoni/laravel-go-liveview/cmd/live@latest",
    );
  });
  context.subscriptions.push({ dispose: () => client && client.stop() });
}

function deactivate() {
  return client ? client.stop() : undefined;
}

module.exports = { activate, deactivate };
