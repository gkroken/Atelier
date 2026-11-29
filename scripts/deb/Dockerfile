# The stand-in server for scripts/deb-check.sh: Ubuntu 24.04 booting systemd, with what
# the atelier package depends on already installed (Docker, nftables, PAM) and
# PostgreSQL, so `apt install ./atelier_*.deb` needs no network. PostgreSQL is pinned
# to 5432: built on the host's network, Ubuntu's package picks another port if 5432 is
# taken there. Run privileged, in its
# own network namespace: its nftables and Docker are its own, never the host's.
FROM ubuntu:24.04
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      systemd systemd-sysv dbus docker.io nftables iptables postgresql adduser \
      libpam0g libpam-sss curl ca-certificates fuse-overlayfs \
    && rm -rf /var/lib/apt/lists/* \
    && systemctl mask systemd-logind.service getty.target console-getty.service \
         systemd-udevd.service systemd-udevd-kernel.socket systemd-udevd-control.socket \
    && sed -i -E 's/^port = [0-9]+/port = 5432/' /etc/postgresql/*/main/postgresql.conf \
    && mkdir -p /etc/docker && printf '{"storage-driver":"fuse-overlayfs"}\n' >/etc/docker/daemon.json
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
