-- 070: compose_preview_hosts.egress, the outbound network switch of the
-- compose preview host (docs/proposals/compose-preview-environments.md §4).
-- Off (the default): the preview host keeps the default and repository
-- networks internal, so a preview has no route out. On: environments
-- deployed afterwards get non-internal networks and can reach the internet.
-- The switch is stamped on each deploy spec, so changing it takes effect on
-- the next deploy, not on already-running environments. Existing rows get
-- the default, off.
-- Optional additive DDL: startup AutoMigrate adds the column if it is missing.
-- PostgreSQL: migrations/postgres/070_compose_preview_egress.sql.
SET @preview_egress_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='compose_preview_hosts') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='compose_preview_hosts' AND column_name='egress') = 0,
 'ALTER TABLE compose_preview_hosts ADD COLUMN egress TINYINT(1) NOT NULL DEFAULT 0',
 'SELECT 1');
PREPARE preview_egress_stmt FROM @preview_egress_ddl;
EXECUTE preview_egress_stmt;
DEALLOCATE PREPARE preview_egress_stmt;
