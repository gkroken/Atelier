-- Migration 0006 (approved by the user, 2026-11-29): an administrator who terminates a
-- session may leave its owner a message (ui-spec §6.2), shown on the owner's home page
-- for 24 hours until dismissed (§5.2). Atelier cleans the message (launcher.Terminate)
-- before it gets here; the checks only bound it.

ALTER TABLE sessions ADD COLUMN end_message text
    CHECK (end_message IS NULL OR char_length(end_message) BETWEEN 1 AND 500);
ALTER TABLE sessions ADD COLUMN notice_dismissed_at timestamptz;
ALTER TABLE sessions ADD CHECK (end_message IS NULL OR end_reason = 'admin');
-- The home page asks for one account's recent admin ends on every load.
CREATE INDEX sessions_admin_ended_by_account ON sessions (account, ended_at)
    WHERE end_reason = 'admin' AND notice_dismissed_at IS NULL;
