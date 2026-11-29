# syntax=docker/dockerfile:1
# RStudio session image: the built-in definition's image plus the site's settings.
# Build with scripts/build-images.sh (the build context is images/). BASE must stay the
# definition's Image (internal/ide/rstudio.go); a test checks it.
ARG BASE=rocker/rstudio:4.5
FROM ${BASE}
USER root

# The site's CA certificates (images/ca/*.crt). R's download.file, install.packages
# and the curl and httr packages use the system store.
COPY ca/ /tmp/atelier-ca/
COPY --chmod=0755 ca-install.sh /usr/local/sbin/atelier-ca-install
RUN /usr/local/sbin/atelier-ca-install

# An internal CRAN mirror (Posit Package Manager or similar), if you have one. Empty:
# the base image's (a dated public snapshot, so builds are reproducible).
ARG CRAN_URL=
RUN if [ -n "$CRAN_URL" ]; then \
      printf "options(repos = c(CRAN = '%s'))\n" "$CRAN_URL" >> /usr/local/lib/R/etc/Rprofile.site; \
    fi

# The time zone R reports (Sys.time(), file times).
ARG TZ=Etc/UTC
ENV TZ=${TZ}

# Add system libraries and R packages every user needs here, for example:
# RUN apt-get update && apt-get install -y --no-install-recommends libpq-dev \
#  && rm -rf /var/lib/apt/lists/*
# RUN install2.r --error --skipinstalled DBI RPostgres
