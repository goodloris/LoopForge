-- 071: PostgreSQL counterpart of migrations/071_preview_credentials.sql:
-- preview_environments.credential_id and deployed_by, the project credential
-- a compose preview deploy injected and who started it. Optional additive
-- DDL: startup AutoMigrate adds the columns if they are missing.
ALTER TABLE IF EXISTS preview_environments ADD COLUMN IF NOT EXISTS credential_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE IF EXISTS preview_environments ADD COLUMN IF NOT EXISTS deployed_by BIGINT NOT NULL DEFAULT 0;
