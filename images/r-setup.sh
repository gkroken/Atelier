#!/bin/sh
# R setup shared by the RStudio and VS Code session images, run first in both, right
# after their common base (images/rstudio's BASE, images/code-server's R_BASE), so the
# two get the same layer and so the same R environment: a user can switch IDE and find
# the same packages, and a package installed in one loads in the other.
#
# 1. System libraries R packages need: the runtime libraries Posit's binary packages
#    link to (without them a package installs and then fails to load, "libuv.so.1:
#    cannot open shared object file"), and their headers, so packages that have no
#    binary build from source (GitHub packages, an internal mirror of sources). Chosen
#    for what analysis teams install; scripts/r-packages-check.sh tries a list or a
#    whole project. Add to it here, for both IDEs at once.
#    And the terminal tools users expect in either IDE's terminal (VS Code's, RStudio's
#    Terminal and Git pane): ssh for git over SSH, an editor for git commit, curl and
#    wget, git-lfs, less, htop, tmux (which also runs the
#    VS Code R console). scripts/r-library-check.sh checks they are there.
# 2. R's own library folder on the system's library path. The base image keeps
#    libR.so in /usr/local/lib/R/lib, which only the R launcher script adds; programs
#    that load R directly (the Ark kernel behind VS Code's R console, rpy2) then fail
#    with "utils.so: libR.so: cannot open shared object file".
# 3. R packages every session has in its site library: knitr and rmarkdown (rendering
#    R Markdown and Quarto documents in either IDE), from the base image's repository.
# 4. The keyring package stores secrets in an encrypted file in the user's home
#    (~/.config/r-keyring), kept across sessions. Without a desktop secret service it
#    would pick its "env" backend: nothing is kept, and named keyrings (as packages
#    that store database passwords use: keyring_create("x")) fail with "attempt to
#    apply non-function". Users can still choose another backend.
# 5. The user's personal library (R_LIBS_USER, in their home) comes first and exists
#    from the start, as in RStudio Server and plain R. The base image's Renviron.site
#    put the site library first (R_LIBS), which works in rocker images because their
#    users are in the group that may write to it; Atelier's real accounts are not. So
#    every session's first install.packages() asked "Would you like to use a personal
#    library instead?", and a newer version a user installed of a package the image
#    has (knitr, rmarkdown) never loaded, as the image's copy came first. Not for root:
#    packages a site image installs while it is built still go to the site library.
set -eu
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends \
  pkg-config cmake \
  libcurl4-openssl-dev libssl-dev libxml2-dev libicu-dev zlib1g-dev libbz2-dev liblzma-dev libzstd-dev \
  libuv1-dev libsodium-dev libgit2-dev libsecret-1-dev libglpk-dev \
  unixodbc-dev libpq-dev \
  libgdal-dev libgeos-dev libproj-dev libudunits2-dev \
  libfontconfig1-dev libfreetype-dev libharfbuzz-dev libfribidi-dev \
  libpng-dev libjpeg-dev libtiff-dev libwebp-dev libcairo2-dev \
  libnode-dev \
  git git-lfs openssh-client less nano vim-tiny curl wget htop procps unzip tmux
git lfs install --system
rm -rf /var/lib/apt/lists/*
echo "$(R RHOME)/lib" >/etc/ld.so.conf.d/atelier-r.conf
ldconfig
install2.r --error --skipinstalled knitr rmarkdown
# keyring's encrypted file backend by default (no desktop keychain in a container).
# ${VAR-default}: a backend the container's environment sets (a site image's ENV)
# still wins; Renviron files otherwise overwrite it (atelier-9a0024e-N1).
echo 'R_KEYRING_BACKEND=${R_KEYRING_BACKEND-file}' >>"$(R RHOME)/etc/Renviron.site"
# 5: without R_LIBS, R's own order applies: R_LIBS_USER (if it exists), the site
# library, R's library. The folder is made at startup, so it is there and first.
sed -i '/^R_LIBS=/d' "$(R RHOME)/etc/Renviron.site"
cat >>"$(R RHOME)/etc/Rprofile.site" <<'EOR'
# Atelier: the user's personal library exists and comes first (images/r-setup.sh, 5).
local({
  lib <- Sys.getenv("R_LIBS_USER")
  if (nzchar(lib) && Sys.info()[["effective_user"]] != "root" && !dir.exists(lib) &&
      dir.create(lib, recursive = TRUE, showWarnings = FALSE)) {
    .libPaths(c(lib, .libPaths()))
  }
})
EOR
rm -rf /tmp/downloaded_packages
