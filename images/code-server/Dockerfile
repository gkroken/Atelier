# syntax=docker/dockerfile:1
# VS Code (code-server) session image: the built-in definition's image plus the site's
# settings. Build with scripts/build-images.sh (the build context is images/). BASE must
# stay the definition's Image (internal/ide/codeserver.go); a test checks it.
ARG BASE=codercom/code-server:4.145.2
# 1: R and krarkode; 0: neither. Nothing else (it names the krarkode-${R} stage below).
ARG R=1

# krarkode's .vsix, fetched in a stage of its own: the final image mounts it only to
# unpack it, so the file never lands in a layer, and with R=0 the empty stage is
# chosen and nothing is downloaded (atelier-e33d34a-N1). Pinned by version and
# checksum; update both together.
FROM scratch AS krarkode-1
ARG KRARKODE_VERSION=0.1.2
ADD --checksum=sha256:926a56339e428e8d0f22171c008cba4a1adefcdb9a64bad86d37c33b2cb5432a \
    https://github.com/TTTPOB/krarkode/releases/download/v${KRARKODE_VERSION}/krarkode-linux-x64.vsix /krarkode.vsix
FROM scratch AS krarkode-0
FROM krarkode-${R} AS krarkode

FROM ${BASE}
USER root

# The site's CA certificates (images/ca/*.crt), in the system store (git, curl) and for
# Node, which code-server and its extensions run on and which ignores the system store.
COPY ca/ /tmp/atelier-ca/
COPY --chmod=0755 ca-install.sh /usr/local/sbin/atelier-ca-install
RUN /usr/local/sbin/atelier-ca-install
ENV NODE_EXTRA_CA_CERTS=/etc/ssl/certs/ca-certificates.crt

ARG TZ=Etc/UTC
ENV TZ=${TZ}

# R for VS Code: R itself (Debian's r-base, with compilers for packages built from
# source), tmux, which krarkode's console runs in, and unzip (R needs it, and it
# unpacks krarkode below). R=0 leaves R out.
ARG R
ARG CRAN_URL=https://cloud.r-project.org
RUN if [ "$R" = 1 ]; then \
      apt-get update \
      && apt-get install -y --no-install-recommends r-base-core r-base-dev tmux unzip \
      && rm -rf /var/lib/apt/lists/* \
      && printf "options(repos = c(CRAN = '%s'))\n" "$CRAN_URL" >> /etc/R/Rprofile.site; \
    fi
# Typing at an R prompt counts as using the session (Atelier's idle timer).
COPY code-server/atelier-activity.R /tmp/atelier-activity.R
RUN if [ "$R" = 1 ]; then cat /tmp/atelier-activity.R >> /etc/R/Rprofile.site; fi; rm -f /tmp/atelier-activity.R

# krarkode (MIT, github.com/TTTPOB/krarkode): an R console, variables, plots, help, a
# data viewer and completion in VS Code, on Posit's Ark R kernel (MIT), which the
# .vsix bundles. It goes in code-server's built-in extensions, so it isn't written
# into users' home folders and users can't uninstall it by mistake. VS Code enables it
# once the user trusts the folder (Restricted Mode keeps R from running a strange
# folder's .Rprofile).
#
# Ark's log level defaults to warn rather than krarkode's "inherit" (Ark's own default,
# info), which prints a line for every request into the R console. Users can still set
# krarkode.ark.logLevel themselves.
ARG KRARKODE_DEFAULTS='const f=process.argv[1],fs=require("fs"),p=JSON.parse(fs.readFileSync(f,"utf8"));for(const b of [].concat(p.contributes.configuration)){const s=b.properties&&b.properties["krarkode.ark.logLevel"];if(s){s.default="warn";fs.writeFileSync(f,JSON.stringify(p,null,2));process.exit(0)}}console.error("krarkode.ark.logLevel not found in "+f);process.exit(1)'
RUN --mount=type=bind,from=krarkode,target=/tmp/krarkode-src \
    if [ "$R" = 1 ]; then \
      dir=/usr/lib/code-server/lib/vscode/extensions/tttpob.krarkode \
      && mkdir -p /tmp/krarkode "$dir" \
      && unzip -q /tmp/krarkode-src/krarkode.vsix 'extension/*' -d /tmp/krarkode \
      && cp -R /tmp/krarkode/extension/. "$dir"/ \
      && chmod 0755 "$dir"/resources/binaries/linux-x64/ark "$dir"/resources/binaries/linux-x64/vscode-r-ark-sidecar \
      && /usr/lib/code-server/lib/node -e "$KRARKODE_DEFAULTS" "$dir/package.json" \
      && rm -rf /tmp/krarkode; \
    fi

# Add tools every user needs here, for example:
# RUN apt-get update && apt-get install -y --no-install-recommends python3-venv \
#  && rm -rf /var/lib/apt/lists/*

USER 1000
