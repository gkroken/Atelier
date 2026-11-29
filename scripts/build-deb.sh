#!/usr/bin/env bash
# Build the atelier Debian/Ubuntu package (docs/install.md, section 2).
#
#   scripts/build-deb.sh [version]     # default: 0.<date>~git<commit>, e.g. 0.20261129~gitb0d84b5
#
# Writes dist/atelier_<version>_amd64.deb and prints its path. Needs Go, a C compiler
# and the PAM headers (libpam0g-dev), and dpkg-deb. Build on Ubuntu 22.04 or newer:
# the binary needs glibc 2.34 or newer, which the package's Depends says.
#
# What goes where (paths a package uses, not /usr/local):
#   /usr/bin/atelier                         the program
#   /usr/lib/systemd/system/atelier*.service Atelier, and the host firewall with its check timer
#   /usr/sbin/atelier-firewall-load          loads the firewall table
#   /etc/atelier/atelier.nft                 the firewall rules (conffile)
#   /etc/pam.d/atelier                       pam_sss for auth and account (conffile)
#   /usr/share/atelier/                      install.md, the example config, the firewall
#                                            README and verify-host.sh (not under doc/:
#                                            minimized Ubuntu images drop /usr/share/doc)
#   /usr/share/doc/atelier/copyright         Apache-2.0 and NOTICE (kept even there)
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:-0.$(date +%Y%m%d)~git$(git rev-parse --short=7 HEAD)}
[[ $version =~ ^[0-9][A-Za-z0-9.+~-]*$ ]] || { echo "build-deb: bad version $version" >&2; exit 2; }
mkdir -p .logs dist
root=$(mktemp -d "${TMPDIR:-/tmp}/atelier-deb-XXXXXX")
trap 'rm -rf -- "$root"' EXIT

CGO_ENABLED=1 go build -trimpath -o "$root/usr/bin/atelier" ./cmd/atelier
install -d -m 0755 "$root/DEBIAN" "$root/usr/lib/systemd/system" "$root/usr/sbin" \
  "$root/etc/pam.d" "$root/etc/atelier/tls" "$root/usr/share/atelier" "$root/usr/share/doc/atelier"
sed "s|@VERSION@|$version|" deploy/deb/control >"$root/DEBIAN/control"
install -m 0755 deploy/deb/postinst deploy/deb/prerm deploy/deb/postrm "$root/DEBIAN/"
# The units name /usr/local paths for a hand install; a package uses /usr.
for u in deploy/systemd/atelier.service deploy/firewall/atelier-firewall.service \
         deploy/firewall/atelier-firewall-check.service deploy/firewall/atelier-firewall-check.timer; do
  sed -e 's|/usr/local/bin/atelier|/usr/bin/atelier|g' -e 's|/usr/local/sbin/|/usr/sbin/|g' \
    "$u" >"$root/usr/lib/systemd/system/$(basename "$u")"
done
install -m 0755 deploy/firewall/atelier-firewall-load "$root/usr/sbin/"
install -m 0644 deploy/firewall/atelier.nft "$root/etc/atelier/"
printf 'auth     required pam_sss.so\naccount  required pam_sss.so\n' >"$root/etc/pam.d/atelier"
install -m 0644 docs/install.md deploy/config/atelier.example.yaml "$root/usr/share/atelier/"
install -m 0644 deploy/firewall/README.md "$root/usr/share/atelier/firewall.md"
install -m 0755 deploy/firewall/verify-host.sh "$root/usr/share/atelier/"
# Debian's copyright file: the licence (Ubuntu ships its text in common-licenses) and
# NOTICE, which names the third-party parts linked into the binary.
{
  cat NOTICE
  printf '\nThe Apache License 2.0 in full: /usr/share/common-licenses/Apache-2.0\n'
} >"$root/usr/share/doc/atelier/copyright"
printf '/etc/atelier/atelier.nft\n/etc/pam.d/atelier\n' >"$root/DEBIAN/conffiles"
size=$(du -sk --exclude=DEBIAN "$root" | cut -f1)
echo "Installed-Size: $size" >>"$root/DEBIAN/control"
chmod 0755 "$root"
chmod -R u=rwX,go=rX "$root/usr" "$root/etc/pam.d" "$root/etc/atelier/atelier.nft"
out=dist/atelier_${version}_amd64.deb
dpkg-deb --root-owner-group -Zxz --build "$root" "$out" >.logs/build-deb.log 2>&1 ||
  { echo "build-deb: FAILED; see .logs/build-deb.log" >&2; exit 1; }
echo "$out"
