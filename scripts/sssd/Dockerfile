# The stand-in server for scripts/sssd-check.sh: Ubuntu with SSSD, pam_sss and
# nss_sss, as docs/install.md sets up an AD-joined host (LDAP standing in for AD).
FROM ubuntu:24.04
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      sssd-ldap libpam-sss libnss-sss ldap-utils ca-certificates \
    && rm -rf /var/lib/apt/lists/*
