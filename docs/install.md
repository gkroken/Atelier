# Installing Atelier

For a site administrator putting Atelier on their own server: one Linux host, its
users signing in with their Active Directory accounts (through SSSD) or through the
organisation's single sign-on (OpenID Connect), or both. Each step says how it has
been checked; **"Not yet tried"** marks what waits for a real server.

How it works inside: [`implementation.md`](implementation.md).

## 1. What you need

| | |
|---|---|
| **Host** | One x86-64 server running Ubuntu. Sized for your users: the example config is shaped for about 64 CPUs and 256 GB of memory for 20 to 60 users. Ubuntu 24.04 is what the checks use. |
| **Docker Engine** | Ubuntu's `docker.io` or Docker CE (`docker-ce`). Atelier talks to its socket. |
| **PostgreSQL** | 14 or newer, on the host or elsewhere. |
| **Accounts** | The host is joined to AD through SSSD, so `getent passwd <name>` and `id <name>` answer for your users, and their home folders exist on the host (local disk or NFS). Atelier has no LDAP settings of its own: it takes account IDs and groups from the OS. |
| **DNS** | Two names for the host, for example `atelier.example.org` (sign-in, home page, admin) and `sessions.atelier.example.org` (the IDEs). Two names keep the IDEs away from Atelier's own cookies (ADR-0016). |
| **TLS** | One certificate naming both hosts (two subjectAltNames), from your internal CA. Atelier serves https itself; no reverse proxy goes in front. |
| **Ubuntu** | 22.04 or 24.04: Atelier comes as a `.deb` package. The checks use 24.04. |

**Moving from another server (Posit Workbench):** the new host must map AD users to
the **same account IDs** as the old one, or existing home folders will look like
someone else's. Copy the old host's SSSD ID-mapping settings (`ldap_id_mapping`,
`ldap_idmap_range_*`, or the POSIX attributes it uses), then compare `id alice` on both.

**Home folder permissions:** make users' homes 0700 (or 0750), not 0755. Atelier
sessions never see another user's home, but other accounts that log in to the host
itself (SSH) can read a 0755 home. That includes R's keyring files
(`~/.config/r-keyring/`), which are encrypted only with the keyring's password: with
a weak or empty one, a readable file gives the secrets away. `pam_mkhomedir` creates
homes 0755 by default: set `umask=0077` on its line in `/etc/pam.d/common-session`
(`HOME_MODE 0700` in `/etc/login.defs` does the same for local accounts that
`useradd` makes), and `chmod 0700` the homes that already exist.

## 2. Install the package

Build the package once, on any Ubuntu 22.04 or newer machine with Go 1.27, a C
compiler and the PAM headers (`apt install golang gcc libpam0g-dev`, or Go from
go.dev):

```sh
git clone <atelier repository> && cd Atelier
scripts/build-deb.sh            # prints dist/atelier_<version>_amd64.deb
```

Copy it to the server and install it there:

```sh
sudo apt install ./atelier_<version>_amd64.deb
```

apt brings in Docker and nftables if they aren't there, and by default PostgreSQL and
SSSD too (recommended; add `--no-install-recommends` when the database is on another
server and SSSD is already set up). Atelier doesn't start yet: it waits for its
config (section 6).

## 3. What the package changes on your server

So whoever installs it can tell IT exactly what it does:

| | |
|---|---|
| **Files** | `/usr/bin/atelier`; the services `atelier`, `atelier-firewall` and `atelier-firewall-check.timer` in `/usr/lib/systemd/system/`; `/usr/sbin/atelier-firewall-load`; `/etc/pam.d/atelier` and `/etc/atelier/atelier.nft` (yours to edit; upgrades keep your edits); this guide, the example config and `verify-host.sh` in `/usr/share/atelier/`. |
| **An account, `atelier`** | A system account with no password, no shell and no home. Only the Atelier service runs as it, never as root (ADR-0017). |
| **`atelier` joins the `docker` group** | Atelier starts each session as a Docker container, so it must be allowed to use Docker; without that it can't start any session. **Anything in the `docker` group can take root on the server**, so this means trusting the Atelier program with the server. No person logs in as `atelier`. Keep everyone else out of `docker`. The install prints a line saying it did this. |
| **`/etc/atelier`** | Owned by root, readable by the `atelier` group (0750), with `tls/` for the certificate and an empty `atelier.env` for secrets (root only, 0600). |
| **The host firewall, on at once** | It touches only Atelier's own session network (section 9). |
| **Services** | `atelier` is enabled and starts at boot once `/etc/atelier/atelier.yaml` exists. |

**Upgrading** is `sudo apt install ./atelier_<newer>_amd64.deb`: Atelier restarts,
sessions keep running, and your config and secrets are kept. **Removing**
(`apt remove atelier`) stops Atelier and keeps the config; the firewall stays loaded
until reboot, and the install says how many session containers are still running.
**Purging** (`apt purge atelier`) also deletes `/etc/atelier` (config, secrets,
certificate) and the firewall. Neither touches home folders or the database; the
`atelier` account stays, as Debian packages leave their accounts.

*Checked:* `scripts/deb-check.sh` does all of this on an Ubuntu 24.04 stand-in booting
systemd, with its own Docker, nftables and PostgreSQL: install with no network, what
the table above says, the config check and start below, the sign-in page served by
the `atelier` account, an upgrade, remove, install again on the kept config, and purge.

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
Users who open the server by another name (its IP address, a short host name) are
redirected to `mainHost`; nothing is served under any other name.
Keep the file in git: it is the installation's source of truth (ADR-0018).

Secrets never go in the file: write `${NAME}`, and set `NAME='value'` in
`/etc/atelier/atelier.env` (mode 0600, owned by root; the package creates it empty;
systemd reads it before starting Atelier as its own account). Put each value in single
quotes: systemd and the config check below then both read it as it is, spaces, `$` and
`;` included. A value can't itself contain a single quote.

**The config check.** Run this after every change to atelier.yaml or atelier.env, and
before every restart. It reads the env file as the service does (an unset `${NAME}`
is an error) and starts nothing:

```sh
sudo sh -c 'set -a; . /etc/atelier/atelier.env; exec runuser -u atelier -- \
  /usr/bin/atelier -config-check -config /etc/atelier/atelier.yaml'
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

A profile's memory covers everything in the session. In VS Code that includes, after a
browser reload, the previous window's extension host (about 150 MB), which code-server
keeps for 3 hours in case that window reconnects (its `--reconnection-grace-time`, left
at the default: a user back from a long laptop sleep reconnects without reloading).
*Checked:* four reloads, four extra extension hosts; with a 60 s grace they were gone a
minute later, and a terminal job kept running either way.

Check what someone will get with `id alice`. *Checked:* the SSSD check above (admin
and Large from directory groups, and neither for someone outside them); deny cases in
`scripts/smoke.sh`.

## 9. The host firewall

The IDEs run with their own login off: Atelier's proxy is the only gate. The firewall
keeps every other path to a session closed (other accounts on the host, the LAN, one
session to another). The package installs it and turns it on; what each rule does is
in [`deploy/firewall/README.md`](../deploy/firewall/README.md)
(`/usr/share/atelier/firewall.md` on the server). If Atelier runs under another
account name, or `docker.bridge` isn't `atelier0`, say so in `/etc/atelier/firewall.env`
and `systemctl reload atelier-firewall`.

Once Atelier has started a session once (step 11), check every path, as root:
`/usr/share/atelier/verify-host.sh rocker/rstudio:4.5`. Run it again after any change to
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

**Databases: Oracle and ODBC.** The R images connect to PostgreSQL (RPostgres) as they
are. Oracle and ODBC data source names need a layer of your own on top, because the
drivers, DSNs and TNS aliases are your site's. `images/examples/oracle-odbc/` is a
tested example: put your DSNs in its `odbc.ini` and aliases in `tnsnames.ora`, then

```sh
docker build --build-arg BASE=atelier/rstudio:2026.12.01 \
  -t atelier/rstudio-db:2026.12.01 images/examples/oracle-odbc
```

and the same with `BASE=atelier/code-server:…`; list those images instead. Without it,
three things go wrong that are hard to trace: ROracle installs and loads, but
connecting fails because Oracle Instant Client is missing, often by **killing R**
(RStudio: "R session aborted") rather than with an error; without `NLS_LANG=….AL32UTF8`, letters outside ASCII come back from Oracle
as `???`; and `dbConnect(odbc::odbc(), dsn = …)` finds no driver or DSN. The build
downloads Instant Client from Oracle, under Oracle's terms. Passwords never go in the
image: users keep them with the `keyring` package, which the images store in an
encrypted file in each user's home.

## 11. Start it

```sh
sudo systemctl start atelier
journalctl -u atelier -f
```

The service checks the config before starting, runs Atelier as `atelier` with the
`docker` group, and lets it bind port 443 without root. The log says "database ready",
then "sessions reconciled"; a line per IDE that no listed image provides is a warning
worth reading. Then:

1. Open `https://<mainHost>/` and sign in as a member of an admin group.
2. **Administration → Images**: every image *Ready* (the first pull can take minutes).
3. Start a session from **New session**, open it, and quit it.
4. Run `verify-host.sh` (section 9).

*Checked:* by `scripts/deb-check.sh` (section 3), up to the sign-in page. **Not yet
tried:** on a real host, with TLS on port 443.

## 12. Upgrades and backups

**Upgrading Atelier:** build the new package and `sudo apt install` it (section 3); it
restarts Atelier. Sessions keep running through the restart: Atelier adopts them when
it starts. Database migrations run by themselves at startup and only go forward, so
back up the database first. Read the release's notes for atelier.yaml changes, and
run the config check (section 6) before upgrading.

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
- The firewall check on bare metal, and the package on a real Ubuntu server.
