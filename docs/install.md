# Installing Atelier

For a site administrator putting Atelier on their own server: one Linux host, its
users signing in with their Active Directory accounts (through SSSD) or through the
organisation's single sign-on (OpenID Connect), or both. Each step says how it has
been checked; **"Not yet tried"** marks what waits for a real server.

How it works inside: [`implementation.md`](implementation.md).

## 1. What you need

| | |
|---|---|
| **Host** | One Linux x86-64 server. Sized for your users: the example config is shaped for about 64 CPUs and 256 GB of memory for 20 to 60 users. Ubuntu 24.04 is what the checks use. |
| **Docker Engine** | Docker CE or the distribution's package. Atelier talks to its socket. |
| **PostgreSQL** | 14 or newer, on the host or elsewhere. |
| **Accounts** | The host is joined to AD through SSSD, so `getent passwd <name>` and `id <name>` answer for your users, and their home folders exist on the host (local disk or NFS). Atelier has no LDAP settings of its own: it takes account IDs and groups from the OS. |
| **DNS** | Two names for the host, for example `atelier.example.org` (sign-in, home page, admin) and `sessions.atelier.example.org` (the IDEs). Two names keep the IDEs away from Atelier's own cookies (ADR-0016). |
| **TLS** | One certificate naming both hosts (two subjectAltNames), from your internal CA. Atelier serves https itself; no reverse proxy goes in front. |
| **To build** | Go 1.27, a C compiler and the PAM headers (`apt install golang gcc libpam0g-dev`, or Go from go.dev). Build on any machine of the same distribution. |

**Moving from another server (Posit Workbench):** the new host must map AD users to
the **same account IDs** as the old one, or existing home folders will look like
someone else's. Copy the old host's SSSD ID-mapping settings (`ldap_id_mapping`,
`ldap_idmap_range_*`, or the POSIX attributes it uses), then compare `id alice` on both.

## 2. Build and install the binary

```sh
git clone <atelier repository> && cd Atelier
go build -o atelier ./cmd/atelier
sudo install -m 0755 atelier /usr/local/bin/atelier
```

## 3. Atelier's account

Atelier runs as its own system account, never as root (ADR-0017). It needs the
`docker` group to start containers. **Membership of `docker` is root-equivalent:**
no other account on the host should have it.

```sh
sudo useradd --system --home-dir /nonexistent --shell /usr/sbin/nologin atelier
sudo usermod -aG docker atelier
sudo install -d -m 0750 -o root -g atelier /etc/atelier /etc/atelier/tls
```

## 4. The database

On the database server, once:

```sh
sudo -u postgres createuser atelier
sudo -u postgres createdb -O atelier atelier
```

The default `database.url` (`postgres:///atelier?host=/var/run/postgresql`) reaches a
local server over its socket as the `atelier` account with no password (peer
authentication). For a remote server, use a `postgres://` URL **without** a password,
and set `PGPASSWORD` in `/etc/atelier/atelier.env` or use a `.pgpass` file. Atelier
creates and upgrades its tables itself at startup.

## 5. Certificate

Put the certificate chain (the certificate, then any intermediates) and its key in
`/etc/atelier/tls/`:

```sh
sudo install -m 0644 -o root -g atelier fullchain.pem /etc/atelier/tls/
sudo install -m 0640 -o root -g atelier privkey.pem   /etc/atelier/tls/
```

Atelier reloads them when they change: a renewal needs no restart.

**Your internal CA** must be in the host's trust store if Atelier talks to anything
signed by it (an OIDC provider, for example): `sudo cp internal-root.crt
/usr/local/share/ca-certificates/ && sudo update-ca-certificates`.

## 6. atelier.yaml

Start from [`deploy/config/atelier.example.yaml`](../deploy/config/atelier.example.yaml).
Every setting is explained in it. Copy it to `/etc/atelier/atelier.yaml` and change at
least `server.mainHost`, `server.sessionsHost`, `auth` (below), `limits` and `admin`.
Keep the file in git: it is the installation's source of truth (ADR-0018).

Secrets never go in the file: write `${NAME}`, and set `NAME='value'` in
`/etc/atelier/atelier.env` (mode 0600, owned by root; systemd reads it before
starting Atelier as its own account). Put each value in single quotes: systemd and
the config check below then both read it as it is, spaces, `$` and `;` included. A
value can't itself contain a single quote. Create it even when empty:
`sudo install -m 0600 /dev/null /etc/atelier/atelier.env`.

**The config check.** Run this after every change to atelier.yaml or atelier.env, and
before every restart. It reads the env file as the service does (an unset `${NAME}`
is an error) and starts nothing:

```sh
sudo sh -c 'set -a; . /etc/atelier/atelier.env; exec runuser -u atelier -- \
  /usr/local/bin/atelier -config-check -config /etc/atelier/atelier.yaml'
```

It prints `config ok`, or what is wrong and where. Unknown keys are errors. The
service runs the same check before it starts, but `systemctl restart` stops Atelier
first, so a config that fails leaves it down until fixed: check first.

## 7. Authentication

Turn on either method or both. Either way, the name someone signs in with is looked
up in the OS (`getpwnam`): their account ID, home folder and groups come from there,
never from what they typed or what a token claims. The name Atelier keeps is the one
the OS returns, so `alice`, `ALICE` and `alice@corp.example` are one person when SSSD
says so.

### 7a. Active Directory passwords, through SSSD

The host is already joined to AD (`realm join`, or your existing SSSD configuration);
check with `realm list`, `getent passwd alice` and `id alice`.

Atelier checks passwords through PAM, in its own process, as the `atelier` account.
That works because `pam_sss` hands the password to SSSD, which checks it against AD;
no root is needed (`pam_unix` and `/etc/shadow` would need it, so local, non-AD
accounts can't sign in this way). Create the PAM service `/etc/pam.d/atelier`:

```
auth     required pam_sss.so
account  required pam_sss.so
```

The `account` line is where AD's own rules apply: a disabled or locked account, or
SSSD's access control (`access_provider = ad` with `ad_access_filter`, or `simple`
with `simple_allow_groups`), refuses the sign-in. To let only some people in, restrict
there, as you would for SSH.

In atelier.yaml:

```yaml
auth:
  pam: {service: atelier}
```

**Password guessing:** Atelier allows 5 tries per user name and 30 per address in 15
minutes, then refuses more itself, so a script can't push someone into AD's lockout.
Keep AD's lockout threshold above 5.

*Checked:* `scripts/sssd-check.sh` sets up exactly this in a stand-in server: SSSD
2.9 with `pam_sss` and `nss_sss`, an OpenLDAP server standing in for AD
(`id_provider = ldap` with a read-only bind account, where AD uses `id_provider =
ad`), Atelier as its own account with no access to `/etc/shadow`. It signs in with a
password, refuses a wrong password and an unknown name, takes admin and profile rights
from the directory's groups, and starts a session that runs as the account ID SSSD
gives, with only that home folder mounted. **Not yet tried:** a real AD domain
(`id_provider = ad`, Kerberos), and that the new host maps IDs as the old one did.

### 7b. Single sign-on, through OpenID Connect

Atelier is a confidential client using the authorization code flow with PKCE. In your
identity provider, register a client with:

- **Redirect URI:** `https://<mainHost>/signin/oidc/callback`, exactly.
- **Flow:** authorization code (standard flow) only. Not implicit, not
  password/direct grants.
- **Client authentication:** a client secret.
- **Scopes:** `openid profile` (what Atelier asks for).
- **A claim that names the user's host account**, by default `preferred_username`.
  Its value must be a name `getent passwd` resolves on the host.

In atelier.yaml, with the secret in `/etc/atelier/atelier.env` as
`ATELIER_OIDC_CLIENT_SECRET='…'`:

```yaml
auth:
  pam: {service: atelier}       # keep for passwords too; remove for SSO only
  oidc:
    issuer: https://login.example.org/realms/main
    clientId: atelier
    clientSecret: ${ATELIER_OIDC_CLIENT_SECRET}
    usernameClaim: preferred_username
    displayName: Example ID     # the button says "Sign in with Example ID"
```

With `oidc` and no `pam` block, the sign-in page has only the SSO button. Either way,
`/etc/pam.d/atelier` (7a) must exist: after the provider vouches for someone, PAM's
`account` stage still decides whether that account may sign in, so a disabled AD
account can't come in through SSO. The provider being down doesn't stop Atelier
starting; password sign-in keeps working.

**Keycloak** (the worked example, checked): in a realm, create a client with *Client
authentication* on, only *Standard flow* checked, *Valid redirect URIs* set to the URI
above, and *PKCE method* S256 in its advanced settings; copy the secret from its
*Credentials* tab. The issuer is `https://<keycloak>/realms/<realm>`. With users
federated from AD (LDAP user federation), `preferred_username` is the AD user name
(`sAMAccountName`), which is what SSSD resolves.

*Checked:* `scripts/oidc-check.sh` registers the client this way in Keycloak 26.0,
behind https with a certificate from a private CA that Atelier trusts. A user signs in
through Keycloak and lands on their dashboard; a Keycloak user with no account on the
host is refused ("has no account on this server"); a wrong password stays at Keycloak;
password sign-in works beside it.

**Microsoft Entra ID** (*not yet tried*): register an app (*App registrations → New
registration*), platform *Web*, with the redirect URI above; create a client secret
under *Certificates & secrets*. The issuer is
`https://login.microsoftonline.com/<tenant ID>/v2.0`. Entra's `preferred_username` is
the user principal name (`alice@corp.example`), not the bare AD name. Before relying
on it, check `getent passwd alice@corp.example` on the host: SSSD resolves it when the
UPN suffix is the AD domain's name. If it doesn't, add the optional claim
`onpremisessamaccountname` (*Token configuration*, for users synced from AD) and set
`usernameClaim: onpremisessamaccountname`.

**Signing in a second time** on the same browser ends the first sign-in there. Signing
out of Atelier doesn't sign the person out of the provider.

## 8. Who gets what: groups

AD groups, as `id <name>` lists them, decide everything; there is no user list in
Atelier. Groups are looked up at every decision, so a change in AD applies within
SSSD's cache time, with no restart.

```yaml
admin:
  groups: [atelier-admins]          # may see every session, suspend or end one;
                                     # never open someone's session
limits:
  sessions: 3                        # running sessions per person
  groupSessions:
    - {group: atelier-power, sessions: 6}
  profiles:                          # sizes offered, smallest first
    - {name: small, title: Small, cpus: 2, memory: 8GiB, everyone: true}
    - {name: large, title: Large, cpus: 8, memory: 32GiB, groups: [atelier-power]}
```

Check what someone will get with `id alice`. *Checked:* the SSSD check above (admin
and Large from directory groups, and neither for someone outside them); deny cases in
`scripts/smoke.sh`.

## 9. The host firewall

The IDEs run with their own login off: Atelier's proxy is the only gate. The firewall
keeps every other path to a session closed (other accounts on the host, the LAN, one
session to another). Install it from [`deploy/firewall`](../deploy/firewall/README.md),
which explains each rule; in short, as root:

```sh
cd deploy/firewall
install -D -m 0644 atelier.nft /etc/atelier/atelier.nft
install -m 0755 atelier-firewall-load /usr/local/sbin/
install -m 0644 atelier-firewall.service atelier-firewall-check.service \
  atelier-firewall-check.timer /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now atelier-firewall atelier-firewall-check.timer
```

Once Atelier has started a session once (step 11), check every path:
`deploy/firewall/verify-host.sh rocker/rstudio:4.5`. Run it again after any change to
the host's firewall or Docker.

*Checked:* in a privileged container running systemd, its own Docker and nftables
(every path, and the table surviving nftables reloads and restarts); without root, in
`scripts/check.sh`. **Not yet tried:** on bare metal.

## 10. Session images

Users start sessions from the images listed under `images:` in atelier.yaml. Without
that section, Atelier offers the upstream RStudio, VS Code and JupyterLab images. For
your own (your internal CA trusted inside sessions, internal package mirrors, the time
zone, and the VS Code image with R, Python and Quarto set up the Positron way):

```sh
cp internal-root.crt images/ca/              # images/ca/README.md
CRAN_URL=https://cran.internal PIP_INDEX_URL=https://pypi.internal/simple TZ=Europe/Oslo \
  scripts/build-images.sh
```

Run it on the Atelier host (or push the results to your registry). It prints the
`images:` lines to paste into atelier.yaml. Atelier pulls listed images when it starts,
never when someone starts a session; **Administration → Images** shows each one's
state, with Retry pull. To add or retire an image: edit the list, run the config
check (section 6), restart.

## 11. Start it

```sh
sudo install -m 0644 deploy/systemd/atelier.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now atelier
journalctl -u atelier -f
```

The unit checks the config before starting, runs Atelier as `atelier` with the
`docker` group, and lets it bind port 443 without root. The log says "database ready",
then "sessions reconciled"; a line per image that no listed image provides is a
warning worth reading. Then:

1. Open `https://<mainHost>/` and sign in as a member of an admin group.
2. **Administration → Images**: every image *Ready* (the first pull can take minutes).
3. Start a session from **New session**, open it, and quit it.
4. Run `deploy/firewall/verify-host.sh` (step 9).

*Checked:* the unit passes `systemd-analyze verify`. **Not yet tried:** running it
under systemd on a real host.

## 12. Upgrades and backups

**Upgrading Atelier:** build the new binary, `install` it over the old one, `systemctl
restart atelier`. Sessions keep running through the restart: Atelier adopts them when
it starts. Database migrations run by themselves at startup and only go forward, so
back up the database first. Read the release's notes for atelier.yaml changes, and
run the config check (section 6) with the new binary before the restart.

**Upgrading an image:** build or list the new one, restart Atelier. Running and
suspended sessions keep the image they started with; new sessions get the new one.

**Back up:**

| What | How |
|---|---|
| Home folders | As you do now. Everything users make lives there. |
| The database | `pg_dump atelier` nightly. It holds sessions, sign-ins and the audit log, but no user files. Ended sessions and events older than `database.retentionDays` (default 400) are deleted. |
| `/etc/atelier` | atelier.yaml (also in git), the certificate, `atelier.env`. |

**Restoring** onto a new host: the same account IDs (section 1), restore the
database and `/etc/atelier`, install as above. Containers aren't backed up: a session
whose container is gone is shown as ended, and its files are in the home folder.

## What waits for a real server

- Sign-in against the real AD domain through SSSD (`id_provider = ad`), and the ID
  mapping matching the old server.
- OIDC against the organisation's provider (Entra ID or other).
- The firewall check on bare metal, and the service unit under systemd.
