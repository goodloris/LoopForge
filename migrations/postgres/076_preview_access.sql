-- 076: PostgreSQL counterpart of migrations/076_preview_access.sql (issue #115):
-- project_credentials.visible_variables and access_notes, which values
-- project members see on demo environment cards and the project's access
-- notes; preview_environments.admin_password is dropped, with the stored
-- passwords (the platform no longer injects PREVIEW_ADMIN_PASSWORD).
-- Optional: startup AutoMigrate adds the columns and the new code does not
-- write admin_password. Safe to run more than once.
--   docker compose exec -T postgres psql -X -v ON_ERROR_STOP=1 -U loopforge -d loopforge < migrations/postgres/076_preview_access.sql

ALTER TABLE IF EXISTS project_credentials ADD COLUMN IF NOT EXISTS visible_variables JSON;
ALTER TABLE IF EXISTS project_credentials ADD COLUMN IF NOT EXISTS access_notes TEXT;
ALTER TABLE IF EXISTS preview_environments DROP COLUMN IF EXISTS admin_password;
