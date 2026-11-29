-- Migration 0008 (approved by the user, 2026-11-29): a suspend reason for the idle
-- timer's cap (docs/design/idle.md). A session whose BusyCheck keeps saying "still
-- working" (a program left open in a terminal) but that nobody has used for three
-- idle timeouts is suspended anyway, and its row says so: 'idle-program'.

ALTER TABLE sessions DROP CONSTRAINT sessions_suspended_by_check;
ALTER TABLE sessions ADD CONSTRAINT sessions_suspended_by_check
    CHECK (suspended_by IN ('user', 'idle', 'idle-program', 'admin'));
