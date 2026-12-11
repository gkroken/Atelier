package ide

import "embed"

// code-server (VS Code in the browser), run as the session's own account.
//
// Why each piece is there (checked against codercom/code-server:4.145.2, Code 1.145.2):
//   - The image's entrypoint (fixuid, the "coder" user) is bypassed: the session runs as
//     the user's real account with a one-user /etc/passwd, like every IDE here.
//   - --auth none: Atelier's proxy is the gate, as for RStudio.
//   - StripPrefix: code-server uses relative URLs and expects a reverse proxy to remove
//     the path prefix. (--abs-proxy-base-path is only for code-server's own port
//     forwarding, not for serving code-server under a prefix.)
//   - A data folder per session (--user-data-dir), for the same reason as RStudio's
//     RSTUDIO_DATA_HOME: two VS Code instances writing one state database at once is not
//     supported. Extensions stay shared (--extensions-dir), and so do the user's
//     settings and keybindings: the session's copies are symlinks to the default
//     location, ~/.local/share/code-server/User, which is where existing settings live.
//   - Health: GET /healthz answers 200 once the server is up.
//   - Idle: code-server's protocol exchanges messages for as long as a tab is open, so
//     its traffic says nothing about the user. The Atelier activity extension
//     (codeserver_activity/, embedded below) records the user's real input in
//     /tmp/atelier-activity, and InputCheck reads it when the idle timer would suspend
//     the session. It is written into code-server's built-in extensions, never into the
//     home folder; it loads in Restricted Mode too (it declares untrusted-workspace
//     support: it only listens to events). Checked in Chromium through Atelier:
//     typing, clicks and terminal commands move the time; a background job rewriting
//     an open file and a quiet open tab don't.
var CodeServer = Definition{
	Name:       "code-server",
	Title:      "VS Code",
	Mark:       "{ }",
	Tint:       "#6B4FBB",
	Image:      "codercom/code-server:4.145.2",
	Port:       8080,
	Entrypoint: []string{"/bin/sh", "-c"},
	Cmd: []string{`set -eu
: "${ATELIER_SESSION_ID:?}" "${ATELIER_HOME:?}" "${ATELIER_PORT:?}" "${ATELIER_FOLDER:?}"
` + FolderCheck + `base="$ATELIER_HOME/.local/share/code-server"
data="$base/atelier/$ATELIER_SESSION_ID"
mkdir -p "$base/User" "$base/extensions" "$data/User"
[ -e "$base/User/settings.json" ] || printf '{}\n' > "$base/User/settings.json"
` + codeServerKeybindings + `
for f in settings.json keybindings.json; do
  ln -sfn "$base/User/$f" "$data/User/$f"
done
export ATELIER_USER_DATA_DIR="$data"
# When this container (re)started: a site image's hooks can tell what was saved before
# it (by a suspend) from what was written since (atelier-bccfcfd-F1).
ATELIER_STARTED=$(date +%s)
export ATELIER_STARTED
touch "$data/.started" # the same, for the Suspend step, which doesn't inherit it
exec /usr/bin/code-server \
  --bind-addr "0.0.0.0:$ATELIER_PORT" \
  --auth none \
  --disable-telemetry \
  --disable-update-check \
  --user-data-dir "$data" \
  --extensions-dir "$base/extensions" \
  "$ATELIER_FOLDER"`},
	StripPrefix: true,
	Health:      Health{Path: "/healthz", MaxStatus: 299},
	// The per-session user data folder (open editors, window state); settings,
	// keybindings and extensions are shared and stay (atelier-83f3ee9-N1).
	// VS Code itself needs no saving before a suspend: it writes a backup of every
	// unsaved editor (hot exit) under the session's --user-data-dir about a second after
	// typing stops, and that folder stays through suspend and resume, so the open
	// editors come back, an untitled file with its text. Edits to files on disk are
	// already saved by then: VS Code for the web auto-saves after a delay by default.
	// Proven by scripts/smoke.sh (bob's session, suspended by an admin); terminals and
	// running programs stop, which the confirmation says for every IDE.
	//
	// What a site image adds may need saving, though (images/code-server: the R
	// workspaces of its Ark sessions). So the Suspend step runs the image's
	// /usr/local/libexec/atelier/before-suspend, if it has one, with
	// ATELIER_USER_DATA_DIR, the session's data folder (also set for code-server and
	// everything it starts). If the hook fails, the suspend is refused and the session
	// keeps running. The built-in image has no hook: the step does nothing.
	Suspend: []string{"/bin/sh", "-c", `set -eu
: "${ATELIER_SESSION_ID:?}" "${ATELIER_HOME:?}"
h=/usr/local/libexec/atelier/before-suspend
[ -x "$h" ] || exit 0
ATELIER_USER_DATA_DIR="$ATELIER_HOME/.local/share/code-server/atelier/$ATELIER_SESSION_ID" exec "$h"`},
	SuspendKeeps: "Your open editors come back, including new files you haven't saved yet.",
	IdleSuspend:  true,
	// Still working (exit 1) while something runs that suspending would kill: a command
	// in a VS Code terminal, a job detached from one (the init adopted it), or a tmux
	// pane running a program. krarkode's R console and its idle kernel (tmux session
	// krarkode-ark) don't count; R running a program of its own does. pgrep is in the
	// image; a failure is busy. Checked against each of these in Chromium with the
	// images/code-server image (and its R).
	BusyCheck: []string{"/bin/sh", "-c", `set -u
# A command running in a VS Code terminal; krarkode's R console (its sidecar) is a
# prompt waiting for input, not a job.
for pty in $(pgrep -f -- '--type=ptyHost'); do
  for sh in $(pgrep -P "$pty"); do
    for c in $(pgrep -P "$sh"); do
      case $(cat "/proc/$c/comm" 2>/dev/null) in vscode-r-ark-s*) ;; *) exit 1 ;; esac
    done
  done
done
# Anything the init adopted besides code-server: a job detached from a terminal
# (nohup ... &), or a tmux server with something running in a pane. krarkode's R
# kernel sits in tmux session krarkode-ark (sh, then ark): busy only if R started a
# process of its own.
server=$(pgrep -o -P 1) || exit 1
for p in $(pgrep -P 1); do
  [ "$p" = "$server" ] && continue
  [ "$(cat "/proc/$p/comm" 2>/dev/null)" = "tmux: server" ] || exit 1
  for pane in $(tmux list-panes -a -F '#{pane_pid}:#{==:#{session_name},krarkode-ark}:#{pane_current_command}') ; do
    pid=${pane%%:*} rest=${pane#*:}
    if [ "${rest%%:*}" = 1 ]; then
      for k in $(pgrep -P "$pid"); do pgrep -P "$k" >/dev/null && exit 1; done
    else
      case ${rest#*:} in bash|sh|dash|zsh|fish) ;; *) exit 1 ;; esac
      pgrep -P "$pid" >/dev/null && exit 1
    fi
  done
done
exit 0`},
	// Prints the time of the user's last input; fails (so the session isn't suspended)
	// when the file is missing or holds anything but a number.
	// No file yet means no browser has opened the session (the extension writes on
	// connect): InputNone, but only when the extension is in this container. One
	// adopted from before it was added has none, and must not look unused.
	InputCheck: []string{"/bin/sh", "-c", `[ -e /tmp/atelier-activity ] || { [ -e ` + activityDir + `extension.js ] && exit 3; exit 1; }
t=$(head -c 16 /tmp/atelier-activity) && case $t in ''|*[!0-9]*) exit 2 ;; esac && echo "$t"`},
	Files: activityExtension(),
	Cleanup: []string{"/bin/sh", "-c", `set -eu
: "${ATELIER_SESSION_ID:?}" "${ATELIER_HOME:?}"
rm -rf -- "$ATELIER_HOME/.local/share/code-server/atelier/$ATELIER_SESSION_ID"`},
}

// activityDir is where code-server loads built-in extensions from.
const activityDir = "/usr/lib/code-server/lib/vscode/extensions/atelier.activity/"

//go:embed codeserver_activity/package.json codeserver_activity/extension.js
var activityFS embed.FS

func activityExtension() []File {
	var files []File
	for _, name := range []string{"package.json", "extension.js"} {
		b, err := activityFS.ReadFile("codeserver_activity/" + name)
		if err != nil {
			panic(err) // embedded: can't happen
		}
		files = append(files, File{Path: activityDir + name, Mode: 0o644, Content: b})
	}
	return files
}

func init() { register(CodeServer) }

// codeServerKeybindings fills a new user's keybindings.json ($base/User): the image's
// /usr/local/share/atelier/keybindings.json if it has one, else empty. "{}" is what an
// older Atelier wrote for a new user (no bindings, and not a valid keybindings file), so
// it counts as new, and so does a file still exactly as an earlier image wrote it (by
// sha256: krarkode 0.6.4's list, Ctrl keys only, which missed a Mac browser's Cmd keys);
// any other content is the user's and stays.
const codeServerKeybindings = `k="$base/User/keybindings.json"
was=$(sha256sum "$k" 2>/dev/null | cut -d' ' -f1)
if [ ! -e "$k" ] || [ "$(cat "$k")" = "{}" ] || [ "$was" = ` + keybindingsKrarkode064 + ` ]; then
  if [ -f /usr/local/share/atelier/keybindings.json ]; then cp /usr/local/share/atelier/keybindings.json "$k"; else printf '[]\n' > "$k"; fi
fi`

// keybindingsKrarkode064 is the sha256 of the keybindings.json images with krarkode 0.6.4
// wrote (its resources/vscode-r-keybindings.json).
const keybindingsKrarkode064 = "88280d858fea3a7b31b3fbb156e340ec9f59d049f9a9222e8ef3520d1feba98e"
