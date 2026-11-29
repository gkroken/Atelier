-- Migration 0007 (approved by the user, 2026-11-29): a session's Keep running option
-- (docs/design/idle.md): until this time the idle timer doesn't suspend it. NULL:
-- off. Atelier bounds it by limits.keepRunningMax when it is set; past times are
-- simply off.

ALTER TABLE sessions ADD COLUMN keep_running_until timestamptz;
