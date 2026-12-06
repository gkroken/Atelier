# Database schema — proposal (spine #3)

**Status:** accepted 2026-11-28. The user answered Q1–Q4 (see "Decisions" at the end);
this is the plan migration 0001 implements.

## What the database holds, and what it doesn't

`atelier.yaml` is the source of truth for everything it declares (ADR-0018): images,
resource profiles, group grants, session caps, the idle timeout. The OS is the source
of truth for accounts, account IDs and groups (ADR-0005). So the database holds only
what neither can: **state that changes while Atelier runs** and **history**.

| Table | Holds | Why it must survive a restart |
|---|---|---|
| `accounts` | every account that has signed in: canonical name, account ID, first/last seen | admin list of users; detects an account ID that changed under a name (SSSD remap) |
| `sessions` | every session, live and ended: owner, IDE, image + digest, profile and the limits it got, container, state | reconcile containers after a crash (WORKPLAN #3); suspend/resume (ADR-0010); admin view; history |
| `image_pulls` | the result of pulling each configured image (digest, state, error) | pull on publish, never on click (ADR-0004): the New Session dialog offers only pulled images |
| `logins` | sign-ins: hashed tokens, account, method, times | a restart (or an upgrade) no longer signs everyone out; later, several Atelier processes |
| `events` | append-only audit log: sign-in, sign-in refused, session start/suspend/resume/quit, admin actions | "who opened what when" is the first question after an incident; Workbench has it |

**Not tables:** profiles, grants, images-as-catalogue, caps. They live in
`atelier.yaml`; a session row copies the profile *name and limits it was started with*,
so history stays true after the file changes.

> **Decided (Q1, 2026-11-28): config only for v1.** `atelier.yaml` owns images,
> profiles, grants and caps; the admin UI shows them read-only. One source of truth,
> every change reviewed in git, no merge rules between file and UI. UI-created profiles,
> if ever wanted, get their own table later, additively.

## Schema (migration 0001)

```sql
CREATE TABLE accounts (
    name       text PRIMARY KEY,               -- canonical OS name (pw_name), ADR-0005
    uid        bigint NOT NULL CHECK (uid BETWEEN 1000 AND 4294967293   -- account.MinUID; uid_t
                                   AND uid NOT IN (65534, 65535)),      -- is 32-bit unsigned
    first_seen timestamptz NOT NULL DEFAULT now(),
    last_seen  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
    id           text PRIMARY KEY CHECK (id ~ '^[a-z2-7]{26}$'),   -- session.NewID
    account      text NOT NULL REFERENCES accounts (name),
    uid          bigint NOT NULL CHECK (uid BETWEEN 1000 AND 4294967293
                                    AND uid NOT IN (65534, 65535)),  -- what it runs as, fixed at start
    ide          text NOT NULL,                -- IDE definition name (ADR-0008)
    image        text NOT NULL,                -- reference as configured
    image_digest text NOT NULL,                -- what actually ran
    profile      text NOT NULL,                -- profile name from atelier.yaml (ADR-0013)
    cpus         numeric(6,2) NOT NULL CHECK (cpus > 0),
    memory_bytes bigint NOT NULL CHECK (memory_bytes > 0),
    container_id text UNIQUE,                  -- null until created; kept when suspended
    state        text NOT NULL CHECK (state IN ('starting', 'running', 'suspended', 'stopping', 'ended')),
    state_since  timestamptz NOT NULL DEFAULT now(),
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_active  timestamptz,                  -- idle detection (#5)
    ended_at     timestamptz,
    end_reason   text CHECK (end_reason IN ('quit', 'idle', 'admin', 'failed', 'orphan', 'shutdown')),
    CHECK ((state = 'ended') = (ended_at IS NOT NULL)),
    CHECK ((state = 'ended') = (end_reason IS NOT NULL))
);
-- The session cap and the home page count live sessions per account.
CREATE INDEX sessions_live_by_account ON sessions (account) WHERE state <> 'ended';
-- The retention prune deletes ended sessions by age.
CREATE INDEX sessions_ended ON sessions (ended_at) WHERE state = 'ended';

CREATE TABLE image_pulls (
    image      text PRIMARY KEY,               -- reference as configured
    digest     text,                           -- set once pulled
    state      text NOT NULL CHECK (state IN ('pulling', 'ready', 'failed')),
    error      text,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE logins (
    main_hash   bytea PRIMARY KEY CHECK (length(main_hash) = 32),  -- sha256 of the main-host token
    account     text NOT NULL REFERENCES accounts (name),
    method      text NOT NULL CHECK (method IN ('password', 'oidc')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    last_seen   timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE login_cookies (
    hash       bytea PRIMARY KEY CHECK (length(hash) = 32),        -- sha256 of a sessions-host token
    login      bytea NOT NULL REFERENCES logins (main_hash) ON DELETE CASCADE
);

CREATE TABLE events (
    id      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at      timestamptz NOT NULL DEFAULT now(),
    kind    text NOT NULL,                     -- 'signin', 'signin_refused', 'session_start', ...
    account text,                              -- who it is about (no FK: refused sign-ins name unknown accounts)
    actor   text,                              -- who did it, when not the account (an admin)
    session text,                              -- no FK: history outlives rows
    addr    inet,
    detail  jsonb NOT NULL DEFAULT '{}'        -- never passwords, tokens or cookies
);
CREATE INDEX events_by_account ON events (account, at);
CREATE INDEX events_by_session ON events (session, at) WHERE session IS NOT NULL;
CREATE INDEX events_by_time ON events (at);                -- the retention prune
```

Account IDs are `bigint`: `uid_t` is an unsigned 32-bit number, and SSSD's ID mapping
hands out IDs above PostgreSQL's `integer` maximum (2 147 483 647), which
`account.Resolve` accepts (atelier-1739943-F1). The check mirrors `account.Resolve`'s
refusals: below `MinUID` (1000), nobody/nogroup (65534, 65535), and the overflow and
"-1" values (4294967294, 4294967295). The eventual store tests include an account ID
above 2³¹.

Tokens are stored only as SHA-256 hashes, as `login.Store` keeps them in memory today:
a database dump can't be replayed as sign-ins.

## Migrations

- SQL files embedded in the binary (`internal/db/migrations/0001_initial.sql`, ...), as
  in forge.
- **Forward only.** No down migrations: a down that drops a column loses data, and in
  practice nobody runs them on a live system; mistakes are fixed by a new migration, as
  commits are.
- Applied at startup, each **in its own transaction**, under
  `pg_advisory_xact_lock`, so two Atelier processes starting at once (later: HA) can't
  apply one twice. forge does neither; both are cheap.
- `schema_migrations(version, applied_at)`. A database newer than the binary (a version
  it doesn't know) refuses to start: never run old code on a newer schema.
- Driver: `github.com/jackc/pgx/v5` (MIT), through `database/sql`'s `pgx/stdlib` or
  pgx's own pool; forge uses it. Approved by the user (Q2, 2026-11-28).
- PostgreSQL 14 or newer (Ubuntu 22.04's), tested against 16.

Since 0001, each approved by the user before it was written:

| Migration | Adds | Approved |
|---|---|---|
| 0002, 0003 | rows before containers; the sign-in's account ID | with #3 |
| 0004 | `sessions.name`, `sessions.suspended_by` | 2026-11-28 |
| 0005 | `sessions.folder` | 2026-11-28 |
| 0006 | `sessions.end_message` (an admin's message on terminate, ≤ 500 characters, admin ends only) and `sessions.notice_dismissed_at` (the owner dismissed the 24 h notice) | 2026-11-29 |
| 0007 | `sessions.keep_running_until` (the owner's Keep running: the idle timer doesn't suspend it before then) | 2026-11-29 |
| 0008 | `'idle-program'` as a suspend reason (the idle timer's cap) | 2026-11-29 |
| 0009 | `instance(id)`: one row, this database's instance ID, which labels its session containers (`atelier.instance`) | 2026-12-06 |

## Reconciling after a crash (the #3 done-criterion)

Implemented in `launcher.Reconcile` (on the `launcher.Store` interface, which
`db.Sessions` implements). At startup, before serving, it lists containers labelled
`atelier.session` and the rows not yet ended. Only its own containers are settled:
those labelled `atelier.instance` with this database's instance ID (migration 0009),
and, started before that label existed, unlabelled ones whose session has a live row
here. Another Atelier's containers on the same Docker host are left alone.

| Found | Done | Row ends as |
|---|---|---|
| running container; row `running` naming that container ID and its owner label | adopted: listed and routed again | (stays `running`) |
| container; row `stopping` naming it | the quit is finished (definition's cleanup, then remove) | `quit` |
| container whose row is `running` but that isn't resumable (not running per Inspect, unknown IDE, forged owner label) | removed | `orphan` |
| container with no live row, a row naming another container, or a `starting` row | removed | `failed` for a `starting` row |
| live row with no container | — | `failed` (`quit` if it was `stopping`) |

If Docker can't say how a session's own container is (an error other than "no such
container", after a few retries), startup fails and leaves it and its row alone, to be
retried: not knowing never costs a user their session. Containers carry the IDE port
and prefix handling they were started with, so a changed definition doesn't misroute
a session adopted after an upgrade.

A row is written (`starting`) before its container is created, and ended only after
the container is gone, so every crash point leaves something this table settles. A
container that can't be removed is logged and its row left live; the next start
retries. Shutdown no longer quits sessions: they keep running through a restart or
upgrade and are adopted. It assumes one Atelier per database (a second on the same
database would remove the first's starting containers); HA is not v1. Several on one
Docker host, each with its own database, leave each other's sessions alone.

Migration 0002 makes `image_digest` null until the container exists (required from
`running` on) and `profile`, `cpus`, `memory_bytes` null, all or none, until spine #6
gives sessions profiles.

## Sign-ins across restarts (Q4)

`login.Store` stays the in-memory lookup; `db.Logins` persists it: a sign-in (main
token hash, account name and the account ID it was made with, migration 0003),
each sessions-host cookie hash, last use (written at most once a minute) and every
sign-out. Tickets (one minute) aren't stored. On startup each stored sign-in is
re-checked as a sign-in would be: expired ones are deleted; an account the OS no
longer has, refuses, or now gives another ID is signed out; one whose lookup fails
for now is left stored but not loaded (that person signs in again). Writes never
block a request: a failed save leaves the sign-in working until the next restart,
and a failed sign-out delete is ended in memory at once and retried at every later
write.

## Audit events

Recorded through `audit.Async` (a bounded queue, written in batches; recording never
blocks a request and drops with a warning when the database can't keep up):

| Kind | Account | Detail |
|---|---|---|
| `signin` | canonical name | `method` |
| `signin_refused` | as typed, or the account once known (empty when unknown, e.g. an OIDC callback without its flow) | `method`, `reason`: `no_account`, `wrong_password`, `account_not_allowed`, `account_mismatch`, `rate_limited_address`, `rate_limited_account`, `unavailable`, `no_flow`, `provider_refused`, `invalid_token` |
| `signout` | the account | `reason: replaced_by_new_sign_in` when a new sign-in on the browser ended it |
| `session_start` / `session_start_failed` | owner | `ide`, `image`, `image_id`, `container` / `error` |
| `session_quit` | owner | `finished_at_startup` when Reconcile finished it |
| `session_adopted`, `session_ended`, `container_removed` | owner | what Reconcile did; `reason` for ended |

Request events carry the client address. Never a password, token or cookie.

## Retention

Ended sessions (`state = 'ended'`, by `ended_at`) and events (by `at`) older than the
configured retention are deleted by a periodic prune; the default is 400 days, set in
`atelier.yaml`. Live and suspended sessions are never pruned, whatever their age, and
nothing in users' home folders is touched. Accounts, image pulls and logins have their
own lifetimes (logins expire as they do today) and aren't pruned by this setting.

## Decisions (the user, 2026-11-28)

- **Q1** Profiles, grants, images and caps: configuration only for v1; the UI displays
  them read-only.
- **Q2** pgx v5 as the PostgreSQL driver.
- **Q3** Ended-session history and audit events are kept 400 days by default,
  configurable. Active and suspended sessions and user files are unaffected.
- **Q4** Sign-ins persist across restarts as token hashes, keeping normal expiry and
  sign-out.
