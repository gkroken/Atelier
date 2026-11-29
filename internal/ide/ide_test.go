package ide

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestRegistry(t *testing.T) {
	if got := Names(); !slices.Equal(got, []string{"code-server", "jupyterlab", "rstudio"}) {
		t.Errorf("Names = %v", got)
	}
	d, err := Lookup("rstudio")
	if err != nil || d.Name != "rstudio" {
		t.Fatalf("Lookup = %+v, %v", d, err)
	}
	if _, err := Lookup("positron"); err == nil {
		t.Error("Lookup of an unknown IDE succeeded")
	}
}

// Every definition must be complete enough for the launcher and proxy to use it.
func TestDefinitionsAreComplete(t *testing.T) {
	for _, name := range Names() {
		d, _ := Lookup(name)
		t.Run(name, func(t *testing.T) {
			// The tint goes into a style attribute, so it must be exactly a colour.
			if !regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`).MatchString(d.Tint) {
				t.Errorf("Tint %q is not #rrggbb", d.Tint)
			}
			if d.Title == "" || d.Image == "" || len(d.Cmd) == 0 {
				t.Errorf("missing Title, Image or Cmd: %+v", d)
			}
			if d.Port < 1024 || d.Port > 65535 {
				t.Errorf("port %d: want an unprivileged port (sessions have no capabilities)", d.Port)
			}
			if !strings.HasPrefix(d.Health.Path, "/") || d.Health.MaxStatus < 200 || d.Health.MaxStatus > 499 {
				t.Errorf("health check %+v", d.Health)
			}
			// The idle timer suspends without anyone there to see what is lost, so only
			// through a save step (docs/design/idle.md), and only with the IDE's own polling
			// measured: Background paths are relative to the session root.
			if d.IdleSuspend && len(d.Suspend) == 0 && len(d.BusyCheck) == 0 {
				t.Error("IdleSuspend without a Suspend step or BusyCheck: nothing refuses while the IDE is working")
			}
			for _, b := range d.Background {
				if m, path, ok := strings.Cut(b, " "); ok {
					if !slices.Contains([]string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}, m) {
						t.Errorf("Background %q: unknown method %q", b, m)
					}
					b = path
				}
				if !strings.HasPrefix(b, "/") || len(b) < 2 || strings.Contains(b, " ") {
					t.Errorf("Background %q: want a path under the session root", b)
				}
			}
			if d.KeepaliveBytes < 0 {
				t.Errorf("KeepaliveBytes %d", d.KeepaliveBytes)
			}
		})
	}
}

// The start command is fixed text: per-session values come in only as environment
// variables. Today's definitions are literals, so this holds by construction; the test
// guards a future definition that builds its command with fmt.Sprintf or similar
// (atelier-10f7686-N3).
func TestStartCommandsAreFixed(t *testing.T) {
	p := Params{SessionID: "abcdefghijklmnopqrstuvwxyz", User: "alice", Home: "/home/x", Prefix: "/s/abcdefghijklmnopqrstuvwxyz"}
	for _, name := range Names() {
		d, _ := Lookup(name)
		t.Run(name, func(t *testing.T) {
			for _, part := range append(append([]string(nil), d.Entrypoint...), d.Cmd...) {
				for _, v := range []string{p.SessionID, p.User, p.Prefix, "/s/"} {
					if strings.Contains(part, v) {
						t.Errorf("start command contains per-session value %q", v)
					}
				}
			}
			env, err := d.SessionEnv(p)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(env, "ATELIER_USER="+p.User) || !slices.Contains(env, "ATELIER_PREFIX="+p.Prefix) {
				t.Errorf("Env = %v", env)
			}
		})
	}
}

// Per-session variables come last, so a definition's fixed Env can't override them
// (Docker keeps the last value of a repeated key).
func TestSessionEnvWins(t *testing.T) {
	d := Definition{Port: 9000, Env: []string{"USER=root", "ATELIER_PREFIX=/"}}
	env, err := d.SessionEnv(Params{SessionID: "sid12345", User: "alice", Home: "/home/alice", Prefix: "/s/abc"})
	if err != nil {
		t.Fatal(err)
	}
	last := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		last[k] = v
	}
	want := map[string]string{"ATELIER_SESSION_ID": "sid12345", "USER": "alice", "HOME": "/home/alice", "ATELIER_USER": "alice",
		"ATELIER_HOME": "/home/alice", "ATELIER_PREFIX": "/s/abc", "ATELIER_PORT": "9000"}
	for k, v := range want {
		if last[k] != v {
			t.Errorf("%s = %q, want %q", k, last[k], v)
		}
	}
}

// Every Params field ends up where a definition may use it in a path or a passwd line;
// each of these must be refused (atelier-9a20127-F1).
func TestSessionEnvRefusesBadParams(t *testing.T) {
	good := Params{SessionID: "abcdefghijklmnopqrstuvwxyz", User: "alice", Home: "/home/alice", Prefix: "/s/abcdefghijklmnopqrstuvwxyz"}
	if _, err := RStudio.SessionEnv(good); err != nil {
		t.Fatalf("good params refused: %v", err)
	}
	for _, ok := range []func(*Params){
		func(p *Params) { p.User = "alice@corp.example.com" },
		func(p *Params) { p.User = "First.Last" },
	} {
		p := good
		ok(&p)
		if _, err := RStudio.SessionEnv(p); err != nil {
			t.Errorf("%+v refused: %v", p, err)
		}
	}
	for name, mod := range map[string]func(*Params){
		"empty session ID":    func(p *Params) { p.SessionID = "" },
		"dotdot session ID":   func(p *Params) { p.SessionID = "../x" },
		"slash in session ID": func(p *Params) { p.SessionID = "abcdefgh/ijkl" },
		"short session ID":    func(p *Params) { p.SessionID = "abc" },
		"upper session ID":    func(p *Params) { p.SessionID = "ABCDEFGHIJKL" },
		"empty user":          func(p *Params) { p.User = "" },
		"colon in user":       func(p *Params) { p.User = "a:0:0" },
		"newline in user":     func(p *Params) { p.User = "a\nroot" },
		"shell in user":       func(p *Params) { p.User = "x'; rm -rf / #" },
		"slash in user":       func(p *Params) { p.User = "a/b" },
		"backslash in user":   func(p *Params) { p.User = `CORP\alice` },
		"empty home":          func(p *Params) { p.Home = "" },
		"relative home":       func(p *Params) { p.Home = "home/alice" },
		"unclean home":        func(p *Params) { p.Home = "/home/alice/../bob" },
		"root home":           func(p *Params) { p.Home = "/" },
		"colon in home":       func(p *Params) { p.Home = "/home/a:b" },
		"newline in home":     func(p *Params) { p.Home = "/home/a\nroot" },
		"tab in home":         func(p *Params) { p.Home = "/home/a\tb" },
		"DEL in home":         func(p *Params) { p.Home = "/home/a\x7fb" },
		"empty prefix":        func(p *Params) { p.Prefix = "" },
		"trailing slash":      func(p *Params) { p.Prefix = "/s/abc/" },
		"dotdot prefix":       func(p *Params) { p.Prefix = "/s/.." },
		"query in prefix":     func(p *Params) { p.Prefix = "/s/abc?x" },
		"relative prefix":     func(p *Params) { p.Prefix = "s/abc" },
	} {
		t.Run(name, func(t *testing.T) {
			p := good
			mod(&p)
			if env, err := RStudio.SessionEnv(p); err == nil {
				t.Errorf("SessionEnv(%+v) = %v, want an error", p, env)
			}
		})
	}
}

// The RStudio script itself stops on an empty per-session variable, before it creates
// anything, in case something ever builds the environment without SessionEnv.
func TestRStudioScriptStopsOnEmptySessionID(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	cmd := exec.Command("sh", "-c", RStudio.Cmd[0])
	cmd.Env = []string{"ATELIER_SESSION_ID=", "ATELIER_USER=alice", "ATELIER_HOME=/nonexistent",
		"ATELIER_PREFIX=/s/x", "ATELIER_PORT=8787", "PATH=/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("script succeeded with an empty session ID: %s", out)
	}
	if !strings.Contains(string(out), "ATELIER_SESSION_ID") {
		t.Errorf("script failed, but not on the session ID guard: %s", out)
	}
}

// Each definition that keeps a folder per session in the home removes it at quit, and
// only it: other sessions' folders and the shared settings stay. The cleanup runs here
// with sh, as it would in the container (atelier-83f3ee9-N1).
func TestCleanupRemovesOnlyItsSessionsFolder(t *testing.T) {
	folders := map[string]string{ // definition -> its per-session folder, under the home
		"rstudio":     ".local/share/rstudio/atelier",
		"code-server": ".local/share/code-server/atelier",
	}
	for _, name := range Names() {
		d, _ := Lookup(name)
		keepsPerSession := strings.Contains(strings.Join(d.Cmd, " "), "$ATELIER_SESSION_ID")
		folder, known := folders[name]
		if keepsPerSession != known || keepsPerSession != (d.Cleanup != nil) {
			t.Errorf("%s: per-session state %v, cleanup %v, in this test %v", name, keepsPerSession, d.Cleanup != nil, known)
			continue
		}
		if d.Cleanup == nil {
			continue
		}
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			mine, other := "aaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbb"
			for _, p := range []string{folder + "/" + mine + "/User", folder + "/" + other, ".config/shared"} {
				if err := os.MkdirAll(filepath.Join(home, p), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			run := func(id string) error {
				c := exec.Command(d.Cleanup[0], d.Cleanup[1:]...)
				c.Env = []string{"ATELIER_SESSION_ID=" + id, "ATELIER_HOME=" + home, "PATH=/usr/bin:/bin"}
				return c.Run()
			}
			// Without a session ID it stops, rather than remove every session's folder.
			if err := run(""); err == nil {
				t.Error("cleanup ran without a session ID")
			}
			if _, err := os.Stat(filepath.Join(home, folder)); err != nil {
				t.Fatalf("an empty session ID removed the parent folder: %v", err)
			}
			if err := run(mine); err != nil {
				t.Fatalf("cleanup: %v", err)
			}
			if _, err := os.Stat(filepath.Join(home, folder, mine)); !os.IsNotExist(err) {
				t.Errorf("the session's folder is still there: %v", err)
			}
			for _, p := range []string{folder + "/" + other, ".config/shared"} {
				if _, err := os.Stat(filepath.Join(home, p)); err != nil {
					t.Errorf("%s went too: %v", p, err)
				}
			}
			// Quitting twice, or a session that never made its folder: still fine.
			if err := run(mine); err != nil {
				t.Errorf("cleanup with the folder already gone: %v", err)
			}
		})
	}
}

func TestCleanFolder(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "~": "", "~/": "", "/": "", " . ": "", "projects": "projects", "~/projects/thesis/": "projects/thesis",
		"/projects": "projects", "a//b/./c": "a/b/c", "Prosjekter/år 2026": "Prosjekter/år 2026", "a:b": "a:b",
	} {
		if got, err := CleanFolder(in); err != nil || got != want {
			t.Errorf("CleanFolder(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"..", "../bob", "a/../../b", "~/../bob", "a/..", "a\nb", "a\x00b", "bad\xff", strings.Repeat("x", MaxFolderLen+1)} {
		if _, err := CleanFolder(in); !errors.Is(err, ErrFolder) {
			t.Errorf("CleanFolder(%q) accepted", in)
		}
	}
	p := Params{SessionID: "abcdefgh", User: "alice", Home: "/home/alice", Prefix: "/s/abcdefgh", Folder: "a/../b"}
	if _, err := RStudio.SessionEnv(p); err == nil {
		t.Error("SessionEnv took an unclean folder")
	}
	p.Folder = "projects"
	if env, err := RStudio.SessionEnv(p); err != nil || !slices.Contains(env, "ATELIER_FOLDER=/home/alice/projects") {
		t.Errorf("env %v, %v", env, err)
	}
	p.Folder = ""
	if env, _ := RStudio.SessionEnv(p); !slices.Contains(env, "ATELIER_FOLDER=/home/alice") {
		t.Errorf("no folder: env %v", env)
	}
}

// FolderCheck, run with sh: a folder passes; a missing folder, a file, or a folder the
// user can't enter exits with ExitNoFolder.
func TestFolderCheck(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	if !strings.Contains(FolderCheck, "exit "+strconv.Itoa(ExitNoFolder)) {
		t.Fatal("FolderCheck doesn't exit with ExitNoFolder")
	}
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "ok"), 0o755)
	os.Mkdir(filepath.Join(dir, "locked"), 0o600)
	os.WriteFile(filepath.Join(dir, "file"), nil, 0o644)
	for name, want := range map[string]int{"ok": 0, "missing": ExitNoFolder, "file": ExitNoFolder, "locked": ExitNoFolder} {
		if name == "locked" && os.Geteuid() == 0 {
			continue // root enters anything
		}
		cmd := exec.Command("sh", "-c", FolderCheck+"exit 0")
		cmd.Env = []string{"ATELIER_FOLDER=" + filepath.Join(dir, name), "PATH=/usr/bin:/bin"}
		err := cmd.Run()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		if code != want {
			t.Errorf("%s: exit %d, want %d", name, code, want)
		}
	}
}

// Every built-in definition runs FolderCheck and opens in $ATELIER_FOLDER.
func TestDefinitionsOpenTheFolder(t *testing.T) {
	for _, d := range []Definition{RStudio, CodeServer, JupyterLab} {
		if !strings.Contains(d.Cmd[0], FolderCheck) || !strings.Contains(d.Cmd[0], `"${ATELIER_FOLDER:?}"`) {
			t.Errorf("%s doesn't check the folder", d.Name)
		}
	}
}
