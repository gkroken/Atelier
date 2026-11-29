# syntax=docker/dockerfile:1
# JupyterLab session image: the built-in definition's image plus the site's settings.
# Build with scripts/build-images.sh (the build context is images/). BASE must stay the
# definition's Image (internal/ide/jupyter.go); a test checks it.
ARG BASE=quay.io/jupyter/minimal-notebook:lab-4.6.5
FROM ${BASE}
USER root

# The site's CA certificates (images/ca/*.crt). Conda's Python, pip and conda carry
# their own CA bundles and ignore the system store, so all three are pointed at it.
COPY ca/ /tmp/atelier-ca/
COPY --chmod=0755 ca-install.sh /usr/local/sbin/atelier-ca-install
RUN /usr/local/sbin/atelier-ca-install
ENV SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt \
    REQUESTS_CA_BUNDLE=/etc/ssl/certs/ca-certificates.crt \
    PIP_CERT=/etc/ssl/certs/ca-certificates.crt
RUN conda config --system --set ssl_verify /etc/ssl/certs/ca-certificates.crt

# An internal Python package index (a PyPI mirror), if you have one. Empty: pypi.org.
ARG PIP_INDEX_URL=
RUN if [ -n "$PIP_INDEX_URL" ]; then \
      printf '[global]\nindex-url = %s\n' "$PIP_INDEX_URL" > /etc/pip.conf; \
    fi

ARG TZ=Etc/UTC
ENV TZ=${TZ}

# Add packages every user needs here, for example:
# RUN mamba install -y -n base pandas matplotlib && mamba clean -afy

USER ${NB_UID}
