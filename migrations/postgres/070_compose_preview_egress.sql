-- 070: PostgreSQL counterpart of migrations/070_compose_preview_egress.sql:
-- compose_preview_hosts.egress, the outbound network switch of the compose
-- preview host, off by default (existing rows too). Optional additive DDL:
-- startup AutoMigrate adds the column if it is missing.
ALTER TABLE IF EXISTS compose_preview_hosts ADD COLUMN IF NOT EXISTS egress BOOLEAN NOT NULL DEFAULT FALSE;
