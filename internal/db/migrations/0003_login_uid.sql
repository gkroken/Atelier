-- Migration 0003: a sign-in records the account ID it was made with, so a restart
-- can sign it out if the OS now gives that name another ID (an SSSD remap). The
-- accounts table follows the latest ID, so it can't tell. Nothing wrote logins before
-- this migration, so the table is empty and NOT NULL needs no default.

ALTER TABLE logins ADD COLUMN uid bigint NOT NULL
    CHECK (uid BETWEEN 1000 AND 4294967293 AND uid NOT IN (65534, 65535));
