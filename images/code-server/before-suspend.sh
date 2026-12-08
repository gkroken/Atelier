#!/bin/sh
# Atelier: before a VS Code session is suspended, save each running Ark R Console session's
# workspace (its objects, attached packages and working directory), so that the next
# Ark session of the same name starts with it: the R profile (atelier-r-profile.R)
# restores it, and running R code with no session starts one of that name. As
# RStudio does before a suspend. A suspend stops every process, so without this,
# whatever was in R's memory would be lost.
#
# Run by the code-server definition's Suspend step, in the session's container, as
# its user, with ATELIER_USER_DATA_DIR set. Exit 0: saved, or nothing to save. Any
# other exit refuses the suspend and keeps the session running, its R untouched (for
# example R busy for longer than the time allowed). A request R couldn't take in time
# stays queued in the kernel and saves once R is free; that save is never restored,
# since it is newer than the container's start (atelier-bccfcfd-F1).
set -u
: "${ATELIER_USER_DATA_DIR:?}"
cd / # find needs a working directory it can return to
sidecar=/usr/lib/code-server/lib/vscode/extensions/gkroken.krarkode-atelier/resources/binaries/linux-x64/vscode-r-ark-sidecar
out=$ATELIER_USER_DATA_DIR/ark-workspaces
deadline=$(( $(date +%s) + 50 )) # the launcher allows a Suspend step 60 s
status=0
# Saves written since the container started didn't lead to a suspend (a refused
# suspend's request that ran once R was free) and go, with restored copies and
# leftovers. Saves from an earlier suspend that haven't been restored yet stay, so a
# session the user hasn't recreated yet isn't lost (atelier-634d18f-N1); this run
# overwrites them for sessions that run now. ".started" is touched by the definition's
# start script when the container starts.
if [ -d "$out" ] && [ -f "$ATELIER_USER_DATA_DIR/.started" ]; then
  find "$out" -maxdepth 1 -type f -newer "$ATELIER_USER_DATA_DIR/.started" -delete
fi
rm -f "$out"/*.done "$out"/*.tmp "$out"/*.restored 2>/dev/null
for p in $(pgrep -x ark); do
  conn=$(tr '\0' '\n' < "/proc/$p/cmdline" 2>/dev/null | sed -n '/^--connection_file$/{n;p;q;}')
  case $conn in
    */krarkode-notebook-*/connection.json) continue ;; # a notebook's kernel: no Console session to restore
    */connection.json) ;;
    *) continue ;;
  esac
  name=$(basename "$(dirname "$conn")")
  case $name in
    ''|.*|*[!A-Za-z0-9._-]*) echo "before-suspend: an Ark session with an unusual name isn't saved" >&2; continue ;;
  esac
  mkdir -p -m 0700 "$out" || exit 1
  f=$out/$name.RData
  rm -f "$f.done"
  left=$(( deadline - $(date +%s) ))
  if [ "$left" -lt 3 ]; then echo "before-suspend: no time left to save Ark session $name" >&2; status=1; break; fi
  # Written to temporary files and renamed, then a marker: the sidecar's exit status
  # doesn't say whether the R code failed.
  code="local({
    f <- r\"---($f)---\"
    save(list = ls(.GlobalEnv, all.names = TRUE), envir = .GlobalEnv, file = paste0(f, '.tmp'))
    saveRDS(list(packages = .packages(), wd = getwd()), paste0(f, '.meta.tmp'))
    stopifnot(file.rename(paste0(f, '.meta.tmp'), paste0(f, '.meta')), file.rename(paste0(f, '.tmp'), f))
    file.create(paste0(f, '.done'))
    invisible()
  })"
  timeout "$left" "$sidecar" execute --connection-file "$conn" --code-base64 \
    --code "$(printf '%s' "$code" | base64 -w0)" --wait-for-idle --timeout-ms $(( (left - 1) * 1000 )) >/dev/null 2>&1
  if [ -f "$f.done" ]; then
    rm -f "$f.done"
  else
    echo "before-suspend: couldn't save the workspace of Ark session $name (R busy, or out of time)" >&2
    status=1
  fi
done
exit $status
