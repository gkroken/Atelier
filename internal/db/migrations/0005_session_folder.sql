-- Migration 0005: the folder in the user's home a session opens in, relative to the
-- home (ui-spec §5.3). NULL: the home itself. Atelier cleans it (ide.CleanFolder)
-- before it gets here; the check only bounds it.

ALTER TABLE sessions ADD COLUMN folder text
    CHECK (folder IS NULL OR char_length(folder) BETWEEN 1 AND 1024);
