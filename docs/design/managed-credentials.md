# Managed data credentials (design note, not approved)

**Status:** draft, 2026-12-08; revised 2026-12-11 after review (atelier-422f21f F1,
N1 to N3). Nothing here is built. Building any of it needs the user's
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

- The file goes where clients look, readable only by the user (mode 0600): a ccache for
  A, a token file per resource for B and C. The helpers read it.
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
3. It goes to a ccache under the home (mode 0600), and the session sets `KRB5CCNAME`.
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

## Order and decisions needed

0. **Delivery.** Push through an exec with stdin (a backend interface change), or the
   rejected endpoint with an ADR-0015 amendment.
1. **A, Kerberos.** The ticket under the home, and the reach trade-off above.
2. **C, session identity.** The issuer key, as a `${NAME}` placeholder (ADR-0018).
3. **B, Entra.** A schema change for encrypted refresh tokens: ask first.

Each is its own commit through review, with deny tests and a live check.

## Later

- **Kerberos for OIDC sign-ins:** AD constrained delegation (S4U2Self/S4U2Proxy) lets
  Atelier get a ticket for a user who signed in through Entra. It needs IT to configure
  delegation for Atelier's account. Worth it only if Entra becomes the main sign-in.
- An Atelier-managed per-user secret store, for passwords that must stay, as an
  improvement on plain files: encrypted at rest and injected as environment variables.
