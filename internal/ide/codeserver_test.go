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

// Suspend runs a site image's before-suspend hook, if any, with the session's data
// folder; no hook is nothing to save, and the hook's failure refuses the suspend.
func TestCodeServerSuspendHook(t *testing.T) {
	if len(CodeServer.Suspend) != 3 {
		t.Fatalf("Suspend %q", CodeServer.Suspend)
	}
	dir := t.TempDir()
	hook := filepath.Join(dir, "before-suspend")
	script := strings.ReplaceAll(CodeServer.Suspend[2], "/usr/local/libexec/atelier/before-suspend", hook)
	if script == CodeServer.Suspend[2] {
		t.Fatal("Suspend doesn't run /usr/local/libexec/atelier/before-suspend")
	}
	run := func() (string, int) {
		cmd := exec.Command(CodeServer.Suspend[0], CodeServer.Suspend[1], script)
		cmd.Env = []string{"ATELIER_SESSION_ID=s1", "ATELIER_HOME=/home/u", "PATH=/usr/bin:/bin"}
		out, err := cmd.Output()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return string(out), ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), 0
	}
	if out, code := run(); code != 0 || out != "" {
		t.Errorf("no hook: %q, exit %d; want nothing, exit 0", out, code)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho \"$ATELIER_USER_DATA_DIR\"\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, code := run(); code != 3 || out != "/home/u/.local/share/code-server/atelier/s1\n" {
		t.Errorf("hook: %q, exit %d; want the data folder, exit 3", out, code)
	}
}

// A new user's keybindings are the image's, or empty; "{}" (an older Atelier's) counts as
// new; anything else is the user's and stays.
// list064 is the keybindings.json images with krarkode 0.6.4 wrote, byte for byte.
const list064 = "[\n  { \"key\": \"ctrl+enter\", \"command\": \"-r.runSelection\" },\n  { \"key\": \"ctrl+shift+s\", \"command\": \"-r.runSource\" },\n  { \"key\": \"alt+enter\", \"command\": \"-r.runSelectionRetainCursor\" },\n  { \"key\": \"ctrl+shift+enter\", \"command\": \"-r.runSourcewithEcho\" },\n  { \"key\": \"ctrl+alt+b\", \"command\": \"-r.runFromBeginningToLine\" },\n  { \"key\": \"ctrl+alt+e\", \"command\": \"-r.runFromLineToEnd\" }\n]\n"

func TestCodeServerKeybindings(t *testing.T) {
	const image = `[{"key":"ctrl+enter","command":"-r.runSelection"}]` + "\n"
	for _, c := range []struct {
		name, have string // have "" = no file
		imageHas   bool
		want       string
	}{
		{"new user, image has a list", "", true, image},
		{"new user, image has none", "", false, "[]\n"},
		{"older Atelier's {}", "{}\n", true, image},
		{"older Atelier's {}, image has none", "{}\n", false, "[]\n"},
		{"the user's own", `[{"key":"f5","command":"x"}]` + "\n", true, `[{"key":"f5","command":"x"}]` + "\n"},
		{"the user's empty list", "[]\n", true, "[]\n"},
		{"the user's comments", "// mine\n{}\n", true, "// mine\n{}\n"},
		{"krarkode 0.6.4's list, unedited", list064, true, image},
		{"krarkode 0.6.4's list, edited", list064 + "// mine\n", true, list064 + "// mine\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			base, imageFile := filepath.Join(dir, "base"), filepath.Join(dir, "image-keybindings.json")
			if err := os.MkdirAll(filepath.Join(base, "User"), 0o755); err != nil {
				t.Fatal(err)
			}
			k := filepath.Join(base, "User", "keybindings.json")
			if c.have != "" {
				if err := os.WriteFile(k, []byte(c.have), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if c.imageHas {
				if err := os.WriteFile(imageFile, []byte(image), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.ReplaceAll(codeServerKeybindings, "/usr/local/share/atelier/keybindings.json", imageFile)
			if out, err := exec.Command("sh", "-c", "set -eu\nbase="+base+"\n"+script).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			got, err := os.ReadFile(k)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("keybindings.json = %q, want %q", got, c.want)
			}
		})
	}
	if !strings.Contains(CodeServer.Cmd[0], codeServerKeybindings) {
		t.Error("the start script doesn't run codeServerKeybindings")
	}
}
