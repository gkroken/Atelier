# Example: an Atelier R image (RStudio or VS Code) with what a site's databases need,
# for sites whose R code connects to Oracle or through ODBC data source names. Not
# built by scripts/build-images.sh: copy this folder, put in your own DSNs and TNS
# aliases, and build it on top of an image that script built (docs/install.md,
# "Databases: Oracle and ODBC").
#
#   docker build --build-arg BASE=atelier/rstudio:2026.12.01 \
#     -t atelier/rstudio-db:2026.12.01 images/examples/oracle-odbc
#
# What it adds, and why each part matters:
# - Oracle Instant Client (basic, SDK, ODBC driver). Without it ROracle still installs
#   and loads (Posit's binary doesn't link the client), but connecting fails, often
#   by killing R with a segfault (in RStudio, "R session aborted") when it is the
#   session's first database call.
# - NLS_LANG with AL32UTF8. Without it the client talks ASCII: Norwegian (and every
#   other non-ASCII) letters come back from Oracle as "???", silently. The part
#   before the dot is the client's language and territory: AMERICAN_AMERICA is
#   Oracle's default. Set yours (NORWEGIAN_NORWAY, ...) only if your queries expect
#   its message language, date formats and decimal comma (NLS_NUMERIC_CHARACTERS):
#   it changes how SQL converts strings to numbers (atelier-4d54822-N1).
# - unixODBC with the PostgreSQL and Oracle drivers, and the site's DSNs in
#   /etc/odbc.ini, for dbConnect(odbc::odbc(), dsn = "...").
# - The site's TNS aliases in tnsnames.ora (TNS_ADMIN), for Oracle by alias.
#
# The build downloads Instant Client from Oracle, pinned by version and checksum; its
# use is governed by Oracle's own terms (the *_LICENSE files it installs). Atelier
# neither ships nor redistributes it.
#
# Tested with both Atelier R images against Oracle Database 23 Free and PostgreSQL 16:
# ROracle and RPostgres connections, ODBC DSNs to each, and Norwegian letters both
# ways.
ARG BASE=atelier/rstudio
FROM ${BASE}
USER root
ARG IC=https://download.oracle.com/otn_software/linux/instantclient/2326000
# Each step in the loop stops the build itself: set -e doesn't apply inside a loop
# that is part of an && chain (atelier-4d54822-F1).
RUN set -eu; apt-get update \
 && apt-get install -y --no-install-recommends unzip libaio1t64 unixodbc odbc-postgresql \
 && ln -sf /usr/lib/x86_64-linux-gnu/libaio.so.1t64 /usr/lib/x86_64-linux-gnu/libaio.so.1 \
 && cd /tmp \
 && for p in "basic d6c79cbcf0ff209363e779855c690d4fc730aed847e9198a2c439bcf34760af5" \
             "sdk 3865ff066a9c73b8b4e7d2df1ebbe9c06e39c7a1f764d9742ff457eb8b0945fc" \
             "odbc e4e715d2dbf7f1c6907adceb8a62bea33d3ae2ae4466118df346b6c213af4fb4"; do \
      set -- $p; \
      curl -fsSL -o "ic-$1.zip" "$IC/instantclient-$1-linux.x64-23.26.0.0.0.zip" || exit 1; \
      echo "$2  ic-$1.zip" | sha256sum -c - || exit 1; \
      unzip -oq "ic-$1.zip" -d /opt/oracle || exit 1; \
    done \
 && ln -s /opt/oracle/instantclient_23_26 /opt/oracle/instantclient \
 && echo /opt/oracle/instantclient >/etc/ld.so.conf.d/oracle-instantclient.conf && ldconfig \
 && printf '[Oracle 23 ODBC driver]\nDescription = Oracle ODBC driver\nDriver = /opt/oracle/instantclient/libsqora.so.23.1\n' >>/etc/odbcinst.ini \
 && mkdir -p /opt/oracle/network/admin \
 && printf 'NLS_LANG=AMERICAN_AMERICA.AL32UTF8\nTNS_ADMIN=/opt/oracle/network/admin\nOCI_LIB64=/opt/oracle/instantclient\nOCI_INC=/opt/oracle/instantclient/sdk/include\n' \
      >>"$(R RHOME)/etc/Renviron.site" \
 && rm -rf /tmp/ic-*.zip /var/lib/apt/lists/*
# R reads Renviron.site; terminals and other programs (isql, sqlplus) read these.
ENV NLS_LANG=AMERICAN_AMERICA.AL32UTF8 TNS_ADMIN=/opt/oracle/network/admin
# The site's own: replace both files with yours.
COPY tnsnames.ora /opt/oracle/network/admin/tnsnames.ora
COPY odbc.ini /etc/odbc.ini
