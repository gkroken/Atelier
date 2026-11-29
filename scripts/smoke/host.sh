#!/bin/bash
# The stand-in server for scripts/smoke.sh, run as root inside an ubuntu:24.04
# container on the host's network with the host's Docker socket. It makes two real
# accounts with passwords, an admin group, a PAM service, and an "atelier" account
# that runs Atelier, then execs Atelier as that account.
#
# Stand-in, not the work server: there pam_sss checks passwords against AD and Atelier
# needs no special rights (ADR-0017). Here pam_unix checks /etc/shadow, which a
# non-root process can only read through the shadow group, so atelier joins it.
set -euo pipefail
: "${SMOKE_HOMES:?}" "${SMOKE_PASSWORD:?}" "${SMOKE_DOCKER_GID:?}"
groupadd -g 21000 atelier-admins
groupadd -g 21001 power
useradd -u 20001 -U -G atelier-admins,power -m -d "$SMOKE_HOMES/alice" -s /bin/bash alice
useradd -u 20002 -U -m -d "$SMOKE_HOMES/bob" -s /bin/bash bob
printf 'alice:%s\nbob:%s\n' "$SMOKE_PASSWORD" "$SMOKE_PASSWORD" | chpasswd
chmod 700 "$SMOKE_HOMES/alice" "$SMOKE_HOMES/bob"
getent group "$SMOKE_DOCKER_GID" >/dev/null || groupadd -g "$SMOKE_DOCKER_GID" hostdocker
useradd -r -M -d /nonexistent -s /usr/sbin/nologin -G shadow,"$(getent group "$SMOKE_DOCKER_GID" | cut -d: -f1)" atelier
printf 'auth required pam_unix.so\naccount required pam_unix.so\n' > /etc/pam.d/atelier
exec runuser -u atelier -- /smoke/atelier -config /smoke/atelier.yaml
