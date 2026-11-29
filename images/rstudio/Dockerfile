# syntax=docker/dockerfile:1
# RStudio session image: the built-in definition's image plus the site's settings.
# Build with scripts/build-images.sh (the build context is images/). BASE must stay the
# definition's Image (internal/ide/rstudio.go); a test checks it.
ARG BASE=rocker/rstudio:4.5
FROM ${BASE}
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

# The time zone R reports (Sys.time(), file times).
ARG TZ=Etc/UTC
ENV TZ=${TZ}

# System libraries and R packages for both R IDEs go in images/r-setup.sh. Add what
# only RStudio sessions need here.
