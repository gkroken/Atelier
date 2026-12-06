#!/usr/bin/env bash
# One R library for RStudio and VS Code: a package a user installs from one IDE loads
# in the other. Both session images run as the same ordinary account with the same
# home folder, as Atelier runs them: R packages installed in the RStudio image load in
# the VS Code image, and the other way round. stringi links the system's ICU library,
# so it fails across images built on different OSes; glue and cli are compiled too.
#
#   scripts/r-library-check.sh     # one line on success; failures and the log path otherwise
#
# Settings, from the environment:
#   RSTUDIO_IMAGE   default the newest atelier/rstudio image, else rocker/rstudio:4.5
#   VSCODE_IMAGE    default the newest atelier/code-server image on this host
# Installing needs the package repository: the containers use the host's network.
set -uo pipefail
cd "$(dirname "$0")/.."
mkdir -p .logs
log=.logs/r-library.log
: >"$log"
rs=${RSTUDIO_IMAGE:-$(docker image ls atelier/rstudio --format '{{.Repository}}:{{.Tag}}' | head -1)}
rs=${rs:-rocker/rstudio:4.5}
vs=${VSCODE_IMAGE:-$(docker image ls atelier/code-server --format '{{.Repository}}:{{.Tag}}' | head -1)}
for img in "$rs" "$vs"; do
  [ -n "$img" ] && docker image inspect "$img" >/dev/null 2>&1 || { echo "r-library: skipped (image ${img:-atelier/code-server} not on this host)"; exit 0; }
done
echo "RStudio image: $rs; VS Code image: $vs" >>"$log"

home=$(mktemp -d "${TMPDIR:-/tmp}/atelier-rlib-XXXXXX")
chmod 777 "$home"
cleanup() { docker run --rm -v "$home:/h" --entrypoint rm "$rs" -rf /h/R /h/.config >/dev/null 2>&1; rm -rf -- "$home"; }
trap cleanup EXIT

# R as a session runs it: the user's own account ID (not in any image's groups), HOME
# their home folder. Nothing is set up first: the images make the personal library
# and put it first themselves (images/r-setup.sh, 5).
r() { # image, R code
  docker run --rm --network host -u 20123:20123 -e HOME=/home/check -v "$home:/home/check" \
    --entrypoint Rscript "$1" -e "$2"
}
failed=0
check() { # name, image, R code
  if out=$(r "$2" "$3" 2>&1); then echo "ok $1" >>"$log"; else echo "FAIL $1: $(echo "$out" | grep -v '^$' | tail -2 | tr '\n' ' ' | cut -c1-300)" >>"$log"; failed=1; fi
  echo "$out" >>"$log"
}

# A fresh home: the personal library exists and comes first, so install.packages()
# needn't ask for one. Root (a site image installing at build time) gets none.
first='lib <- normalizePath(Sys.getenv("R_LIBS_USER"), mustWork = TRUE); stopifnot(normalizePath(.libPaths()[1]) == lib)'
check "the personal library is first (RStudio)" "$rs" "$first"
check "the personal library is first (VS Code)" "$vs" "$first"
for side in "RStudio:$rs" "VS Code:$vs"; do
  if out=$(docker run --rm --network none -u 0 -e HOME=/tmp/roothome --entrypoint Rscript "${side#*:}" -e 'cat(.libPaths()[1], dir.exists(Sys.getenv("R_LIBS_USER")))' 2>&1) && [ "$out" = "/usr/local/lib/R/site-library FALSE" ]; then
    echo "ok root installs to the site library in ${side%%:*}" >>"$log"
  else echo "FAIL in ${side%%:*}, root's first library is not the site library: $out" >>"$log"; failed=1; fi
done
check "both images use the same personal library" "$rs" 'writeLines(Sys.getenv("R_LIBS_USER"), "/home/check/rs-lib")'
check "(the VS Code image's)" "$vs" 'writeLines(Sys.getenv("R_LIBS_USER"), "/home/check/vs-lib")'
if [ "$(cat "$home/rs-lib" 2>/dev/null)" != "$(cat "$home/vs-lib" 2>/dev/null)" ]; then
  echo "FAIL the personal library paths differ: $(cat "$home/rs-lib") vs $(cat "$home/vs-lib")" >>"$log"; failed=1
fi
check "both images run the same R" "$rs" 'writeLines(R.version.string, "/home/check/rs-ver")'
check "(the VS Code image's R)" "$vs" 'writeLines(R.version.string, "/home/check/vs-ver")'
if [ "$(cat "$home/rs-ver" 2>/dev/null)" != "$(cat "$home/vs-ver" 2>/dev/null)" ]; then
  echo "FAIL the R versions differ: $(cat "$home/rs-ver") vs $(cat "$home/vs-ver")" >>"$log"; failed=1
fi
check "both images have the same site library" "$rs" 'ip <- installed.packages(lib.loc = .Library.site); writeLines(sort(paste(ip[, "Package"], ip[, "Version"])), "/home/check/rs-site")'
check "(the VS Code image's site library)" "$vs" 'ip <- installed.packages(lib.loc = .Library.site); writeLines(sort(paste(ip[, "Package"], ip[, "Version"])), "/home/check/vs-site")'
if ! diff -q "$home/rs-site" "$home/vs-site" >/dev/null 2>&1; then
  echo "FAIL the site libraries differ (only in RStudio <, only in VS Code >): $(diff "$home/rs-site" "$home/vs-site" | grep '^[<>]' | head -8 | tr '\n' ' ')" >>"$log"; failed=1
fi
# Programs that embed R (the Ark kernel behind VS Code's R console, rpy2) load libR.so
# without R's launcher script, so its folder must be on the system library path.
for side in "RStudio:$rs" "VS Code:$vs"; do
  if out=$(docker run --rm --network none --entrypoint sh "${side#*:}" -c 'env -u LD_LIBRARY_PATH ldd "$(R RHOME)/library/utils/libs/utils.so" | grep "not found"'); then
    echo "FAIL in ${side%%:*}, R's libraries are not on the system library path (embedded R fails): $out" >>"$log"; failed=1
  else echo "ok libR.so is on the system library path in ${side%%:*}" >>"$log"; fi
done
# A bare pip install in VS Code is refused, and says to make a project environment
# (images/code-server/externally-managed), not Ubuntu's "apt install python3-xyz".
if out=$(docker run --rm --network none -u 20123:20123 -e HOME=/tmp --entrypoint pip "$vs" install six 2>&1); then
  echo "FAIL in VS Code, a bare pip install wasn't refused: $(echo "$out" | tail -1)" >>"$log"; failed=1
elif echo "$out" | grep -q "python -m venv .venv" && ! echo "$out" | grep -q "apt install"; then
  echo "ok a bare pip install says to make a project environment" >>"$log"
else echo "FAIL in VS Code, pip's refusal doesn't say to make an environment: $(echo "$out" | head -4 | tr '\n' ' ')" >>"$log"; failed=1; fi
# The terminal tools both images' terminals offer (git over SSH, an editor for git
# commit, curl, LFS): a change of base image must not drop them.
for side in "RStudio:$rs" "VS Code:$vs"; do
  if out=$(docker run --rm --network none -u 20123:20123 -e HOME=/tmp --entrypoint sh "${side#*:}" -c 'm=; for t in git git-lfs ssh less nano vi curl wget htop pgrep unzip tmux; do command -v $t >/dev/null || m="$m $t"; done; git lfs version >/dev/null 2>&1 || m="$m (git lfs)"; echo "$m"') && [ -z "$out" ]; then
    echo "ok the terminal tools are there in ${side%%:*}" >>"$log"
  else echo "FAIL in ${side%%:*}, terminal tools missing:$out" >>"$log"; failed=1; fi
done
check "stringi and glue install from RStudio" "$rs" 'install.packages(c("stringi", "glue"), quiet = TRUE); library(stringi); library(glue)'
check "and load in VS Code" "$vs" 'library(stringi); library(glue); stopifnot(stri_trans_toupper("ok") == "OK", glue("{1+1}") == "2")'
check "cli installs from VS Code" "$vs" 'install.packages("cli", quiet = TRUE); library(cli)'
check "and loads in RStudio" "$rs" 'library(cli); stopifnot(nzchar(cli::ansi_strip(cli::col_red("ok"))))'
# A package the image has too (knitr): the user's own copy is the one that loads, so a
# user can update one. Before, the site library came first and its copy always won.
check "a user's own knitr wins over the image's" "$vs" 'install.packages("knitr", quiet = TRUE); stopifnot(dirname(find.package("knitr")) == normalizePath(Sys.getenv("R_LIBS_USER")))'
check "(in RStudio too)" "$rs" 'stopifnot(dirname(find.package("knitr")) == normalizePath(Sys.getenv("R_LIBS_USER")))'

# Secrets kept with keyring persist in the home, in a named keyring as packages that
# store database passwords use (images/r-setup.sh, 4): stored from RStudio, read back
# in another R, in VS Code.
check "keyring stores a password in a named keyring from RStudio" "$rs" 'install.packages("keyring", quiet = TRUE)
  stopifnot(inherits(keyring::default_backend(), "backend_file"))
  keyring::keyring_create("atelier-check", password = ""); keyring::keyring_unlock("atelier-check", password = "")
  keyring::key_set_with_value("db_pwd", "alice", password = "s3cret", keyring = "atelier-check")'
check "and reads it back in VS Code" "$vs" 'keyring::keyring_unlock("atelier-check", password = "")
  stopifnot(keyring::key_get("db_pwd", "alice", keyring = "atelier-check") == "s3cret")'
checks=$(grep -c '^ok ' "$log")
if [ $failed -ne 0 ]; then
  grep '^FAIL ' "$log" >&2
  echo "r-library: FAILED; full log: $log" >&2
  exit 1
fi
echo "r-library: ok — $checks checks, $(cat "$home/rs-ver" | cut -d' ' -f1-3) in $rs and $vs"
