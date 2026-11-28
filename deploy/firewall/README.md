# Host firewall for the session network

IDEs run with their own login off; Atelier's proxy is the only gate (ADR-0015). This
nftables table keeps every other path to and from a session closed:

| Path | Allowed? |
|---|---|
| session -> another session | no (Docker: the network has ICC off) |
| session -> the host's own services (anything on 0.0.0.0, the gateway address) | no |
| session -> ports other containers publish on the host | no |
| session -> link-local addresses (cloud metadata) | no |
| session -> DNS, the internet and the LAN | yes |
| Atelier's account -> session (the proxy) | yes |
| other host accounts, other containers, the LAN -> session | no |

Every rule matches only the session bridge (`docker.bridge` in atelier.yaml, default
`atelier0`), so nothing else on the host changes, Docker's own rules included.

## Install (as root, once)

```sh
install -D -m 0644 atelier.nft /etc/atelier/atelier.nft
install -m 0755 atelier-firewall-load /usr/local/sbin/
install -m 0644 atelier-firewall.service atelier-firewall-check.service \
  atelier-firewall-check.timer /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now atelier-firewall atelier-firewall-check.timer
```

If Atelier runs as an account other than `atelier`, or `docker.bridge` isn't
`atelier0`, say so in `/etc/atelier/firewall.env`, then
`systemctl reload atelier-firewall`:

```sh
ATELIER_USER=svc-atelier
SESSION_BRIDGE=atelier0
```

**Staying loaded.** Anything that flushes the whole ruleset removes this table too.
`nftables.service` does that when it starts and reloads, so the unit loads after its
start and reloads after its reload (`ReloadPropagatedFrom=`). For flushes systemd
doesn't see (a hand-run `nft flush ruleset`, a tool that replaces the whole ruleset),
`atelier-firewall-check.timer` checks every minute and loads the table again, with a
line in the journal (`journalctl -u atelier-firewall-check`). So such a flush leaves
sessions unprotected for up to a minute: don't flush the ruleset on an Atelier host;
reload what you changed instead. The check does nothing while you've stopped
`atelier-firewall` on purpose.

**Restarting `nftables.service` also wipes Docker's rules.** Debian's and Ubuntu's
`/etc/nftables.conf` starts with `flush ruleset`, which removes Docker's own NAT and
forwarding rules along with everything else. Atelier's table comes back (above), but
Docker's don't until Docker restarts: containers can't publish ports or reach the
network. After restarting nftables, run `systemctl restart docker` (running sessions
stop; Atelier adopts none of them, as their containers stop). Prefer `systemctl
reload nftables` with a config that doesn't flush the whole ruleset.

## Check it (as root, after Atelier has started a session once)

```sh
deploy/firewall/verify-host.sh rocker/rstudio:4.5
```

It starts a probe session and tries every path above. Run it after installing, and
after any change to the host's firewall or Docker. Without root,
`scripts/firewall-test.sh` (part of `scripts/check.sh`) tests the same rules in a
made-up host inside a user namespace.
