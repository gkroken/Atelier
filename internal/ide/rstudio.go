package ide

// RStudio Server (open source), one rserver per container (ADR-0008), run as the
// session's own account rather than as root.
//
// Why each piece is there (checked against rocker/rstudio:4.5, RStudio 2026.04.0):
//   - The stock image keeps rserver's database config and state in root-owned
//     /etc/rstudio and /var/lib/rstudio-server; run as a normal user, rserver exits on
//     "Permission denied". So the script writes a sqlite database config under /tmp and
//     points --database-config-file and --server-data-dir there.
//   - --auth-none=1: Atelier's proxy has already checked who the user is and that the
//     session is theirs; RStudio's own sign-in page would ask a second time. With
//     auth-none, rserver signs in as $USER, which Definition.SessionEnv sets.
//   - --server-user must be the account rserver runs as.
//   - --www-root-path: the proxy strips /s/<id> (StripPrefix), and rserver adds it back to
//     its redirects and cookie paths. This is Posit's documented way to run behind a
//     path prefix.
//   - RSTUDIO_DATA_HOME per session: open-source RStudio is one session per user, so
//     every rserver on the same home would pick the same
//     ~/.local/share/rstudio/sessions/active folder (open editors, environment,
//     suspended workspace) and two rsessions would write it at once
//     (atelier-10f7686-F1). Each session gets its own data folder, keyed by the session
//     ID. User settings in ~/.config/rstudio stay shared, as on Workbench. Cleanup
//     removes the folder when the session is quit (atelier-83f3ee9-N1).
//     SessionEnv refuses an empty or path-unsafe ID, and the script also stops on an
//     empty one rather than fall back to a shared folder (atelier-9a20127-F1).
//   - --www-address=0.0.0.0: the proxy reaches the container by its bridge IP.
//   - Health: rserver answers 302 (to its sign-in or main page) as soon as it is up.
//     The R session itself (rsession) starts on the first page load, about 2 s later on
//     the dev host; that is part of what the startup measurement times.
var RStudio = Definition{
	Name:       "rstudio",
	Title:      "RStudio",
	Mark:       "R",
	Tint:       "#3B6EA5",
	Image:      "rocker/rstudio:4.5",
	Port:       8787,
	Entrypoint: []string{"/bin/sh", "-c"},
	Cmd: []string{`set -eu
: "${ATELIER_SESSION_ID:?}" "${ATELIER_USER:?}" "${ATELIER_HOME:?}" "${ATELIER_PREFIX:?}" "${ATELIER_PORT:?}" "${ATELIER_FOLDER:?}"
` + FolderCheck + `mkdir -p /tmp/rstudio/db /tmp/rstudio/run /tmp/rstudio/conf
printf 'provider=sqlite\ndirectory=/tmp/rstudio/db\n' > /tmp/rstudio/database.conf
# R starts in the session's folder. RSTUDIO_CONFIG_DIR replaces /etc/rstudio as a
# whole, so the image's configuration is copied in first and kept as it is; only
# rsession.conf changes, with the image's own lines plus the folder
# (atelier-849dd77-F1). Files the user can't read are skipped: rserver runs as the
# user and could never read them either (rocker's database.conf is root-only, and
# Atelier passes its own with --database-config-file).
if [ -d /etc/rstudio ]; then cp -R /etc/rstudio/. /tmp/rstudio/conf/ 2>/dev/null || true; fi
{
  if [ -f /etc/rstudio/rsession.conf ]; then
    grep -v '^[[:space:]]*session-default-working-dir[[:space:]]*=' /etc/rstudio/rsession.conf || true
  fi
  printf 'session-default-working-dir=%s\n' "$ATELIER_FOLDER"
} > /tmp/rstudio/conf/rsession.conf.new
mv /tmp/rstudio/conf/rsession.conf.new /tmp/rstudio/conf/rsession.conf
# Logs go to stderr, the container's log, rather than files inside the container that
# nobody reads: an administrator can then see them when admin.showSessionOutput is on.
# Level info: starts, stops and errors, never debug detail. Except rsession's: its
# stderr is the user's R console, where info lines ("No keybindings/addins.json
# found in RSTUDIO_CONFIG_DIR") greeted every session; warnings and errors still show.
# The section is the program's log ID, with the user: a plain [@rsession] is ignored.
printf '[*]\nlog-level=info\nlogger-type=stderr\n\n[@rsession-%s]\nlog-level=warn\n' "$ATELIER_USER" > /tmp/rstudio/conf/logging.conf
export RSTUDIO_CONFIG_DIR=/tmp/rstudio/conf
export RSTUDIO_DATA_HOME="$ATELIER_HOME/.local/share/rstudio/atelier/$ATELIER_SESSION_ID"
exec /usr/lib/rstudio-server/bin/rserver \
  --server-daemonize=0 \
  --auth-none=1 \
  --server-user="$ATELIER_USER" \
  --server-data-dir=/tmp/rstudio/run \
  --database-config-file=/tmp/rstudio/database.conf \
  --www-address=0.0.0.0 \
  --www-port="$ATELIER_PORT" \
  --www-root-path="$ATELIER_PREFIX/"`},
	StripPrefix: true,
	Health:      Health{Path: "/", MaxStatus: 399},
	Cleanup: []string{"/bin/sh", "-c", `set -eu
: "${ATELIER_SESSION_ID:?}" "${ATELIER_HOME:?}"
rm -rf -- "$ATELIER_HOME/.local/share/rstudio/atelier/$ATELIER_SESSION_ID"`},
	// Suspend asks rserver to suspend its R sessions (each saves its workspace,
	// history and open documents under RSTUDIO_DATA_HOME, in the user's home) and
	// waits until they have exited, at most 50 s; resuming the container and opening
	// the IDE restores them (ADR-0010).
	Suspend: []string{"/bin/sh", "-c", `set -u
/usr/lib/rstudio-server/bin/rstudio-server suspend-all || exit 1
i=0
while pgrep -u "$(id -u)" -x rsession >/dev/null; do
  i=$((i+1)); [ "$i" -ge 50 ] && exit 1
  sleep 1
done`},
	// Proven by TestLiveRStudioSuspendKeepsTheWorkspace (an R variable survives).
	// Open, unsaved source documents are not yet tested, so not claimed.
	SuspendKeeps: "Your R environment (the variables and loaded data) is saved and restored. Save your open files first.",
	// Idle (docs/design/idle.md, measured 2026-11-29): with the tab open and nothing
	// running, the client only long-polls for events (every 10 s) and refreshes its
	// credentials; everything a user does is an /rpc/ call, or terminal data on a
	// websocket, which always counts. Idle CPU ~0.003 cores. TestLiveRStudioIdle.
	IdleSuspend:    true,
	Background:     []string{"/events/get_events", "/auth-update-credentials"},
	KeepaliveBytes: 0,
}

func init() { register(RStudio) }
