#!/bin/bash
# The stand-in server for scripts/sssd-check.sh, run as root in the image built from
# scripts/sssd/Dockerfile, on the host's network with the host's Docker socket. Set up
# as docs/install.md tells a site admin to: SSSD answers for the accounts (an LDAP
# server standing in for AD), /etc/pam.d/atelier uses pam_sss, and Atelier runs as its
# own non-root account in the docker group, with no access to /etc/shadow.
#
# Stand-in, not the work server: there SSSD's id_provider is ad, joined with
# `realm join`; here it is ldap. pam_sss, nss_sss and Atelier's side are the same.
set -euo pipefail
: "${CHECK_HOMES:?}" "${CHECK_LDAP_PORT:?}" "${CHECK_LDAP_BIND_PW:?}" "${CHECK_DOCKER_GID:?}"
cat >/etc/sssd/sssd.conf <<CONF
[sssd]
services = nss, pam
domains = example

[domain/example]
id_provider = ldap
auth_provider = ldap
ldap_uri = ldap://127.0.0.1:$CHECK_LDAP_PORT
ldap_search_base = dc=example,dc=org
ldap_schema = rfc2307
# A read-only service account, as AD also needs a bind to read users and groups.
ldap_default_bind_dn = cn=readonly,dc=example,dc=org
ldap_default_authtok = $CHECK_LDAP_BIND_PW
# Plain LDAP on loopback in a throwaway check only; AD uses LDAPS or Kerberos.
ldap_auth_disable_tls_never_use_in_production = true
ldap_id_use_start_tls = false
cache_credentials = false
enumerate = false
CONF
chmod 600 /etc/sssd/sssd.conf
sed -i -E 's/^(passwd|group|shadow):.*/\1:         files sss/' /etc/nsswitch.conf
# The PAM service docs/install.md gives.
printf 'auth     required pam_sss.so\naccount  required pam_sss.so\n' >/etc/pam.d/atelier
sssd -D
for _ in $(seq 1 30); do getent passwd alice >/dev/null && break; sleep 0.5; done
# Home folders, as pam_mkhomedir or the site's existing homes would provide.
for u in alice bob; do
  install -d -m 700 -o "$(id -u $u)" -g "$(id -g $u)" "$CHECK_HOMES/$u"
done
getent group "$CHECK_DOCKER_GID" >/dev/null || groupadd -g "$CHECK_DOCKER_GID" hostdocker
useradd -r -M -d /nonexistent -s /usr/sbin/nologin -G "$(getent group "$CHECK_DOCKER_GID" | cut -d: -f1)" atelier
echo "stand-in: $(id alice)"
exec runuser -u atelier -- /check/atelier -config /check/atelier.yaml
