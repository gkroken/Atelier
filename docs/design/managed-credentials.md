# Managed data credentials (design note, not approved)

**Status:** draft, 2026-12-08. Nothing here is built. Building any of it needs the user's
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
  user's data. Whether a per-session tmpfs counts as "something else mounted" is an
  open question; ADR-0006 is about other users' data, so it probably doesn't.
- **Never log passwords, tokens or tickets.**
- **The proxy strips identity headers**, and every authorization goes through one place,
  with deny tests (user A can never get user B's credential).
- **Suspend and resume (ADR-0010):** a resumed session needs fresh credentials. Where a
  fresh one can't be made without the password (A), the session says so plainly.

## Delivery: one mechanism for B and C, renewal in the session for A

**Credential endpoint.** Atelier serves `/credentials` to sessions only. When a session
starts, its entry script gets a random per-session secret, through the environment rather
than a file in the home. The session's helper presents that secret to fetch a fresh token
for its owner. Atelier checks that the secret maps to a live session and that the
session's owner is the token's subject, in the one authorization place, with deny tests.
The helper writes the token where client libraries look for it, inside the session as
the user. Tokens are refreshed before they expire.

This is the pattern clouds use for instance metadata. It keeps Atelier from writing into
homes, and keeps the token out of the image and the config.

**A, Kerberos.**
1. At PAM sign-in Atelier already holds the password for a moment. With it, Atelier gets
   a *renewable* TGT for the user (AD's defaults are usually about 10 hours, renewable
   for 7 days).
2. The ticket is handed to the starting session over the same endpoint.
3. The session writes it to a ccache only the user can read, on a per-session tmpfs, or
   under the home if tmpfs is rejected. The session sets `KRB5CCNAME`.
4. A small loop in the session renews it (`kinit -R`) until its renewable lifetime ends.
   Then the session shows "Sign in again to renew your database ticket."

Atelier keeps no password and no ticket after the handover.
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
and when it expires, and never returned to a session.

**C, session identity.**
1. Atelier is an issuer: an ES256 key from a `${NAME}` placeholder in the config, its public half at
   `/.well-known/jwks.json`.
2. A session gets a JWT with `sub`=user, `sid`=session, `aud`=what the admin configured,
   and 15-minute expiry, refreshed over the endpoint.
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

1. **A, Kerberos.** The ticket's path, and tmpfs against home (an ADR-0006 note).
2. **C, session identity.** The issuer key, as a `${NAME}` placeholder (ADR-0018).
3. **B, Entra.** A schema change for encrypted refresh tokens: ask first.

Each is its own commit through review, with deny tests and a live check.

## Later

- **Kerberos for OIDC sign-ins:** AD constrained delegation (S4U2Self/S4U2Proxy) lets
  Atelier get a ticket for a user who signed in through Entra. It needs IT to configure
  delegation for Atelier's account. Worth it only if Entra becomes the main sign-in.
- An Atelier-managed per-user secret store, for passwords that must stay, as an
  improvement on plain files: encrypted at rest and injected as environment variables.
