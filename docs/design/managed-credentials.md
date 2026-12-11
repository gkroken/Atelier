# Managed data credentials (design note, not approved)

**Status:** parked by the user on 2026-12-11 ("not a proven need yet"). Draft,
2026-12-08; revised 2026-12-11 after review (atelier-422f21f F1, N1 to N3;
atelier-ac35af5-N1). Nothing here is built. The decisions it needs, with alternatives,
are at the end. Building any of it needs the user's
OK, because it changes authentication and how secrets reach sessions (CLAUDE.md).

## Goal

People in a session reach databases (PostgreSQL, Oracle, and others) without keeping
passwords in files. The credential a session holds is short-lived, belongs to the person
signed in, and is renewed while the session runs. It ends when the session ends.

**Non-goal:** replacing the old way. `~/.Renviron`, `~/.pgpass`, `tnsnames.ora` with a
wallet, `keyring`, and other config files keep working unchanged. Every new way is off
until an admin turns it on in the config file (ADR-0018).

## Three ways, each optional

| | A. Kerberos | B. Entra tokens | C. Session identity |
|---|---|---|---|
| **Source** | AD, at password sign-in (PAM) | Entra, at OIDC sign-in | Atelier signs it |
| **What the session gets** | A Kerberos ticket (`KRB5CCNAME`) | An access token for a named resource | A short-lived JWT: "user X, session Y" |
| **Reaches** | PostgreSQL (GSSAPI), Oracle (Kerberos5 adapter), SQL Server, and anything that takes AD logins | Azure-hosted Postgres and SQL, Databricks, Fabric, storage | Anything that trusts Atelier as an issuer, mainly Vault (temporary database users for Postgres, Oracle and dozens more) and cloud workload identity |
| **Not for** | OIDC sign-ins (no password, so no ticket; see Later) | On-prem Postgres and Oracle | Nothing by itself: it needs Vault or a cloud to trust it |

## Constraints this must keep

- **Atelier is not root (ADR-0017)**, so it can't write files owned by the user. Anything
  written into a session must be written by the session itself, as the user.
- **A session mounts only its owner's home (ADR-0006).** A secret must not need another
  user's data. Credentials go in the owner's home (mode 0600), so nothing more is
  mounted, and the launcher pushes only into the session's own container.
- **Never log passwords, tokens or tickets.**
- **The proxy strips identity headers**, and every authorization goes through one place,
  with deny tests (user A can never get user B's credential).
- **Suspend and resume (ADR-0010):** a resumed session needs fresh credentials. Where a
  fresh one can't be made without the password (A), the session says so plainly.

## Delivery: Atelier pushes credentials into the session

**Push, not fetch.** ADR-0015 forbids a session reaching Atelier's own ports, and only
Atelier -> session is an allowed path. So Atelier hands credentials in that direction:
the launcher writes each one into the running container through the backend (ADR-0003),
as the user's account, the way the before-suspend hook already runs inside it.

- The files go in one fixed folder, `~/.local/state/atelier/credentials/` (mode 0700,
  each file 0600), never loose in the home or a project, so they stay out of git
  repositories, project zips and Skald publishes. Home backups will hold them. A ccache
  for A, a token file per resource for B and C; the helpers read them.
- One user's sessions share one home (ADR-0007), so several sessions push to the same
  files. Each file is named per credential, not per session, and written to a temporary
  file then renamed into place, so a client never reads half a credential.
- The launcher refreshes it on a timer while the session runs, and again on resume.
- The secret goes in on the exec's stdin, never as an argument: arguments show in
  process lists and Docker's events. Today's `Backend.Exec` takes no input, so the build
  adds an exec with stdin to the backend interface.
- There is no per-session secret for a session to present, so nothing in the session's
  environment can be pasted or published to fetch someone's tokens (N1), and no new
  route needs deny tests beyond the existing session-ownership ones.
- Atelier never logs the credential, the exec's input, or the file's contents.

**Rejected: a `/credentials` endpoint that sessions call** (the instance-metadata
pattern). It needs a new session -> Atelier route, which ADR-0015 forbids unless amended
with a new row and its tests (a session reaches only that route; one session can't use
another's secret). It also needs a bearer secret in the session, which leaks through
`Sys.getenv()` and `os.environ` output. Only worth it if push can't work; then bind the
secret to the calling container's address on the session bridge, and keep it in a 0600
file, not the environment.

**A, Kerberos.**
1. At PAM sign-in Atelier already holds the password for a moment. With it, Atelier gets
   a *renewable* TGT for the user (AD's defaults are usually about 10 hours, renewable
   for 7 days).
2. The launcher pushes the ticket into the session once it has started. If the session
   doesn't start within a minute, Atelier discards the ticket (N3).
3. It goes to a ccache in that folder, and the session sets `KRB5CCNAME`.
   Under the home rather than a tmpfs: a suspend stops the container (ADR-0010) and a
   tmpfs ticket would be lost, so every resume after an idle suspend would need a new
   sign-in (N2). With homes on NFS, the NFS server's root can read it, as it can read
   the rest of the home.
4. A small loop in the session renews it (`kinit -R`) until its renewable lifetime ends,
   and restarts after a resume. Then the session shows "Sign in again to renew your
   database ticket."

Atelier keeps no password and no ticket after the handover.

**Reach, a trade-off to accept or not (N2).** A TGT isn't only for databases: with it,
any code in the session, including any installed R or Python package, can get tickets
for every service the user can reach (file shares, mail, intranet sites), for up to the
renewable lifetime (often 7 days). Posit Workbench's Kerberos support works the same way.
Shortening the renewable lifetime for Atelier's tickets limits it.
- **To verify:** whether pam_sss can produce the ticket itself (SSSD's krb5 ccache) so
  Atelier never calls Kerberos with the password, against Atelier doing it with a Go
  Kerberos client. Prefer the first if SSSD's ccache can be reached without root.

**B, Entra tokens.**
1. OIDC sign-in also asks for `offline_access`, which gives a refresh token.
2. Atelier keeps the refresh token encrypted at rest, in the database (a schema change),
   with the key from a `${NAME}` placeholder in the config (ADR-0018).
3. Atelier mints access tokens per resource. The admin lists the resources, for example
   Azure Postgres's.
4. The helper puts them where clients look: as a libpq password through a small
   wrapper, or as environment variables for SDKs.

The refresh token is the most sensitive thing stored. It is per user, deleted at sign-out
and when it expires, and never returned to a session. It can mint tokens for any resource
the app registration is consented for, so the registration grants only the listed
resources' permissions, and a stolen refresh token reaches no more than those (N3).

**C, session identity.**
1. Atelier is an issuer: an ES256 key from a `${NAME}` placeholder in the config, its public half at
   `/.well-known/jwks.json`.
2. A session gets a JWT with `sub`=user, `sid`=session, `aud`=what the admin configured,
   and 15-minute expiry, pushed in and refreshed by the launcher.
   Each key has a `kid`; on rotation the old key stays published until its last token
   expires (N3).
3. Vault's JWT auth method trusts the issuer and maps `sub` to a policy. Vault's database
   engine then hands out a temporary Postgres or Oracle user.

**Helpers in R and Python, shipped in the images:**
- `atelier::db_token("name")` and `atelier.db_token("name")`;
- connection snippets for Postgres (`RPostgres`, `psycopg`) and Oracle (`ROracle`,
  `oracledb`) for each way.

## Testing on the dev host (no real server)

- **A:** a Samba AD or MIT KDC container, Postgres with GSSAPI, and SSSD joined to it.
  This extends the existing SSSD stand-in.
- **B:** Keycloak as a stand-in for Entra, with offline_access and a token for a
  Postgres-like audience. Real Entra is untested until the work server.
- **C:** a Vault dev server with JWT auth and the database engine on Postgres.
- **Oracle:** the Oracle Free image with Vault's Oracle plugin (C) is practical.
  Oracle with Kerberos (A) is heavy to stand up, so it may stay untested, and the
  commit will say so.

## Build order, if approved

0. **Delivery:** an exec with stdin in the backend interface (decision 1).
1. **A, Kerberos** (decisions 2 and 3).
2. **C, session identity:** the issuer key, as a `${NAME}` placeholder (ADR-0018).
3. **B, Entra:** a schema change for encrypted refresh tokens (decision 5), asked first.

Each is its own commit through review, with deny tests and a live check.

## Later

- **Kerberos for OIDC sign-ins:** AD constrained delegation (S4U2Self/S4U2Proxy) lets
  Atelier get a ticket for a user who signed in through Entra. It needs IT to configure
  delegation for Atelier's account. Worth it only if Entra becomes the main sign-in.
- An Atelier-managed per-user secret store, for passwords that must stay, as an
  improvement on plain files: encrypted at rest and injected as environment variables.

## Decisions for later, with alternatives

Parked by the user on 2026-12-11: "not a proven need yet". Each decision below lists the
recommendation first, then the alternatives, so it can be taken when the need is proven.
A sign the need is real: several teams asking for it, a password leak, or IT requiring
that database passwords leave home folders.

### 1. How a credential reaches the session

| Option | Pros | Cons |
|---|---|---|
| **Atelier pushes it in** (recommended): the launcher writes it into the running container as the user, on the exec's stdin, renewed on a timer and on resume | Uses the Atelier -> session direction ADR-0015 already allows; no secret in the session that could fetch more; no new route to protect | Needs an exec with stdin in the backend interface; renewal depends on Atelier running; a session sees a new token only when the launcher writes it |
| A `/credentials` endpoint the session calls (the cloud instance-metadata pattern) | Familiar; the session asks when it needs a token, so nothing is refreshed in vain | Needs an ADR-0015 amendment and a new route with deny tests; a per-session bearer secret that leaks through printed environments; every session can reach an Atelier port |
| No delivery: users run `kinit` or `az login` in the session themselves | Nothing to build or secure in Atelier; works today | Users type passwords or device codes in every session; tickets lost on suspend; exactly the error-prone setup the request wanted gone |

### 2. Kerberos (way A): build it, and the ticket's lifetime

| Option | Pros | Cons |
|---|---|---|
| **Build it, with a shorter renewable lifetime** (recommended, e.g. 1 day) | On-prem Postgres, Oracle and SQL Server with AD logins, no passwords anywhere; a leaked ticket reaches less, for less time | Users sign in again daily for database access; IT sets the lifetime policy |
| Build it with AD's usual lifetime (about 10 h, renewable 7 days) | Fewest sign-ins; matches Posit Workbench | A ticket reaches every service the user can (shares, mail, intranet), from any package in the session, for up to 7 days |
| Don't build it | No tickets in sessions at all | On-prem databases with AD logins keep needing passwords, which is most of what the request was about |

### 3. Where the Kerberos ticket is kept

| Option | Pros | Cons |
|---|---|---|
| **Under the home, in `~/.local/state/atelier/credentials/`** (recommended) | Survives a suspend (ADR-0010), so a resume needs no new sign-in; no extra mount (ADR-0006) | On NFS homes, the NFS server's root can read it; it outlives the session on disk until it expires |
| A per-session tmpfs | Never on disk; gone when the container stops | Lost at every suspend, so each resume after idle needs a new sign-in; an extra mount to reason about under ADR-0006 |

### 4. Which ways to build, and in what order

| Option | Pros | Cons |
|---|---|---|
| **Kerberos, then Vault identity, then Entra** (recommended) | Kerberos covers most on-prem databases; Vault then covers "anything" through temporary DB users; Entra last, for Azure data | Vault is only useful if the organisation runs Vault |
| Kerberos only | Smallest; covers the known databases | Nothing for Azure-hosted data or databases without AD logins |
| Entra first | Right if most data is in Azure | Doesn't help on-prem Postgres or Oracle |
| Vault identity first | One generic route to many databases | Needs a Vault the organisation may not have; IT must set it up |

### 5. Entra tokens (way B): storing refresh tokens

| Option | Pros | Cons |
|---|---|---|
| **Store each user's refresh token, encrypted** (recommended), key from a `${NAME}` placeholder, deleted at sign-out and expiry | Sessions keep access while the user is away, through suspends | A schema change; the database then holds the most sensitive thing in Atelier; key handling and rotation |
| Only tokens minted while the user's web sign-in is live | No stored tokens, no schema change | Long jobs and suspended sessions lose access when that sign-in expires |
| Leave Entra to the user (`az login` in the session) | Nothing to build | Device-code sign-ins per session; tokens lost on suspend |

### 6. Instead of all of this: a managed per-user secret store

| Option | Pros | Cons |
|---|---|---|
| Atelier keeps each user's passwords encrypted and injects them as environment variables | Small to build; works for any data source today; no AD or Entra setup | Still long-lived passwords, just better stored; rotation stays manual; a printed environment leaks them |

Recommendation: the managed ways above if the need is proven; the secret store only as a
stop-gap if the need is urgent and IT can't support Kerberos or Vault.
