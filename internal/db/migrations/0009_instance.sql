-- Migration 0009 (approved by the user, 2026-12-06): this database's instance ID. Its
-- Atelier labels the session containers it starts with it, and at startup removes only
-- containers carrying it, so a second Atelier on the same Docker host (a dev copy
-- beside the installed one, a test run) no longer removes the first's sessions.
-- One row, made here, never changed.

CREATE TABLE instance (
    one boolean PRIMARY KEY DEFAULT true CHECK (one),
    id  text NOT NULL DEFAULT replace(gen_random_uuid()::text, '-', '')
);
INSERT INTO instance DEFAULT VALUES;
