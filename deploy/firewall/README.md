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
install -m 0644 atelier-firewall.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now atelier-firewall
```

If Atelier runs as an account other than `atelier`, or `docker.bridge` isn't
`atelier0`, set them with `systemctl edit atelier-firewall`:

```ini
[Service]
Environment=ATELIER_USER=svc-atelier
Environment=SESSION_BRIDGE=atelier0
```

The unit reloads after `nftables.service`, whose ruleset starts with `flush ruleset`.

## Check it (as root, after Atelier has started a session once)

```sh
deploy/firewall/verify-host.sh rocker/rstudio:4.5
```

It starts a probe session and tries every path above. Run it after installing, and
after any change to the host's firewall or Docker. Without root,
`scripts/firewall-test.sh` (part of `scripts/check.sh`) tests the same rules in a
made-up host inside a user namespace.
