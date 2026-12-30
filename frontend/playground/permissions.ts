export type Permission = {
  key: string
  label: string
  help: string
  group: string
  /** Not useful without this one. */
  requires?: string
  /** Only the Owner role can have it. */
  ownerOnly?: boolean
}

/** Keys and meaning follow the backend catalog in internal/access/permissions.go. */
export const permissions: Permission[] = [
  { key: 'conn:dql', group: 'Databases', label: 'See data', help: 'SELECT' },
  { key: 'conn:dml', group: 'Databases', label: 'Change data', help: 'INSERT, UPDATE, DELETE' },
  { key: 'conn:ddl', group: 'Databases', label: 'Change tables', help: 'CREATE, ALTER, DROP' },
  {
    key: 'conn:execute',
    group: 'Databases',
    label: 'Run any query',
    help: 'All three above, in one permission',
  },

  {
    key: 'conn:read',
    group: 'Connections',
    label: 'See connection settings',
    help: 'Host, port, and options, but not passwords',
  },
  {
    key: 'conn:create',
    group: 'Connections',
    label: 'Add connections',
    help: 'Create and test new ones',
  },
  {
    key: 'conn:update',
    group: 'Connections',
    label: 'Edit connections',
    help: 'Including replacing saved passwords',
    requires: 'conn:read',
  },
  {
    key: 'conn:delete',
    group: 'Connections',
    label: 'Delete connections',
    help: 'Remove them from SQLWarden',
    requires: 'conn:read',
  },
  {
    key: 'conn:reveal_secret',
    group: 'Connections',
    label: 'See saved passwords',
    help: 'Show stored passwords and keys',
    requires: 'conn:read',
  },

  {
    key: 'policy:read',
    group: 'Access',
    label: 'See who has access',
    help: 'Roles and who has them',
  },
  {
    key: 'policy:modify',
    group: 'Access',
    label: 'Give and take away access',
    help: 'Also make, edit, and delete roles',
  },

  {
    key: 'env:read',
    group: 'Environments',
    label: 'See environments',
    help: 'Names and descriptions',
  },
  {
    key: 'env:create',
    group: 'Environments',
    label: 'Add environments',
    help: 'Inside a workspace',
  },
  {
    key: 'env:write',
    group: 'Environments',
    label: 'Edit environments',
    help: 'Names and settings',
  },
  {
    key: 'env:delete',
    group: 'Environments',
    label: 'Delete environments',
    help: 'Only when empty',
  },
  {
    key: 'env:deploy',
    group: 'Environments',
    label: 'Deploy to environments',
    help: 'Run deployment actions',
  },

  {
    key: 'wsfile:read',
    group: 'Shared files',
    label: 'Open shared files',
    help: 'List, open, and download',
  },
  {
    key: 'wsfile:create',
    group: 'Shared files',
    label: 'Add shared files',
    help: 'Files and folders',
  },
  {
    key: 'wsfile:write',
    group: 'Shared files',
    label: 'Edit shared files',
    help: 'Change, rename, and move',
  },
  {
    key: 'wsfile:delete',
    group: 'Shared files',
    label: 'Delete shared files',
    help: 'Files and folders',
  },

  { key: 'ws:read', group: 'Workspaces', label: 'See workspaces', help: 'Names and details' },
  {
    key: 'ws:create',
    group: 'Workspaces',
    label: 'Add workspaces',
    help: 'New and empty',
  },
  { key: 'ws:write', group: 'Workspaces', label: 'Edit workspaces', help: 'Names and settings' },
  {
    key: 'ws:delete',
    group: 'Workspaces',
    label: 'Delete workspaces',
    help: 'And everything in them',
  },

  {
    key: 'org:read',
    group: 'Organization',
    label: 'See the organization',
    help: 'Details, members, and teams',
  },
  {
    key: 'org:write',
    group: 'Organization',
    label: 'Edit the organization',
    help: 'Settings and teams',
  },
  { key: 'org:invite', group: 'Organization', label: 'Invite people', help: 'Add new members' },
  {
    key: 'org:delete',
    group: 'Organization',
    label: 'Delete the organization',
    help: 'And everything in it',
    ownerOnly: true,
  },
  {
    key: 'org:transfer_ownership',
    group: 'Organization',
    label: 'Choose owners',
    help: 'Hand over the organization',
    ownerOnly: true,
  },
]

export const permissionGroups = [...new Set(permissions.map((p) => p.group))]

/** Leaves out permissions that say nothing about using a database, such as seeing the organization. */
export function isAboutConnections(key: string) {
  return key.startsWith('conn:') || key.startsWith('policy:')
}

const queries = ['conn:dql', 'conn:dml', 'conn:ddl']

/** Adds what a permission includes, such as every kind of query for conn:execute. */
export function expand(keys: Iterable<string>) {
  const all = new Set(keys)
  if (all.has('conn:execute')) queries.forEach((key) => all.add(key))
  return all
}

/** Something about this combination that could surprise the person choosing it. */
export function surprises(keys: Iterable<string>) {
  const has = expand(keys)
  const notes = permissions
    .filter((p) => p.requires && has.has(p.key) && !has.has(p.requires))
    .map((p) => '“' + p.label + '” does nothing without ' + p.requires + '.')
  if (!has.has('conn:dql') && (has.has('conn:dml') || has.has('conn:ddl')))
    notes.unshift('SELECT is refused without conn:dql.')
  return notes
}
