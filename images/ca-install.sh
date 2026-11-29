#!/bin/sh
# Installs the site's CA certificates (copied to /tmp/atelier-ca by the Dockerfile)
# into the system trust store. Runs as root at image build time, never at session start.
set -eu
found=0
for f in /tmp/atelier-ca/*.crt; do
  [ -e "$f" ] || continue
  grep -q -- '-----BEGIN CERTIFICATE-----' "$f" || { echo "$f is not a PEM certificate" >&2; exit 1; }
  if grep -q -- 'PRIVATE KEY' "$f"; then echo "$f holds a private key: remove it" >&2; exit 1; fi
  mkdir -p /usr/local/share/ca-certificates/atelier
  cp -- "$f" /usr/local/share/ca-certificates/atelier/
  found=$((found + 1))
done
update-ca-certificates >/dev/null
rm -rf /tmp/atelier-ca
echo "site CA certificates installed: $found"
