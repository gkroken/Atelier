#!/usr/bin/env bash
# The user's main flows in a real browser (headless Chromium via Python Playwright),
# against the built binary, a throwaway PostgreSQL and the real RStudio image. Catches
# what httptest can't: CSP, window.opener, named tabs (atelier-25702dd-F1, -F2).
#
#   scripts/browser-check.sh          # one line on success; the failure and log path otherwise
#       (RSTUDIO_IMAGE, default rocker/rstudio:4.5: a site image from build-images.sh too)
#   FLOWS=vscode scripts/browser-check.sh
#       R and Python in the VS Code site image instead (scripts/browser/vscode.py):
#       View() opens the data explorer, plot() the plots pane; a project's .venv is its
#       Python through a suspend and in the next session. Uses VSCODE_IMAGE, by default
#       the newest atelier/code-server image on this host (scripts/build-images.sh).
#       About 6 min; needs PyPI (or PIP_INDEX_URL's mirror) for the venv's pip.
#   FLOWS=vscode-r scripts/browser-check.sh
#       The same image with the R extension (vscode-R) installed too, from Open VSX,
#       pinned, for the run only (scripts/browser/vscode_r.py): Ctrl+Enter, Alt+Enter,
#       Ctrl+Shift+S and Quarto's R cells still run in krarkode's Console, and vscode-R
#       neither starts its language server nor asks to install one. Then the keys
#       again as a Mac browser (Cmd+Enter, Option+Enter, Cmd+Shift+S).
#   FLOWS=multi scripts/browser-check.sh
#       One user's four sessions at once, in both site images (scripts/browser/multi.py):
#       VS Code on two projects and twice on one, RStudio on it too, all running R. Each
#       keeps its own R, variables, plots, jobs and project R choice; one busy or
#       suspended session doesn't hold up the others. Session cap 4 for this flow.
#   FLOWS=shiny scripts/browser-check.sh
#       A Shiny app in RStudio and in VS Code, through Atelier's session URL: the app
#       opens, and its websocket works (an input changes an output). Uses the newest
#       atelier/rstudio and atelier/code-server images (RSTUDIO_IMAGE, VSCODE_IMAGE).
#   FLOWS=project ATELIER_CHECK_PROJECT=<folder in your home> scripts/browser-check.sh
#       A real project's Shiny app, started as its developers do (by default golem's
#       dev/run_dev.R), in RStudio and in VS Code: it opens, its
#       websocket connects, it settles with no output errors (scripts/browser/project.py
#       for the settings: ATELIER_CHECK_RUN, ATELIER_CHECK_RLIB, ATELIER_CHECK_IDES).
#       Same images as shiny. The check changes nothing; the run script may (golem's
#       document_and_reload() rewrites man/ and NAMESPACE).
#
# Skips (exit 0, says so) without Playwright's Chromium or the RStudio image. Refuses to
# run while any Atelier session container exists: its Atelier starts on an empty
# database and would remove them as leftovers. Cleans up after itself: Atelier, the
# database, and the session containers its Atelier started (only those).
set -uo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
mkdir -p .logs
flows=${FLOWS:-main}
newest() { docker image ls "$1" --format '{{.CreatedAt}}\t{{.Repository}}:{{.Tag}}' 2>/dev/null | sort -r | head -1 | cut -f2; }
rstudio=${RSTUDIO_IMAGE:-rocker/rstudio:4.5}
case $flows in
  main) image=$rstudio; script=scripts/browser/flows.py; name=browser; vscode=codercom/code-server:4.145.2 ;;
  vscode)
    image=${VSCODE_IMAGE:-$(newest atelier/code-server)}
    image=${image:-atelier/code-server}
    script=scripts/browser/vscode.py; name=browser-vscode; vscode=$image ;;
  vscode-r)
    # The VS Code image with the R extension (vscode-R) installed too, for this run.
    image=${VSCODE_IMAGE:-$(newest atelier/code-server)}
    image=${image:-atelier/code-server}
    script=scripts/browser/vscode_r.py; name=browser-vscode-r; vscode=$image ;;
  shiny)
    # Both site images (shiny comes from the user's library or a throwaway one).
    rstudio=${RSTUDIO_IMAGE:-$(newest atelier/rstudio)}
    vscode=${VSCODE_IMAGE:-$(newest atelier/code-server)}
    image=$rstudio; script=scripts/browser/shiny.py; name=browser-shiny
    docker image inspect "$vscode" >/dev/null 2>&1 || { echo "$name: skipped (${vscode:-atelier/code-server} not on this host)"; exit 0; } ;;
  multi)
    # Both site images: one user's four sessions at once (three VS Code, one RStudio).
    rstudio=${RSTUDIO_IMAGE:-$(newest atelier/rstudio)}
    vscode=${VSCODE_IMAGE:-$(newest atelier/code-server)}
    image=$vscode; script=scripts/browser/multi.py; name=browser-multi; cap=4
    docker image inspect "$rstudio" >/dev/null 2>&1 || { echo "$name: skipped (${rstudio:-atelier/rstudio} not on this host)"; exit 0; } ;;
  project)
    [ -d "$HOME/${ATELIER_CHECK_PROJECT:-/nonexistent}" ] || { echo "browser: FLOWS=project needs ATELIER_CHECK_PROJECT, a folder in your home" >&2; exit 2; }
    rstudio=${RSTUDIO_IMAGE:-$(newest atelier/rstudio)}
    vscode=${VSCODE_IMAGE:-$(newest atelier/code-server)}
    image=$rstudio; script=scripts/browser/project.py; name=browser-project
    docker image inspect "$vscode" >/dev/null 2>&1 || { echo "$name: skipped (${vscode:-atelier/code-server} not on this host)"; exit 0; } ;;
  *) echo "browser: FLOWS is main, vscode, vscode-r, shiny, multi or project, not $flows" >&2; exit 2 ;;
esac
log=.logs/$name.log

if ! python3 -c 'import playwright' 2>/dev/null || ! ls "$HOME"/.cache/ms-playwright/chromium-* >/dev/null 2>&1; then
  echo "browser: skipped (no Python Playwright with Chromium)"; exit 0
fi
if ! docker image inspect "$image" >/dev/null 2>&1; then
  echo "$name: skipped ($image not on this host)"; exit 0
fi

work=$(mktemp -d)
pg=atelier-browser-pg-$$
pid=
cleanup() {
  [ -n "$pid" ] && kill "$pid" 2>/dev/null && wait "$pid" 2>/dev/null
  # A session this run's Atelier started (its log names each one) that the flows didn't
  # quit: remove it, and the per-session RStudio data quitting would have removed.
  # Nothing else: not another Atelier's sessions (atelier-f3b2d63-N1).
  if [ -f "$work/atelier.log" ]; then
    for id in $(grep -o 'msg="session started" session=[a-z0-9]*' "$work/atelier.log" | sed 's/.*session=//' | sort -u); do
      [[ $id =~ ^[a-z0-9]+$ ]] || continue
      for c in $(docker ps -aq --filter "label=atelier.session=$id"); do docker rm -f "$c" >/dev/null 2>&1; done
      rm -rf -- "$HOME/.local/share/rstudio/atelier/$id" "$HOME/.local/share/code-server/atelier/$id"
    done
  fi
  docker rm -f "$pg" >/dev/null 2>&1
  [ -n "${vscode_r_added:-}" ] && code_server_ext --uninstall-extension REditorSupport.r --uninstall-extension REditorSupport.r-syntax >/dev/null 2>&1
  rm -rf "$work"
  # The check's own folder, made below; the VS Code flow leaves a .venv in it.
  case ${folder:-} in "$HOME"/.cache/atelier-browser-check-[0-9]*) rm -rf -- "$folder" ;; esac
  # krarkode keeps each project's chosen R in the home (r-versions.json, keyed by
  # folder): drop the check folders' entries whose folder is gone, this run's and any an
  # earlier run left (atelier-33bd610-N2). Written as krarkode does: a temporary file,
  # renamed into place.
  python3 - "$HOME/.local/share/krarkode/r-versions.json" "$HOME/.cache/atelier-browser-check-" <<'PY' 2>/dev/null || true
import json, os, sys
store, prefix = sys.argv[1], sys.argv[2]
try:
    chosen = json.load(open(store))
except (OSError, ValueError):
    sys.exit(0)
if not isinstance(chosen, dict):
    sys.exit(0)
kept = {k: v for k, v in chosen.items() if not (k.startswith(prefix) and not os.path.isdir(k))}
if len(kept) != len(chosen):
    with open(store + ".tmp", "w") as f:
        json.dump(kept, f, indent=2)
    os.replace(store + ".tmp", store)
PY
}
trap cleanup EXIT

# code-server's extension command in the image, on the user's own extensions folder.
code_server_ext() {
  docker run --rm --user "$(id -u):$(id -g)" -e HOME="$HOME" -e XDG_CONFIG_HOME="$work/config" \
    -v "$HOME/.local/share/code-server:$HOME/.local/share/code-server" -v "$work:$work" \
    --entrypoint /usr/bin/code-server "$image" --extensions-dir "$HOME/.local/share/code-server/extensions" "$@"
}

port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }
dbport=$(port); webport=$(port)
{
  docker run -d --rm --name "$pg" -p 127.0.0.1:"$dbport":5432 --tmpfs /var/lib/postgresql/data \
    -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_USER=atelier postgres:16 -c fsync=off
  for _ in $(seq 1 60); do docker exec "$pg" pg_isready -q -h 127.0.0.1 -U atelier && break; sleep 0.5; done
  go build -o "$work/atelier" ./cmd/atelier
  if [ "$flows" = vscode-r ]; then
    # vscode-R and the R syntax extension it needs, from Open VSX, pinned by version
    # and sha256; removed by cleanup. Not if the user has vscode-R already (theirs).
    # (code-server's own list: an uninstalled extension's folder stays until its next start.)
    if code_server_ext --list-extensions 2>/dev/null | grep -qix 'reditorsupport\.r'; then
      echo "browser: vscode-R is already in your extensions; using it"
    else
      curl -fsSL -o "$work/r-syntax.vsix" https://open-vsx.org/api/REditorSupport/r-syntax/0.1.5/file/REditorSupport.r-syntax-0.1.5.vsix
      curl -fsSL -o "$work/r.vsix" https://open-vsx.org/api/REditorSupport/r/3.5.20261209/file/REditorSupport.r-3.5.20261209.vsix
      printf '%s  %s\n' 60fbfc4a3d4c9dd5be2cd001f78a950545a6c2831a83f3ec1d9d767d82b787f9 "$work/r-syntax.vsix" \
        79c2fa299a7172d491dfbfc84aebeecb1083c84adea41443ba788927c427015e "$work/r.vsix" | sha256sum -c --quiet
      vscode_r_added=1
      code_server_ext --install-extension "$work/r-syntax.vsix" --install-extension "$work/r.vsix"
    fi
  fi
} >"$log" 2>&1 || { echo "browser: FAILED setting up; see $log" >&2; exit 1; }
cat >"$work/atelier.yaml" <<YAML
server:
  listen: 127.0.0.1:$webport
  mainHost: localhost:$webport
  sessionsHost: sessions.localhost:$webport
auth:
  dev: {}
database:
  url: postgres://atelier@127.0.0.1:$dbport/atelier?sslmode=disable
admin:
  groups: ["$(id -gn)"]
  showSessionOutput: true
limits:
  sessions: ${cap:-2}
  profiles:
    - {name: small, title: Small, cpus: 1, memory: 2GiB, everyone: true}
    - {name: medium, title: Medium, cpus: 2, memory: 4GiB, everyone: true}
# Two images on the host, and one whose tag doesn't exist: its pull fails, so JupyterLab
# has no ready image and /admin/images offers Retry pull.
images:
  - {name: rstudio, title: R 4.5, description: rocker/rstudio, reference: "$rstudio", ides: [rstudio]}
  - {name: vscode, title: VS Code, reference: "$vscode", ides: [code-server]}
  - {name: broken, title: Broken, reference: "rocker/rstudio:atelier-no-such-tag", ides: [jupyterlab]}
YAML
"$work/atelier" -config "$work/atelier.yaml" >"$work/atelier.log" 2>&1 &
pid=$!
for _ in $(seq 1 60); do curl -s -o /dev/null "http://127.0.0.1:$webport/" -H "Host: localhost:$webport" && break; sleep 0.5; done
# This run's instance ID (migration 0009): its session containers carry it, so a
# hang's evidence (scripts/browser/rhang.py) is read from them only, not from a dev
# Atelier's sessions running beside it.
ATELIER_CHECK_INSTANCE=$(docker exec "$pg" psql -qtAX -U atelier -d atelier -c 'SELECT id FROM instance' 2>>"$log")
export ATELIER_CHECK_INSTANCE

# The session opens in a folder of the real home, made for this run and removed after.
folder="$HOME/.cache/atelier-browser-check-$$"
mkdir -p -- "$folder"
ATELIER_CHECK_SHOTS="$root/.logs" ATELIER_CHECK_RSTUDIO="$rstudio" ATELIER_CHECK_FOLDER="${folder#"$HOME"/}" python3 "$script" "$work/atelier.log" "$webport" "$USER" >>"$log" 2>&1
status=$?
# Without the dev password line: never keep a password in a log (atelier-f3b2d63-N1).
grep -v 'password' "$work/atelier.log" >".logs/$name-atelier.log"
if [ $status -eq 0 ]; then
  echo "$name: ok — $(grep -c '^ok ' "$log") checks"
else
  echo "$name: FAILED" >&2
  grep -E '^(FAIL|Traceback|  File|[A-Za-z]+Error)' "$log" | head -20 >&2
  echo "full log: $log, Atelier's: .logs/$name-atelier.log" >&2
fi
exit $status
