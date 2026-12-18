-- Personal spaces are removed. Dependent rows are deleted explicitly because
-- SQLite migrations run with foreign key enforcement off, so ON DELETE actions
-- do not fire.

DELETE FROM schema_snapshot_objects WHERE snapshot_id IN (
    SELECT id FROM schema_snapshots WHERE connection_id IN (
        SELECT id FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space')));
DELETE FROM schema_snapshot_relationships WHERE snapshot_id IN (
    SELECT id FROM schema_snapshots WHERE connection_id IN (
        SELECT id FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space')));
DELETE FROM schema_snapshots WHERE connection_id IN (
    SELECT id FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'));
DELETE FROM schema_nodes WHERE connection_id IN (
    SELECT id FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'));
DELETE FROM schema_objects WHERE connection_id IN (
    SELECT id FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'));
DELETE FROM schema_relationships WHERE connection_id IN (
    SELECT id FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'));
DELETE FROM connection_secrets WHERE connection_id IN (
    SELECT id FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'));
DELETE FROM query_history WHERE connection_id IN (
    SELECT id FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'));
DELETE FROM query_favorites WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space');

DELETE FROM workspace_file_content_deletions WHERE content_id IN (
    SELECT c.id FROM workspace_file_contents c JOIN workspace_files f ON f.id = c.file_id
    WHERE f.workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'));
DELETE FROM workspace_file_contents WHERE file_id IN (
    SELECT id FROM workspace_files WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'));
DELETE FROM workspace_files WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space');

DELETE FROM job_events WHERE job_id IN (
    SELECT id FROM jobs WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'));
DELETE FROM jobs WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space');

DELETE FROM role_bindings
WHERE role_id IN (SELECT id FROM roles WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'))
   OR (resource_type = 'workspace' AND resource_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'))
   OR (resource_type = 'environment' AND resource_id IN (
        SELECT id FROM environments WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space')))
   OR (resource_type = 'connection' AND resource_id IN (
        SELECT id FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space')));
DELETE FROM role_permissions WHERE role_id IN (
    SELECT id FROM roles WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'));
DELETE FROM roles WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space');
DELETE FROM workspace_members WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space');
DELETE FROM workspace_teams WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space');

DELETE FROM resource_hierarchy
WHERE owner_type = 'space'
   OR (child_type = 'workspace' AND child_id IN (SELECT id FROM workspaces WHERE owner_type = 'space'))
   OR (child_type = 'environment' AND child_id IN (
        SELECT id FROM environments WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space')))
   OR (child_type = 'connection' AND child_id IN (
        SELECT id FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space')));

DELETE FROM connections WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space');
DELETE FROM environments WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_type = 'space');
DELETE FROM workspaces WHERE owner_type = 'space';

DROP INDEX IF EXISTS workspaces_space_name_unique;
