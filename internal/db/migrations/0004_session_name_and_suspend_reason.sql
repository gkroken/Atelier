-- Migration 0004: a session's name, which the user may give at start and change later
-- (ui-spec §5.3, §5.4), and why a suspended session was suspended, shown on its row
-- (§5.2: "by you", "idle", "by an administrator"). Both are optional: a session
-- without a name shows its IDE's title, and a session found stopped at startup was
-- suspended by nobody in particular.

ALTER TABLE sessions ADD COLUMN name text
    CHECK (name IS NULL OR char_length(name) BETWEEN 1 AND 80);
ALTER TABLE sessions ADD COLUMN suspended_by text
    CHECK (suspended_by IN ('user', 'idle', 'admin'));
