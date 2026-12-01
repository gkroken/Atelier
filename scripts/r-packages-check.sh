#!/usr/bin/env bash
# Can users install the R packages they need in the session images, and load them in
# every R IDE? Installs a list of packages as an ordinary account into an empty home
# folder in the VS Code image, then loads each one there and in the RStudio image,
# with the images' own package repository (binaries where there are some, source
# otherwise, so missing headers or libraries show up as they would for a user).
#
#   scripts/r-packages-check.sh                  # scripts/r-packages/common.txt
#   scripts/r-packages-check.sh <list.txt>       # one package per line, # comments
#   scripts/r-packages-check.sh <project folder> # every package a project uses
#                                                # (renv::dependencies: library(),
#                                                # pkg::, Quarto/R Markdown; and every
#                                                # DESCRIPTION in it, Suggests too)
#
# One line on success; otherwise what failed to install or load, with the reason
# (often a missing system library), and the log path. Packages not on the repository
# (a project's own, or from GitHub) are listed, not failed. A project folder is only
# read, never run.
#
# Settings, from the environment:
#   RSTUDIO_IMAGE   default the newest atelier/rstudio image, else rocker/rstudio:4.5
#   VSCODE_IMAGE    default the newest atelier/code-server image
# Installing needs the network: the containers use the host's (a few minutes to half
# an hour, by the list).
set -uo pipefail
cd "$(dirname "$0")/.."
mkdir -p .logs
log=.logs/r-packages.log
: >"$log"
src=${1:-scripts/r-packages/common.txt}
[ -e "$src" ] || { echo "r-packages: no such list or folder: $src" >&2; exit 2; }
newest() { docker image ls "$1" --format '{{.Repository}}:{{.Tag}}' | head -1; }
rs=${RSTUDIO_IMAGE:-$(newest atelier/rstudio)}
rs=${rs:-rocker/rstudio:4.5}
vs=${VSCODE_IMAGE:-$(newest atelier/code-server)}
for img in "$rs" "$vs"; do
  [ -n "$img" ] && docker image inspect "$img" >/dev/null 2>&1 || { echo "r-packages: skipped (image ${img:-atelier/code-server} not on this host)"; exit 0; }
done

work=$(mktemp -d "${TMPDIR:-/tmp}/atelier-rpkgs-XXXXXX")
mkdir -p "$work/home" "$work/tools"
chmod -R 777 "$work"
cleanup() { docker run --rm -v "$work:/w" --entrypoint rm "$rs" -rf /w/home /w/tools >/dev/null 2>&1; rm -rf -- "$work"; }
trap cleanup EXIT

# The list: a file as it is, or a project's dependencies, found with renv in a
# throwaway library outside the test home.
if [ -d "$src" ]; then
  docker run --rm --network host -u 20123:20123 -v "$work:/w" -v "$(cd "$src" && pwd):/project:ro" \
    --entrypoint Rscript "$vs" -e '.libPaths(c("/w/tools", .libPaths()))
      for (p in c("renv", "yaml")) if (!requireNamespace(p, quietly = TRUE)) install.packages(p, lib = "/w/tools", quiet = TRUE)
      d <- renv::dependencies("/project", quiet = TRUE, progress = FALSE)$Package
      # renv reads only a DESCRIPTION at the top: a folder of packages (a monorepo)
      # would lose every Imports. Read each one, with Suggests: developers run tests.
      for (f in list.files("/project", "^DESCRIPTION$", recursive = TRUE, full.names = TRUE)) {
        dcf <- read.dcf(f)
        fields <- intersect(c("Depends", "Imports", "LinkingTo", "Suggests"), colnames(dcf))
        p <- trimws(sub("\\(.*", "", unlist(strsplit(gsub("\\s+", " ", dcf[1, fields]), ","))))
        d <- c(d, p[nzchar(p) & p != "R"])
      }
      writeLines(sort(unique(d)), "/w/list.txt")' >>"$log" 2>&1 ||
    { echo "r-packages: FAILED reading the project's dependencies; see $log" >&2; exit 1; }
else
  grep -v '^\s*#' "$src" | tr -d ' \t\r' | grep -v '^$' | sort -u >"$work/list.txt"
fi
total=$(wc -l <"$work/list.txt")
echo "RStudio image: $rs; VS Code image: $vs; $total packages from $src" >>"$log"

# As a session runs R: the user's own account ID, HOME their (empty) home folder, the
# personal library created as R offers on the first install.
r() { # image, R code
  docker run --rm --network host -u 20123:20123 -e HOME=/home/check -v "$work/home:/home/check" \
    -v "$work/list.txt:/list.txt:ro" --entrypoint Rscript "$1" \
    -e 'lib <- Sys.getenv("R_LIBS_USER"); dir.create(lib, recursive = TRUE, showWarnings = FALSE); .libPaths(c(lib, .libPaths()))' \
    -e 'want <- readLines("/list.txt"); base <- rownames(installed.packages(priority = "base")); want <- setdiff(want, base)' \
    -e "$2"
}

# Install what the repository has, all at once as a user would; packages already in
# the image's site library count as there.
r "$vs" '
  avail <- rownames(available.packages())
  missing <- setdiff(want, avail)
  writeLines(missing, file.path(Sys.getenv("HOME"), "not-on-repo.txt"))
  todo <- setdiff(intersect(want, avail), rownames(installed.packages()))
  options(Ncpus = max(1L, parallel::detectCores() - 1L))
  if (length(todo)) install.packages(todo)
' >>"$log" 2>&1

# Load each in a fresh R in both images: loadNamespace loads its compiled code and
# so finds a missing shared library.
load='
  res <- vapply(setdiff(want, readLines(file.path(Sys.getenv("HOME"), "not-on-repo.txt"))), function(p) {
    out <- tryCatch({ loadNamespace(p); "ok" }, error = function(e) gsub("[\r\n]+", " ", conditionMessage(e)))
    out
  }, "")
  bad <- res[res != "ok"]
  for (p in names(bad)) cat(sprintf("FAIL %s: %s\n", p, substr(bad[[p]], 1, 240)))
  cat(sprintf("LOADED %d of %d\n", sum(res == "ok"), length(res)))
'
failed=0
for side in "VS Code:$vs" "RStudio:$rs"; do
  name=${side%%:*}; img=${side#*:}
  out=$(r "$img" "$load" 2>&1)
  echo "== $name ($img)" >>"$log"; echo "$out" >>"$log"
  if echo "$out" | grep -q '^FAIL '; then
    failed=1
    echo "in $name:" >&2
    echo "$out" | grep '^FAIL ' | sed 's/^/  /' >&2
  fi
  echo "$out" | grep -q '^LOADED ' || { failed=1; echo "in $name: the load step didn't finish; see $log" >&2; }
done
skipped=$(grep -c . "$work/home/not-on-repo.txt" 2>/dev/null); skipped=${skipped:-0}
loaded=$(grep '^LOADED ' "$log" | tail -1 | cut -d' ' -f2)
if [ $failed -ne 0 ]; then
  echo "r-packages: FAILED; install output and the rest: $log" >&2
  [ "$skipped" -gt 0 ] && echo "(not on the repository, not tried: $(tr '\n' ' ' <"$work/home/not-on-repo.txt"))" >&2
  exit 1
fi
extra=
[ "$skipped" -gt 0 ] && extra="; not on the repository, not tried: $(tr '\n' ' ' <"$work/home/not-on-repo.txt" | cut -c1-300)"
echo "r-packages: ok — $loaded packages install and load in VS Code and RStudio$extra"
