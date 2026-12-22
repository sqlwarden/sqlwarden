UPDATE roles
SET description = 'Full organization owner access, including all organization, workspace, environment, connection, and policy permissions.'
WHERE is_builtin = TRUE
  AND name = 'Owner'
  AND description = 'Full organization owner access, including all organization, workspace, environment, connection, role, and role assignment permissions.';

UPDATE roles
SET description = 'Full workspace administration access, including shared files, workspace updates, environments, connections, queries, and workspace policies.'
WHERE is_builtin = TRUE
  AND name = 'Workspace Admin'
  AND description = 'Full workspace administration access, including shared files, workspace updates, environments, connections, queries, roles, and role assignments.';
