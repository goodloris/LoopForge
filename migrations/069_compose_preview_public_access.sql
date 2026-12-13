-- 069: compose_preview_hosts.public_access, the public access switch of the
-- compose preview host (docs/proposals/compose-preview-environments.md §5).
-- On (the default): the preview host lets every request through, so preview
-- URLs open directly without the platform's one-time ticket. Off: the ticket
-- and cookie gateway as before. Existing rows get the default, on.
-- Optional additive DDL: startup AutoMigrate adds the column if it is missing.
-- PostgreSQL: migrations/postgres/069_compose_preview_public_access.sql.
SET @preview_public_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='compose_preview_hosts') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='compose_preview_hosts' AND column_name='public_access') = 0,
 'ALTER TABLE compose_preview_hosts ADD COLUMN public_access TINYINT(1) NOT NULL DEFAULT 1',
 'SELECT 1');
PREPARE preview_public_stmt FROM @preview_public_ddl;
EXECUTE preview_public_stmt;
DEALLOCATE PREPARE preview_public_stmt;
