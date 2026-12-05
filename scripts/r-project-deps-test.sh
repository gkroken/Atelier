#!/usr/bin/env bash
# Tests scripts/r-project-deps.R on a fixture project: a folder of packages (each
# DESCRIPTION counts, Suggests too), a script's library() call, and the DESCRIPTIONs
# it must skip (a restored renv library, packrat's, R CMD check output, a hidden
# folder). Prints one line; needs Docker and a VS Code image (its R).
#   scripts/r-project-deps-test.sh
set -uo pipefail
cd "$(dirname "$0")/.."
newest() { docker image ls "$1" --format '{{.Repository}}:{{.Tag}}' | head -1; }
vs=${VSCODE_IMAGE:-$(newest atelier/code-server)}
[ -n "$vs" ] || { echo "r-project-deps: skipped (no atelier/code-server image)"; exit 0; }
work=$(mktemp -d "${TMPDIR:-/tmp}/atelier-rdeps-XXXXXX"); trap 'rm -rf "$work"' EXIT
p=$work/project
desc() { mkdir -p "$p/$1"; printf 'Package: %s\nVersion: 1.0\n%s\n' "$(basename "$1")" "$2" >"$p/$1/DESCRIPTION"; }
desc pakker/a 'Imports: dplyr (>= 1.0), b
Suggests: testthat'
desc pakker/b 'LinkingTo: Rcpp'
mkdir -p "$p/app"; echo 'library(shiny)' >"$p/app/app.R"
desc renv/library/linux-ubuntu/R-4.5/x86_64/fromRenvLibrary 'Suggests: fromRenvSuggests'
desc packrat/lib/x86_64/fromPackrat 'Imports: fromPackratImports'
desc a.Rcheck/a 'Imports: fromRcheck'
desc .hidden/c 'Imports: fromHidden'
mkdir -p "$work/out" "$work/tools"
docker run --rm --network host -u "$(id -u):$(id -g)" -e HOME=/tmp -v "$work/tools:/w" -v "$p:/project:ro" -v "$work/out:/out" \
  -v "$PWD/scripts/r-project-deps.R:/r-project-deps.R:ro" --entrypoint sh "$vs" -c \
  'Rscript -e "if (!requireNamespace(\"renv\", quietly = TRUE)) install.packages(\"renv\", lib = \"/w\", quiet = TRUE)" >/dev/null 2>&1 &&
   R_LIBS=/w Rscript /r-project-deps.R /project /out/list.txt' >"$work/log" 2>&1 ||
  { echo "r-project-deps: FAILED to run:"; tail -5 "$work/log"; exit 1; }
want="b dplyr Rcpp shiny testthat"
got=$(tr '\n' ' ' <"$work/out/list.txt" | sed 's/ $//')
# renv may add itself (the folder has a renv/ directory); compare without it.
got=$(echo "$got" | tr ' ' '\n' | grep -vx renv | tr '\n' ' ' | sed 's/ $//')
if [ "$got" = "$want" ]; then
  echo "r-project-deps: ok — $got"
else
  echo "r-project-deps: FAIL: want \"$want\", got \"$got\""; exit 1
fi
