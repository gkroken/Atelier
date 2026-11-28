-- Migration 0002: a session's row is written before its container exists (so a crash
-- between the two leaves a row, never an unknown container), and resource profiles
-- arrive with spine #6. So:
-- - image_digest is known only once the container is created: null until then, and
--   required from 'running' on.
-- - profile, cpus and memory_bytes are null for a session started without a profile
--   (all of them or none), rather than made-up limits that history would then show.

ALTER TABLE sessions ALTER COLUMN image_digest DROP NOT NULL;
ALTER TABLE sessions ALTER COLUMN profile DROP NOT NULL;
ALTER TABLE sessions ALTER COLUMN cpus DROP NOT NULL;
ALTER TABLE sessions ALTER COLUMN memory_bytes DROP NOT NULL;

ALTER TABLE sessions ADD CONSTRAINT sessions_profile_all_or_none
    CHECK ((profile IS NULL) = (cpus IS NULL) AND (profile IS NULL) = (memory_bytes IS NULL));
ALTER TABLE sessions ADD CONSTRAINT sessions_running_has_container
    CHECK (state NOT IN ('running', 'suspended') OR (container_id IS NOT NULL AND image_digest IS NOT NULL));
