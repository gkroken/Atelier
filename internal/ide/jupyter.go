package ide

// JupyterLab, run as the session's own account.
//
// Why each piece is there (checked against quay.io/jupyter/minimal-notebook:lab-4.6.5,
// Jupyter Server 2.21.1):
//   - The image's entrypoint (tini + start.sh, which expects the "jovyan" user) is
//     bypassed; jupyter lab runs directly as the user with a one-user /etc/passwd. The
//     image's PATH (with /opt/conda/bin) is kept because Docker merges image env.
//   - No StripPrefix: Jupyter serves everything under --ServerApp.base_url, so the proxy
//     forwards /s/<id>/... unchanged, and the health check gets the prefix too.
//   - --IdentityProvider.token= and --ServerApp.password=: Jupyter's own login is off; the
//     proxy is the gate. Jupyter's XSRF protection stays on.
//   - --ServerApp.allow_remote_access=True: Jupyter otherwise refuses requests whose Host
//     isn't local (its DNS-rebinding guard); behind the proxy the Host is Atelier's.
//     Atelier itself refuses unknown hosts (spine #2).
//   - JUPYTER_RUNTIME_DIR under /tmp: kernel connection files and server info stay in the
//     container instead of the shared home (one per session, gone when it is removed).
//   - Health: GET <prefix>/api answers 200 with the server version, without auth.
var JupyterLab = Definition{
	Name:       "jupyterlab",
	Title:      "JupyterLab",
	Mark:       "J",
	Tint:       "#B8661A",
	Image:      "quay.io/jupyter/minimal-notebook:lab-4.6.5",
	Port:       8888,
	Entrypoint: []string{"/bin/sh", "-c"},
	Cmd: []string{`set -eu
: "${ATELIER_HOME:?}" "${ATELIER_PREFIX:?}" "${ATELIER_PORT:?}" "${ATELIER_FOLDER:?}"
` + FolderCheck + `export JUPYTER_RUNTIME_DIR=/tmp/jupyter-runtime
# The file browser opens in the folder; the root stays the home, so the user can go up.
rel=${ATELIER_FOLDER#"$ATELIER_HOME"}; rel=${rel#/}
exec jupyter lab \
  --no-browser \
  --ServerApp.ip=0.0.0.0 \
  --ServerApp.port="$ATELIER_PORT" \
  --ServerApp.port_retries=0 \
  --ServerApp.base_url="$ATELIER_PREFIX/" \
  --ServerApp.root_dir="$ATELIER_HOME" \
  --FileContentsManager.preferred_dir="$rel" \
  --IdentityProvider.token= \
  --ServerApp.password= \
  --ServerApp.allow_remote_access=True`},
	StripPrefix: false,
	Health:      Health{Path: "/api", MaxStatus: 299},
	// No Suspend step: a kernel's memory can't be saved, and SuspendKeeps stays empty, so
	// the Suspend button says so. Notebooks are files; JupyterLab autosaves an edited
	// one every 2 minutes.
	//
	// Idle (docs/design/idle.md, measured 2026-11-29). BusyCheck says the IDE is still
	// working while a kernel is not idle (running a cell, even one waiting on I/O) or
	// a process under the server's children is running: a command in a terminal, or a
	// subprocess a kernel started, or a job detached from a terminal (nohup ... &, then
	// the terminal closed: the init adopts it, so PID 1 has a second child). The server
	// is otherwise PID 1's only child (the container runs an init); its children are
	// the kernels and the terminal shells. This exec runs outside that tree (its
	// parent is 0), so it never sees itself. Every failure exits non-zero, which is
	// busy: an image without curl, python3 or pgrep never idle-suspends (the launcher
	// logs the exit code, 127 for a missing command).
	BusyCheck: []string{"/bin/sh", "-c", `set -u
curl -fsS --max-time 10 "http://127.0.0.1:$ATELIER_PORT$ATELIER_PREFIX/api/kernels" |
  python3 -c 'import json, sys; sys.exit(any(k.get("execution_state") not in ("idle", "dead") for k in json.load(sys.stdin)))' || exit 1
server=$(pgrep -o -P 1) || exit 1
[ "$(pgrep -c -P 1)" -eq 1 ] || exit 1
for p in $(pgrep -P "$server"); do
  if pgrep -P "$p" >/dev/null; then exit 1; fi
done`},
	// An open tab polls these every 10 s (the file browser, kernels, sessions,
	// terminals, layout) or each minute (user, kernel specs), with GET; saving and
	// creating use PUT, POST, PATCH and DELETE under the same paths, and count. The
	// kernel and terminal websocket upgrades are GETs under these too, so their data
	// frames decide: running a cell or typing in a terminal counts, the browser's pongs
	// to the server's 30 s pings don't (the proxy skips control frames). Opening and
	// reading a file without changing it doesn't count either. TestLiveJupyterLabIdle.
	IdleSuspend: true,
	Background: []string{"GET /api/contents", "GET /api/kernels", "GET /api/sessions", "GET /api/terminals",
		"/lab/api/workspaces", "GET /api/me", "GET /api/kernelspecs", "GET /api/status"},
	KeepaliveBytes: 0,
}

func init() { register(JupyterLab) }
