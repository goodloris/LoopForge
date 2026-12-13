-- 069: PostgreSQL counterpart of migrations/069_compose_preview_public_access.sql:
-- compose_preview_hosts.public_access, the public access switch of the
-- compose preview host, on by default (existing rows too). Optional additive
-- DDL: startup AutoMigrate adds the column if it is missing.
ALTER TABLE IF EXISTS compose_preview_hosts ADD COLUMN IF NOT EXISTS public_access BOOLEAN NOT NULL DEFAULT TRUE;
