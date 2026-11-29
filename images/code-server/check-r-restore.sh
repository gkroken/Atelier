#!/bin/sh
# Checks the R profile's restore (atelier-r-profile.R) in a built image, as the session
# user would meet it: a workspace saved before the container started comes back once;
# one written after it (a refused suspend's save that ran later, atelier-bccfcfd-F1)
# doesn't; R outside Ark is left alone. Run by scripts/build-images.sh:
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
rm -rf "$d"
echo "check-r-restore: ok"
