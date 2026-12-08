#!/bin/sh
# Checks the R profile's restore (atelier-r-profile.R) in a built image, as the session
# user would meet it: a workspace saved before the container started comes back once;
# one written after it (a refused suspend's save that ran later, atelier-bccfcfd-F1)
# doesn't; R outside Ark is left alone; and before-suspend's cleanup keeps saves not
# restored yet. Run by scripts/build-images.sh:
#   docker run --rm --user 4242:4242 -e HOME=/tmp --entrypoint sh IMAGE -c "$(cat check-r-restore.sh)"
# (not on stdin: R would read the rest of the script as its input)
set -eu
d=$(mktemp -d)
mkdir -p "$d/ark-workspaces" "$d/sessions/R"
save() { # save NAME VALUE: a workspace with x = VALUE, as before-suspend writes it
  R --vanilla -q -s -e "x <- '$2'; save(list = 'x', file = '$d/ark-workspaces/$1.RData'); saveRDS(list(packages = c('tools', .packages()), wd = '/tmp'), '$d/ark-workspaces/$1.RData.meta')"
}
ark_r() { # ark_r STARTED: R as an Ark kernel of session R would start, printing x, tools, wd
  printf '%s\n' "cat('x=', if (exists('x')) x else 'none', ' tools=', 'package:tools' %in% search(), ' wd=', getwd(), '\n', sep = '')" |
    ARK_CONNECTION_FILE="$d/sessions/R/connection.json" ATELIER_USER_DATA_DIR="$d" ATELIER_STARTED="$1" \
    R --interactive --no-save -q 2>/dev/null | grep '^x='
}
fail() { echo "check-r-restore: $*" >&2; exit 1; }

save R old; touch -d '-1 hour' "$d/ark-workspaces/R.RData"
got=$(ark_r "$(date +%s)")
[ "$got" = "x=old tools=TRUE wd=/tmp" ] || fail "a save from before the start: got \"$got\""
[ -f "$d/ark-workspaces/R.RData.restored" ] || fail "the restored save wasn't renamed"
got=$(ark_r "$(date +%s)")
[ "$got" = "x=none tools=FALSE wd=$PWD" ] || fail "restored twice: got \"$got\""

save R new; started=$(( $(date +%s) - 60 ))
got=$(ark_r "$started")
[ "$got" = "x=none tools=FALSE wd=$PWD" ] || fail "a save from after the start was restored: got \"$got\""
[ -f "$d/ark-workspaces/R.RData" ] || fail "a save from after the start was touched"

got=$(printf '%s\n' "cat('x=', exists('x'), '\n', sep = '')" | ATELIER_USER_DATA_DIR="$d" ATELIER_STARTED="$(( $(date +%s) + 60 ))" R --interactive --no-save -q 2>/dev/null | grep '^x=')
[ "$got" = "x=FALSE" ] || fail "R outside Ark restored a workspace: got \"$got\""
# before-suspend's cleanup, with no Ark kernel running: a save from an earlier
# suspend that wasn't restored yet stays (atelier-634d18f-N1); one written since the
# start, restored copies and leftovers go.
w=$d/ark-workspaces
rm -f "$w"/*
touch -d '-2 hours' "$w/kept.RData" "$w/kept.RData.meta"
touch -d '-1 hour' "$d/.started"
touch "$w/stale.RData" "$w/stale.RData.meta" "$w/old.RData.restored" "$w/x.RData.done"
ATELIER_USER_DATA_DIR=$d /usr/local/libexec/atelier/before-suspend || fail "before-suspend failed with no kernel running"
got=$(cd "$w" && ls | tr '\n' ' ')
[ "$got" = "kept.RData kept.RData.meta " ] || fail "before-suspend's cleanup left \"$got\""

# A notebook's kernel is an Ark too, but not a Console session: no save to restore it
# by, so before-suspend leaves it alone (a stand-in named ark, as pgrep -x sees it).
mkdir -p "$d/bin" "$d/krarkode-notebook-abc123"
printf '#!/bin/sh\nsleep 30\n' > "$d/bin/ark" && chmod +x "$d/bin/ark"
"$d/bin/ark" --connection_file "$d/krarkode-notebook-abc123/connection.json" --session-mode notebook &
nb=$!
sleep 0.5
ATELIER_USER_DATA_DIR=$d /usr/local/libexec/atelier/before-suspend 2>"$d/err" || fail "before-suspend failed with only a notebook's kernel running: $(cat "$d/err")"
kill "$nb" 2>/dev/null || true
got=$(cd "$w" && ls | tr '\n' ' ')
[ "$got" = "kept.RData kept.RData.meta " ] || fail "a notebook's kernel was saved: \"$got\""
rm -rf "$d"
echo "check-r-restore: ok"
