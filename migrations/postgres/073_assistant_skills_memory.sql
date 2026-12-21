-- Idempotent PostgreSQL counterpart of migrations/073_assistant_skills_memory.sql
-- (upstream 055): Main Bot's bound skills (skills_json, a JSON array of skill
-- IDs), whether memory joins every turn (memory_enabled) and what Main Bot
-- remembers for the user (memory).
--
-- Optional: startup AutoMigrate adds the same columns.
--   docker compose exec -T postgres psql -X -v ON_ERROR_STOP=1 -U loopforge -d loopforge < migrations/postgres/073_assistant_skills_memory.sql

ALTER TABLE IF EXISTS assistant_preferences ADD COLUMN IF NOT EXISTS skills_json TEXT;
ALTER TABLE IF EXISTS assistant_preferences ADD COLUMN IF NOT EXISTS memory_enabled BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE IF EXISTS assistant_preferences ADD COLUMN IF NOT EXISTS memory TEXT;
