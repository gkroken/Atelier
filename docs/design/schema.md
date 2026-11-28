# Database schema — proposal (spine #3)

**Status:** proposal, for the user's review. Nothing depends on it yet (WORKPLAN #3:
"schema reviewed before anything depends on it").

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

> **Decision for the user (Q1).** WORKPLAN #3 lists "profiles, grants" tables, and
> ADR-0018 says "objects the file declares are read-only in the admin UI", which could
> mean admins may also create some in the UI. I recommend **config only** for v1: one
> source of truth, every change reviewed in git, no merge rules between file and UI.
> The admin UI shows them read-only. If you want UI-created profiles, they get their
> own table later, additively.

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
  pgx's own pool; forge uses it. **New dependency: needs your OK (Q2).**
- PostgreSQL 14 or newer (Ubuntu 22.04's), tested against 16.

## Reconciling after a crash (the #3 done-criterion)

At startup, before serving: list containers labelled `atelier.session`; for each, the
session row decides: a live row → adopt (re-register its route); no row, or an ended
row → remove the container (`end_reason = 'orphan'` logged as an event). Rows in
`starting`/`stopping` with no container → `ended`, `failed`. A container is created
only after its row exists (`starting`), so a crash between the two leaves a row, never
an unknown container.

## Questions for the user

- **Q1** Profiles, grants, images: config only (recommended), or also UI-created?
- **Q2** pgx v5 (MIT) as the driver: OK?
- **Q3** Retention: keep ended sessions and events forever, or prune after N days
  (config `retention`)? Recommendation: keep 400 days by default, configurable.
- **Q4** Persisting logins (so a restart doesn't sign everyone out): recommended; the
  alternative keeps them in memory and makes HA harder later.
