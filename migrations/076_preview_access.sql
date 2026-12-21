-- 076: demo environment access (issue #115,
-- docs/proposals/compose-preview-environments.md §11).
-- 1. project_credentials.visible_variables (JSON array of variable names) and
--    access_notes (TEXT): which values project members see on demo
--    environment cards, and the project's own access notes. Existing
--    credentials show nothing.
-- 2. preview_environments.admin_password is dropped: the platform no longer
--    generates or injects PREVIEW_ADMIN_PASSWORD. The stored passwords are
--    deleted with the column; back up the database first if you need them.
-- The repository default credential (previewCredentialId) lives in the
-- repositories payload and needs no DDL.
-- Optional: startup AutoMigrate adds the two columns, and the new code writes
-- rows without admin_password (its default is ''), so the drop is cleanup.
-- Safe to run more than once. PostgreSQL: migrations/postgres/076_preview_access.sql.
SET @visible_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='project_credentials') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='project_credentials' AND column_name='visible_variables') = 0,
 'ALTER TABLE project_credentials ADD COLUMN visible_variables JSON NULL',
 'SELECT 1');
PREPARE visible_stmt FROM @visible_ddl;
EXECUTE visible_stmt;
DEALLOCATE PREPARE visible_stmt;
SET @notes_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='project_credentials') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='project_credentials' AND column_name='access_notes') = 0,
 'ALTER TABLE project_credentials ADD COLUMN access_notes TEXT NULL',
 'SELECT 1');
PREPARE notes_stmt FROM @notes_ddl;
EXECUTE notes_stmt;
DEALLOCATE PREPARE notes_stmt;
SET @password_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='preview_environments' AND column_name='admin_password') > 0,
 'ALTER TABLE preview_environments DROP COLUMN admin_password',
 'SELECT 1');
PREPARE password_stmt FROM @password_ddl;
EXECUTE password_stmt;
DEALLOCATE PREPARE password_stmt;
