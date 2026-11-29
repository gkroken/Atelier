// Package ide holds the IDE definitions (ADR-0008). A definition is data: which port the
// IDE listens on, how to start it, how it wants the /s/<id>/ prefix handled, and how to
// tell it is up. Everything IDE-specific lives in one file per IDE here; the launcher and
// proxy read these fields and know nothing else about any IDE.
//
// Per-session values (the user name, the URL prefix, the port) reach the start command
// only through environment variables (see SessionEnv), never by pasting them into the command.
// So a definition's Entrypoint and Cmd are fixed strings, and a user name with shell
// metacharacters in it can't change what a "sh -c" script runs.
package ide

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Definition describes one IDE.
type Definition struct {
	// Name is the stable identifier stored with sessions, e.g. "rstudio".
	Name string
	// Title is what users see in the New Session dialog.
	Title string
	// Mark is the short monogram shown beside Title (ui-spec §2: no vendor logos).
	Mark string
	// Tint is the colour of the Mark's tile, "#rrggbb": a muted hue per IDE, so the
	// tiles tell IDEs apart at a glance (always beside the IDE's name).
	Tint string
	// Image is the image sessions use until admins publish their own (ADR-0014, spine
	// #7). It must already be on the host (ADR-0004).
	Image string
	// Port is the port the IDE listens on inside the container.
	Port int
	// Entrypoint and Cmd start the IDE. Fixed strings; read per-session values from the
	// variables SessionEnv sets.
	Entrypoint []string
	Cmd        []string
	// Env is extra fixed environment, "KEY=value".
	Env []string
	// StripPrefix: the proxy removes /s/<id> before forwarding, and the IDE is told the
	// prefix (through $ATELIER_PREFIX) so it can put it back on redirects and cookies.
	// False: the IDE expects the full path, prefix included.
	StripPrefix bool
	// Health is how the launcher tells the IDE is up after start.
	Health Health
	// Cleanup, if set, runs in the session's container, as its account and with the
	// same variables as Cmd, when the session is quit and before the container goes:
	// it removes what the definition keeps per session in the home (a per-session data
	// folder keyed on $ATELIER_SESSION_ID). A fixed command, like Cmd. A failure is
	// logged and doesn't stop the quit.
	Cleanup []string
	// Suspend, if set, runs in the session's container, as its account, before the
	// container is stopped to suspend the session (ADR-0010): it saves what the IDE
	// would lose (RStudio: the R workspace) and returns once that is on disk. Bounded.
	// If it fails, the suspend is refused and the session stays running
	// (atelier-0740cf8-N1).
	Suspend []string
	// SuspendKeeps tells users, before they suspend, what of their in-memory work is
	// kept, and what to do first, in whole sentences: the confirmation shows it as it
	// is. Claim only what a live test has shown. Empty: nothing in memory is kept.
	SuspendKeeps string
	// Idle detection (docs/design/idle.md). IdleSuspend turns the idle timer on for
	// this IDE; it stays false until a live validation has measured the IDE's
	// background traffic and CPU and set the two fields below from what it found.
	// It needs a Suspend step or a BusyCheck: nobody is there to see what an idle
	// suspend loses, so something must refuse while the IDE is still working.
	IdleSuspend bool
	// BusyCheck, if set, runs in the session's container, as its account, before an
	// idle suspend only (never before the Suspend button): a non-zero exit means the
	// IDE is still working (a kernel running, a terminal command), so the idle suspend
	// is skipped and the idle clock starts again, as when a Suspend step refuses.
	// Bounded and read-only.
	BusyCheck []string
	// InputCheck, if set, says the IDE's own traffic tells nothing about whether anyone
	// is using it (code-server's protocol keeps exchanging messages while the tab is
	// open), so the proxy's activity doesn't count for it. Instead, when the idle timer
	// would suspend the session, InputCheck runs in its container, as its account, and
	// prints the Unix time (seconds) of the user's last input; the idle clock moves to
	// that time. Exit status 3 (InputNone) means no input has been recorded since the
	// container started (no browser has opened it yet): the clock stays where it is,
	// so a session nobody opened suspends a timeout after it started. If it fails
	// otherwise, or prints anything else, the session isn't suspended (a broken check
	// must never suspend someone at work). Bounded and read-only.
	InputCheck []string
	// Files are written into the container after it is created and before it starts
	// (for example an extension the IDE loads). Never under the home folder.
	Files []File
	// Background are path prefixes, relative to the session's root like Health.Path,
	// of requests the IDE makes on its own (its polling): they aren't user activity.
	// "GET /api/contents" limits an entry to one method, for an IDE that polls and
	// saves under the same path.
	Background []string
	// KeepaliveBytes is the most websocket data from the browser in a minute that is
	// still only heartbeats; more is user activity.
	KeepaliveBytes int
}

// Health is an HTTP check against the IDE's port. Path is relative to the session's root,
// like a path after /s/<id>; for a definition that doesn't strip the prefix, the launcher
// puts /s/<id> in front, so the check reaches the IDE the way the proxy would.
type Health struct {
	Path string
	// MaxStatus is the highest HTTP status that counts as up. An IDE that redirects to
	// its sign-in or main page while starting answers 302, which means the server is up.
	MaxStatus int
}

// Params are the per-session values a definition's start command may use.
type Params struct {
	// SessionID is the session's stable ID. Unlike Prefix, it never changes for the life
	// of the session, so definitions key per-session state on it.
	SessionID string
	User      string // the account's name, as in the container's /etc/passwd
	Home      string // the home folder inside the container
	Prefix    string // the session's URL prefix, "/s/<id>", no trailing slash
	// Folder is where the IDE opens, relative to Home ("" for Home itself), as
	// CleanFolder returns it. Definitions read $ATELIER_FOLDER, the absolute path.
	Folder string
}

// ExitNoFolder is the exit code a definition's Cmd uses when $ATELIER_FOLDER isn't a
// folder the user can open (FolderCheck); the launcher tells the user so.
const ExitNoFolder = 66

// FolderCheck is the line every definition's Cmd runs after its guards, as the user in the
// container: home folders are private, so only there can Atelier see the folder. It is
// a check for the user's sake, not a boundary: the container sees only the user's home
// (ADR-0006), whatever the folder says.
const FolderCheck = `[ -d "$ATELIER_FOLDER" ] && [ -x "$ATELIER_FOLDER" ] || { echo "atelier: no folder $ATELIER_FOLDER" >&2; exit 66; }
`

// MaxFolderLen bounds a folder path, in bytes.
const MaxFolderLen = 1024

// ErrFolder: a folder path CleanFolder refuses.
var ErrFolder = errors.New("folder path not allowed")

// CleanFolder turns what a user typed for a folder in their home into the clean
// relative path Params.Folder wants: a leading "~/" or "/" and trailing slashes are
// dropped, and "" or "~" is the home itself. It refuses "..", control characters and
// over-long paths. Whether the folder exists is for FolderCheck.
func CleanFolder(s string) (string, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "~")
	s = strings.Trim(s, "/")
	if s == "" || s == "." {
		return "", nil
	}
	if len(s) > MaxFolderLen || strings.IndexFunc(s, unicode.IsControl) >= 0 || !utf8.ValidString(s) {
		return "", ErrFolder
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", ErrFolder
		}
	}
	return path.Clean(s), nil
}

// SessionEnv returns the full environment for a session: the definition's own entries, then
// the per-session ones. USER and HOME are set because programs inside look them up
// (RStudio's auth-none signs in as $USER). Later entries win in Docker, so the
// per-session values can't be overridden by the definition. It refuses Params that
// don't pass Validate: a definition keys per-session state on these values, and an
// empty or odd one would quietly put two sessions on the same state.
func (d Definition) SessionEnv(p Params) ([]string, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	env := append([]string(nil), d.Env...)
	return append(env,
		"USER="+p.User,
		"HOME="+p.Home,
		"ATELIER_SESSION_ID="+p.SessionID,
		"ATELIER_USER="+p.User,
		"ATELIER_HOME="+p.Home,
		"ATELIER_PREFIX="+p.Prefix,
		"ATELIER_FOLDER="+path.Join(p.Home, p.Folder),
		"ATELIER_PORT="+strconv.Itoa(d.Port),
	), nil
}

var (
	// sessionIDRE: lowercase letters and digits only, so the ID is safe as one path
	// segment (no "/", "..", or empty). Atelier's own IDs are 26 base32 characters.
	sessionIDRE = regexp.MustCompile(`^[a-z0-9]{8,64}$`)
	// userRE: POSIX portable user-name characters plus "@" (SSSD fully qualified names).
	// No ":" or newline, so the name is safe in a passwd line, and no "/".
	userRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._@-]{0,63}$`)
	// prefixRE: one or more "/segment", no trailing slash.
	prefixRE = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)
)

// PasswdSafe reports whether s can be one field of an /etc/passwd or /etc/group line:
// no ":" (the field separator) and no control characters (a newline would start a new
// entry). User and group names meet a stricter rule (ValidName); this is the rule for
// the home folder, and the minimum any field in those files must meet.
func PasswdSafe(s string) bool {
	for _, r := range s {
		if r == ':' || r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// ValidName reports whether name is allowed as a user or group name: it ends up in the
// container's /etc/passwd and /etc/group, in paths, and in environment variables.
func ValidName(name string) bool { return userRE.MatchString(name) && PasswdSafe(name) }

// Validate checks every field. Each one ends up in an environment variable that a
// definition may use in a path, so each must be present and unable to escape.
func (p Params) Validate() error {
	if !sessionIDRE.MatchString(p.SessionID) {
		return fmt.Errorf("session ID %q: want 8-64 lowercase letters or digits", p.SessionID)
	}
	if !ValidName(p.User) {
		return fmt.Errorf("user name %q not allowed", p.User)
	}
	if !path.IsAbs(p.Home) || path.Clean(p.Home) != p.Home || p.Home == "/" {
		return fmt.Errorf("home %q: want an absolute, clean path below /", p.Home)
	}
	if !PasswdSafe(p.Home) {
		return fmt.Errorf("home %q: contains \":\" or a control character", p.Home)
	}
	if f, err := CleanFolder(p.Folder); err != nil || f != p.Folder {
		return fmt.Errorf("folder %q: want a clean path inside the home", p.Folder)
	}
	if !prefixRE.MatchString(p.Prefix) {
		return fmt.Errorf("prefix %q: want /segment[/segment...] with no trailing slash", p.Prefix)
	}
	for _, seg := range strings.Split(p.Prefix[1:], "/") {
		if seg == "." || seg == ".." {
			return fmt.Errorf("prefix %q has a %q segment", p.Prefix, seg)
		}
	}
	return nil
}

// InputNone is the InputCheck exit status for "no input recorded yet".
const InputNone = 3

// File is a file a definition puts into its containers (Definition.Files).
type File struct {
	Path    string // absolute, outside the home folder
	Mode    int64  // permission bits
	Content []byte
}

var registry = map[string]Definition{}

func register(d Definition) {
	if _, dup := registry[d.Name]; dup {
		panic("ide: duplicate definition " + d.Name)
	}
	registry[d.Name] = d
}

// Lookup returns the definition named name.
func Lookup(name string) (Definition, error) {
	d, ok := registry[name]
	if !ok {
		return Definition{}, fmt.Errorf("unknown IDE %q", name)
	}
	return d, nil
}

// Names lists the registered IDEs, sorted.
func Names() []string {
	out := make([]string, 0, len(registry))
	for n := range registry {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
