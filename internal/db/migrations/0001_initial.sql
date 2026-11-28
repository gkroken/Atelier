-- Migration 0001: the schema in docs/design/schema.md (accepted 2026-11-28).
-- Forward only: never edit a migration once committed; fix with a new one.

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
