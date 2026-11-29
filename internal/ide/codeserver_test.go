package ide

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The activity extension is complete, loads in Restricted Mode, and goes into
// code-server's built-in extensions, outside any home folder.
func TestActivityExtension(t *testing.T) {
	files := CodeServer.Files
	if len(files) != 2 {
		t.Fatalf("%d files", len(files))
	}
	var manifest struct {
		Name, Publisher, Main string
		ActivationEvents      []string
		ExtensionKind         []string
		Capabilities          struct {
			UntrustedWorkspaces struct{ Supported bool }
		}
	}
	byName := map[string][]byte{}
	for _, f := range files {
		if !strings.HasPrefix(f.Path, "/usr/lib/code-server/lib/vscode/extensions/") || strings.HasPrefix(f.Path, "/home") || f.Mode != 0o644 {
			t.Errorf("file %s mode %o", f.Path, f.Mode)
		}
		byName[filepath.Base(f.Path)] = f.Content
	}
	if err := json.Unmarshal(byName["package.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Main != "./extension.js" || byName["extension.js"] == nil || !manifest.Capabilities.UntrustedWorkspaces.Supported ||
		len(manifest.ExtensionKind) != 1 || manifest.ExtensionKind[0] != "workspace" {
		t.Errorf("manifest %+v", manifest)
	}
	js := string(byName["extension.js"])
	for _, want := range []string{`const FILE = "/tmp/atelier-activity"`, "onDidChangeTextEditorSelection", "e.kind !== undefined", "onDidStartTerminalShellExecution", "renameSync"} {
		if !strings.Contains(js, want) {
			t.Errorf("extension.js lacks %q", want)
		}
	}
	if strings.Contains(js, "onDidChangeTextDocument") {
		t.Error("extension.js counts document changes, which a background job causes too")
	}
}

// InputCheck prints the recorded time, and fails for a missing, empty or garbled file.
func TestCodeServerInputCheck(t *testing.T) {
	file := filepath.Join(t.TempDir(), "activity")
	script := strings.ReplaceAll(CodeServer.InputCheck[2], "/tmp/atelier-activity", file)
	if script == CodeServer.InputCheck[2] {
		t.Fatal("InputCheck doesn't read /tmp/atelier-activity")
	}
	run := func() (string, error) {
		out, err := exec.Command(CodeServer.InputCheck[0], CodeServer.InputCheck[1], script).Output()
		return string(out), err
	}
	exitCode := func() int {
		_, err := run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		return 0
	}
	// No file: InputNone only when the extension is installed.
	if code := exitCode(); code == InputNone || code == 0 {
		t.Errorf("no file, no extension: exit %d, want a failure", code)
	}
	ext := t.TempDir() + "/"
	script = strings.ReplaceAll(script, activityDir, ext)
	if err := os.WriteFile(ext+"extension.js", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := exitCode(); code != InputNone {
		t.Errorf("no file, extension installed: exit %d, want %d", code, InputNone)
	}
	for _, c := range []struct{ content, want string }{
		{"1795946499\n", "1795946499\n"},
		{"1795946499", "1795946499\n"},
		{"", ""},
		{"\n", ""},
		{"17959x6499\n", ""},
		{"1795946499 extra\n", ""},
		{"$(touch /tmp/x)", ""},
	} {
		if err := os.WriteFile(file, []byte(c.content), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := run()
		if c.want == "" && err == nil {
			t.Errorf("%q: printed %q, exit 0; want a failure", c.content, out)
		}
		if c.want != "" && (err != nil || out != c.want) {
			t.Errorf("%q: %q, %v; want %q", c.content, out, err, c.want)
		}
	}
}
