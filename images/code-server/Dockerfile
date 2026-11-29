# syntax=docker/dockerfile:1
# VS Code (code-server) session image: the built-in definition's image plus the site's
# settings. Build with scripts/build-images.sh (the build context is images/). BASE must
# stay the definition's Image (internal/ide/codeserver.go); a test checks it.
ARG BASE=codercom/code-server:4.145.2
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

# Add tools every user needs here, for example:
# RUN apt-get update && apt-get install -y --no-install-recommends python3-venv \
#  && rm -rf /var/lib/apt/lists/*

USER 1000
