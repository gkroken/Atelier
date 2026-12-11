# syntax=docker/dockerfile:1
# VS Code (code-server) session image. Build with scripts/build-images.sh (the build
# context is images/).
#
# It is the RStudio session image's base (R_BASE) with code-server added, so the two
# IDEs run the same R build on the same Ubuntu, with the same libraries and package
# repository: a package a user installs from one (into ~/R/<platform>-library/<R
# version>, in their home) loads in the other. Two different bases made compiled
# packages fail across them ("cannot open shared object file"). R_BASE must stay the
# RStudio definition's Image (internal/ide/rstudio.go), and BASE, where code-server
# comes from, the VS Code definition's Image (internal/ide/codeserver.go); a test
# checks both.
ARG BASE=codercom/code-server:4.145.2
ARG R_BASE=rocker/rstudio:4.5
# 1: R and krarkode; 0: neither. Nothing else (it names the krarkode-${R} stage below).
ARG R=1
# 1: Python, with VS Code's Python extension and debugger; 0: neither. Likewise.
ARG PYTHON=1
# 1: Quarto, its VS Code extension, and what it needs to run R and Python chunks;
# 0: none of it. Likewise.
ARG QUARTO=1

# krarkode's .vsix, fetched in a stage of its own: the final image mounts it only to
# unpack it, so the file never lands in a layer, and with R=0 the empty stage is
# chosen and nothing is downloaded (atelier-e33d34a-N1). It is Atelier's fork
# (github.com/gkroken/krarkode, extension gkroken.krarkode-atelier), pinned by
# version and checksum; update both together.
# scripts/build-images.sh KRARKODE_VSIX=<file> builds with a local .vsix instead.
FROM scratch AS krarkode-1
ARG KRARKODE_VERSION=0.6.6
ADD --checksum=sha256:1874eea753bdb8561908be6b24e9d1507af932113287ba15bfe3a511bb893f7e \
    https://github.com/gkroken/krarkode/releases/download/v${KRARKODE_VERSION}/krarkode-linux-x64.vsix /krarkode.vsix
FROM scratch AS krarkode-0
FROM krarkode-${R} AS krarkode

# Microsoft's Python extension and its debugger (both MIT), from Open VSX, the same way:
# pinned by version and checksum, only fetched with PYTHON=1. Not Pylance, which the
# Python extension suggests: its licence allows it only in Microsoft's own VS Code.
# Without it the Python extension uses Jedi for completion and go-to-definition.
FROM scratch AS python-1
ADD --checksum=sha256:4a05e50fee8d6c613a4a17f3ee1c9c0e318f0d9bcfa636dbe079d9c8e1506e05 \
    https://open-vsx.org/api/ms-python/python/linux-x64/2026.10.0/file/ms-python.python-2026.10.0@linux-x64.vsix /python.vsix
ADD --checksum=sha256:c7744af4bf72978f5792624a71c80e2b622a1118574fada3a903d70ac03d5bca \
    https://open-vsx.org/api/ms-python/debugpy/linux-x64/2026.6.0/file/ms-python.debugpy-2026.6.0@linux-x64.vsix /debugpy.vsix
FROM scratch AS python-0
FROM python-${PYTHON} AS python

# Quarto (MIT; it bundles Pandoc, GPL-2.0-or-later, Typst, Deno and Dart Sass) from its
# GitHub release, and the Quarto extension (MIT) from Open VSX. The same way: pinned by
# version and checksum, only fetched with QUARTO=1.
FROM scratch AS quarto-1
ADD --checksum=sha256:64078d1623d9ab89da766591f3410a0756f3737a37efb0897c7e84b863bf092a \
    https://github.com/quarto-dev/quarto-cli/releases/download/v1.11.9/quarto-1.11.9-linux-amd64.deb /quarto.deb
ADD --checksum=sha256:f81a865c511a1c674d020d727b30b0cf499365fe0908ee1edbeb579f116cf22b \
    https://open-vsx.org/api/quarto/quarto/1.139.0/file/quarto.quarto-1.139.0.vsix /quarto.vsix
FROM scratch AS quarto-0
FROM quarto-${QUARTO} AS quarto

FROM ${BASE} AS code-server

FROM ${R_BASE}
USER root

# ---- shared R environment: identical, line for line, in images/rstudio/Dockerfile and
# images/code-server/Dockerfile (a test checks), so both images get the same layers and
# the same R: a user switching IDE finds the same packages and system libraries. ----
# The site's CA certificates (images/ca/*.crt), in the system store: R's downloads,
# curl, git and apt use it. First, as a proxy that intercepts TLS needs it for the rest.
COPY ca/ /tmp/atelier-ca/
COPY --chmod=0755 ca-install.sh /usr/local/sbin/atelier-ca-install
RUN /usr/local/sbin/atelier-ca-install
# An internal CRAN mirror (Posit Package Manager or similar), if you have one. Empty:
# the base image's (a dated snapshot of Posit's binary packages for this Ubuntu).
ARG CRAN_URL=
RUN if [ -n "$CRAN_URL" ]; then \
      printf "options(repos = c(CRAN = '%s'))\n" "$CRAN_URL" >> /usr/local/lib/R/etc/Rprofile.site; \
    fi
# System libraries R packages need, and knitr and rmarkdown (images/r-setup.sh).
COPY --chmod=0755 r-setup.sh /usr/local/sbin/atelier-r-setup
RUN /usr/local/sbin/atelier-r-setup
# ---- end of the shared R environment ----

# code-server itself, as its own image has it: the program (with its own Node) and the
# launcher the definition runs.
COPY --from=code-server /usr/lib/code-server /usr/lib/code-server
COPY --from=code-server /usr/bin/code-server /usr/bin/code-server

# Node, which code-server and its extensions run on, ignores the system store: point it
# at it, site CA included.
ENV NODE_EXTRA_CA_CERTS=/etc/ssl/certs/ca-certificates.crt

ARG TZ=Etc/UTC
ENV TZ=${TZ}

# Installs the extension packages below (with unzip, from the shared part).
COPY --chmod=0755 vsix-install.sh /usr/local/sbin/vsix-install

# R for VS Code: R, its compilers, the system libraries, the site library and tmux
# (krarkode's console runs in it) come from R_BASE and the shared part above. R=0
# leaves out the R extensions; R itself stays, being the base.
ARG R
# R profile additions (R=1): typing at an R prompt counts as using the session
# (Atelier's idle timer), and a new Ark session gets back the workspace its namesake
# had when the session was suspended.
COPY code-server/atelier-activity.R code-server/atelier-r-profile.R /tmp/atelier-r/
RUN if [ "$R" = 1 ]; then cat /tmp/atelier-r/atelier-activity.R /tmp/atelier-r/atelier-r-profile.R >> /usr/local/lib/R/etc/Rprofile.site; fi; rm -rf /tmp/atelier-r

# More R versions beside the image's own (R=1): Posit's builds of R, each in
# /opt/R/<version>, where Posit Workbench admins put R versions. krarkode lists them
# ("R: Select R Version", the R version in the status bar, the Console's "+"); a project
# keeps its choice, and one whose renv.lock records an installed version starts that.
# Each gets the image's Rprofile.site (the package repository, the idle timer, the
# workspace brought back after a suspend); packages go to each version's own user
# library (~/R/<platform>-library/<x.y>), so a build for one R never loads in another;
# the image's site library is built for its own R and isn't on their path.
# Space-separated versions ("4.4.3 4.3.3"); empty: none. Each download must match its
# line in r-versions.sha256 (Posit publishes no checksums); a version with no line there
# stops the build, and the file says how to add one.
ARG R_EXTRA_VERSIONS=
COPY code-server/r-versions.sha256 /tmp/r-versions.sha256
RUN if [ "$R" = 1 ] && [ -n "$R_EXTRA_VERSIONS" ]; then \
      set -e; . /etc/os-release; os="ubuntu-$(echo "$VERSION_ID" | tr -d .)"; arch=$(dpkg --print-architecture); \
      apt-get update; \
      for v in $R_EXTRA_VERSIONS; do \
        deb="$os/r-${v}_1_${arch}.deb"; \
        sum=$(awk -v f="$deb" '$2 == f { print $1 }' /tmp/r-versions.sha256); \
        [ -n "$sum" ] || { echo "R $v: no checksum for $deb in images/code-server/r-versions.sha256 (see its header)" >&2; exit 1; }; \
        curl -fsSL -o "/tmp/r-$v.deb" "https://cdn.posit.co/r/$os/pkgs/r-${v}_1_${arch}.deb"; \
        echo "$sum  /tmp/r-$v.deb" | sha256sum -c --quiet; \
        apt-get install -y --no-install-recommends "/tmp/r-$v.deb"; rm "/tmp/r-$v.deb"; \
        cp /usr/local/lib/R/etc/Rprofile.site "/opt/R/$v/lib/R/etc/Rprofile.site"; \
        "/opt/R/$v/bin/R" --version | head -1; \
      done; \
      rm -rf /var/lib/apt/lists/*; \
    fi; \
    rm -f /tmp/r-versions.sha256

# Python for VS Code: Ubuntu's Python 3 with venv and pip, and "python" as a command
# (python-is-python3: Ubuntu otherwise has only python3, so "python script.py" in a
# terminal would fail where it works on users' own machines). Ubuntu marks its own Python
# as system-managed, so users install packages into a virtual environment, which the
# Python extension creates for them ("Python: Create Environment"); and ipykernel, so
# notebooks and Quarto documents can run Python. PYTHON=0 leaves it out. The debugger
# keeps endpoint files in a folder inside its own extension folder, and fails to
# start if it can't create it; it is made writable here (in the session's container
# only, which has one user). Ubuntu's debugpy command (ipykernel's dependency, which only
# needs the module) is moved aside, so that "debugpy script.py" in a VS Code terminal
# is the debugger's own command, which stops in VS Code; the extension puts its folder
# last on the PATH. python3 -m debugpy still works. atelier-ipython.py makes commands
# in a Python session of krarkode's Console count as activity, as the R hook does.
# A bare "pip install" is refused (Ubuntu marks its Python as system-managed, PEP 668);
# externally-managed replaces Ubuntu's reason, which says to "apt install python3-xyz"
# (users can't), with how to make a project environment. Diverted, so an upgrade of
# Ubuntu's Python keeps it.
ARG PYTHON
ARG PIP_INDEX_URL=
RUN --mount=type=bind,from=python,target=/tmp/python-src \
    --mount=type=bind,source=code-server/atelier-ipython.py,target=/tmp/atelier-ipython.py \
    --mount=type=bind,source=code-server/externally-managed,target=/tmp/externally-managed \
    if [ "$PYTHON" = 1 ]; then \
      apt-get update \
      && apt-get install -y --no-install-recommends python3 python-is-python3 python3-venv python3-pip python3-ipykernel \
      && rm -rf /var/lib/apt/lists/* \
      && vsix-install /tmp/python-src/python.vsix ms-python.python \
      && vsix-install /tmp/python-src/debugpy.vsix ms-python.debugpy \
      && mkdir -m 1777 /usr/lib/code-server/lib/vscode/extensions/ms-python.debugpy/.noConfigDebugAdapterEndpoints \
      && dpkg-divert --quiet --rename --divert /usr/bin/debugpy.debian /usr/bin/debugpy \
      && install -D -m 0644 /tmp/atelier-ipython.py /etc/ipython/ipython_kernel_config.py \
      && managed="$(python3 -c 'import sysconfig; print(sysconfig.get_path("stdlib"))')/EXTERNALLY-MANAGED" \
      && dpkg-divert --quiet --rename --divert "$managed.debian" "$managed" \
      && install -m 0644 /tmp/externally-managed "$managed" \
      && if [ -n "$PIP_INDEX_URL" ]; then printf '[global]\nindex-url = %s\n' "$PIP_INDEX_URL" > /etc/pip.conf; fi; \
    fi

# Quarto: the CLI, the extension ("Quarto Document" in File > New File, preview,
# render, run cells in the editor), knitr and rmarkdown so documents can run R (R=1),
# and Jupyter's nbclient and nbformat so they can run Python (PYTHON=1; ipykernel is
# above). knitr and rmarkdown come with the shared R environment. QUARTO=0 leaves it
# out. quarto-cells.js lets Run Cell send R and Python cells to krarkode's Console when
# the R or Jupyter extension isn't installed (see its header).
ARG QUARTO
RUN --mount=type=bind,from=quarto,target=/tmp/quarto-src \
    --mount=type=bind,source=code-server/quarto-cells.js,target=/tmp/quarto-cells.js \
    if [ "$QUARTO" = 1 ]; then \
      pkgs="" \
      && if [ "$PYTHON" = 1 ]; then pkgs="$pkgs python3-nbclient python3-nbformat python3-jupyter-core python3-yaml"; fi \
      && cp /tmp/quarto-src/quarto.deb /tmp/quarto.deb \
      && apt-get update \
      && apt-get install -y --no-install-recommends /tmp/quarto.deb $pkgs \
      && rm -rf /var/lib/apt/lists/* /tmp/quarto.deb \
      && vsix-install /tmp/quarto-src/quarto.vsix quarto.quarto \
      && /usr/lib/code-server/lib/node /tmp/quarto-cells.js /usr/lib/code-server/lib/vscode/extensions/quarto.quarto "$R" "$PYTHON"; \
    fi

# (Installed after Python and Quarto, so a new krarkode release rebuilds only this layer
# and the ones after it, not their package installs.)
# krarkode (MIT, github.com/TTTPOB/krarkode, here Atelier's fork of it): an R console, variables, plots, help, a
# data viewer and completion in VS Code, on Posit's Ark R kernel (MIT), which the
# .vsix bundles. It goes in code-server's built-in extensions, so it isn't written
# into users' home folders and users can't uninstall it by mistake. VS Code enables it
# once the user trusts the folder (Restricted Mode keeps R from running a strange
# folder's .Rprofile).
#
# The fork works the way Positron does: R runs in a Console tab next to the Terminal,
# Variables, Plots and Viewer open in a "Session" side bar on the right when a
# session starts, running R code starts a session if there is none (named "R",
# "R-2", ...; users rename them), and Ark logs to a file, not into the console.
# Python sessions (ipykernel, in the project's Python) run in the same Console.
#
# Before a suspend, the definition runs /usr/local/libexec/atelier/before-suspend,
# which saves each running Ark session's workspace (before-suspend.sh).
#
# A new user's keybindings (the definition copies /usr/local/share/atelier/keybindings.json
# when they have none) are krarkode's list that leaves the run keys it shares with the
# R extension (vscode-R: Ctrl+Enter, Ctrl+Shift+S, Alt+Enter, Ctrl+Shift+Enter,
# Ctrl+Alt+B and E, and their Cmd forms for a browser on a Mac) to krarkode. Without
# vscode-R they change nothing. VS Code gives a
# key two extensions bind under the same condition to whichever it loaded last, and no
# extension can take a key from another; the user's keybindings can (the user's decision
# of 2026-12-11: krarkode's Console is the R).
#
# "R File" in File > New File comes from a small Atelier extension (atelier-r/).
COPY code-server/atelier-r/ /tmp/atelier-r-ext/extension/
COPY --chmod=0755 code-server/before-suspend.sh /tmp/before-suspend
RUN --mount=type=bind,from=krarkode,target=/tmp/krarkode-src \
    if [ "$R" = 1 ]; then \
      dir=/usr/lib/code-server/lib/vscode/extensions/gkroken.krarkode-atelier \
      && vsix-install /tmp/krarkode-src/krarkode.vsix gkroken.krarkode-atelier \
      && chmod 0755 "$dir"/resources/binaries/linux-x64/ark "$dir"/resources/binaries/linux-x64/vscode-r-ark-sidecar \
      && cp -R /tmp/atelier-r-ext/extension /usr/lib/code-server/lib/vscode/extensions/atelier.r \
      && install -D -m 0755 /tmp/before-suspend /usr/local/libexec/atelier/before-suspend \
      && install -D -m 0644 "$dir"/resources/vscode-r-keybindings.json /usr/local/share/atelier/keybindings.json; \
    fi; \
    rm -rf /tmp/atelier-r-ext /tmp/before-suspend

# The site's default settings, as a built-in extension (atelier-defaults/package.json,
# contributes.configurationDefaults). Users' own settings still win. Built-in AI
# features are off: without a Copilot account the Chat panel only asks the user to
# sign in, and when a session reloads it can take the keyboard focus, so typing went
# into the chat box instead of the editor. Users who want it switch it back on
# (chat.disableAIFeatures: false). A terminal opened before the Python extension has
# finished starting (right after a resume, say) gets the project's environment
# activated once it has (python.terminal.activateEnvInCurrentTerminal), as terminals
# opened later do, so a resumed session's terminal runs the project's .venv like
# before the suspend. Ports are forwarded (with VS Code's "open in browser" notice) when
# a terminal prints their URL (remote.autoForwardPortsSource: output), not whenever any
# process listens: R's and Python's kernels listen on 6 to 8 ports each, which filled the
# Ports view and could pop up notices for ports nobody can open. A server started in a
# terminal (http.server, Streamlit, Quarto) prints its URL and is offered as before;
# krarkode opens Shiny and other apps from the Console itself. If a user installs the R
# extension (vscode-R), its language server is off (r.lsp.enabled: false): Ark's knows
# the session, two would double completions and diagnostics, and the image has no R
# languageserver package, so vscode-R would ask every user to install it. krarkode's
# notice about vscode-R's keys is off too (krarkode.warnAboutRExtension), since the
# keybindings above already settle them. Add other defaults there.
COPY code-server/atelier-defaults/ /usr/lib/code-server/lib/vscode/extensions/atelier.defaults/

# Add tools every user needs here, for example:
# RUN apt-get update && apt-get install -y --no-install-recommends git-lfs \
#  && rm -rf /var/lib/apt/lists/*

USER 1000
