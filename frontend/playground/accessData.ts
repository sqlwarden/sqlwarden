import { permissions } from './permissions'
import { sampleConnections, type Organization } from './sampleData'

/** Where a role is assigned: '' is the organization, then 'Workspace/Environment/Connection'. */
export type Path = string
export const levels = ['Organization', 'Workspace', 'Environment', 'Connection'] as const
export type Level = (typeof levels)[number]

export type Role = {
  name: string
  builtin: boolean
  /** Permission keys, such as conn:ddl. */
  permissions: string[]
  /**
   * Null for an organization role. Otherwise the one workspace it belongs to, or
   * '*' for a role that every workspace can use.
   */
  workspace: string | null
  /** Set when it can only be given on the workspace itself, not on something inside. */
  only?: Level
  /** Written by whoever made the role. */
  description?: string
}

const keysExcept = (skip: (p: (typeof permissions)[number]) => boolean) =>
  permissions.filter((p) => !skip(p)).map((p) => p.key)

const fileKeys = ['wsfile:read', 'wsfile:create', 'wsfile:write', 'wsfile:delete']

const queryRoles = [
  {
    name: 'Viewer',
    builtin: true,
    description: 'Reads data and opens shared files.',
    permissions: ['ws:read', 'env:read', 'conn:read', 'conn:dql', 'wsfile:read'],
  },
  {
    name: 'Editor',
    builtin: true,
    description: 'Reads and changes data, but not tables.',
    permissions: ['ws:read', 'env:read', 'conn:read', 'conn:dql', 'conn:dml', ...fileKeys],
  },
  {
    name: 'Developer',
    builtin: true,
    description: 'Runs any query, including changing tables.',
    permissions: ['ws:read', 'env:read', 'conn:read', 'conn:execute', ...fileKeys],
  },
]

/** The place of a role that covers every workspace, including ones created later. */
export const everyWorkspace = '*'

/**
 * Whether a role someone makes can hold this permission. Custom organization roles
 * never reach data; only the built-in Owner and Administrator do.
 */
export function fitsRole(p: (typeof permissions)[number], organizationRole: boolean) {
  const organizationOnly =
    p.group === 'Organization' || p.key === 'ws:create' || p.key === 'ws:delete'
  return organizationRole
    ? organizationOnly || p.group === 'Workspaces' || p.group === 'Access'
    : !organizationOnly
}

export const sampleRoles: Role[] = [
  {
    name: 'Owner',
    builtin: true,
    workspace: null,
    description: 'Full access to everything, including deleting the organization.',
    permissions: keysExcept(() => false),
  },
  {
    name: 'Administrator',
    builtin: true,
    workspace: null,
    description: 'Full access to every workspace, people, and settings.',
    permissions: keysExcept((p) => p.ownerOnly === true),
  },
  {
    name: 'Access Manager',
    builtin: true,
    workspace: null,
    description: 'Decides who gets access, without reaching data.',
    permissions: ['org:read', 'org:invite', 'ws:read', 'policy:read', 'policy:modify'],
  },
  {
    name: 'Member',
    builtin: true,
    workspace: null,
    description: 'Sees that the organization exists, and who is in it.',
    permissions: ['org:read'],
  },
  {
    name: 'Workspace Admin',
    builtin: true,
    workspace: '*',
    description: 'Manages everything in the workspace.',
    permissions: keysExcept((p) => !fitsRole(p, false)),
    only: 'Workspace',
  },
  {
    name: 'Workspace Member',
    builtin: true,
    workspace: '*',
    description: 'Sees the workspace, but can’t use its connections.',
    permissions: ['ws:read'],
    only: 'Workspace',
  },
  ...queryRoles.map((role) => ({ ...role, workspace: '*' })),
  {
    name: 'Connection reviewer',
    builtin: false,
    workspace: '*',
    description: 'Sees every connection and its settings, but can’t query it.',
    permissions: ['ws:read', 'env:read', 'conn:read'],
  },
  {
    name: 'Table fixer',
    builtin: false,
    workspace: 'Analytics',
    description: 'Repairs table structure during incidents.',
    permissions: ['conn:read', 'conn:dql', 'conn:ddl'],
  },
  { name: 'Schema deployer', builtin: false, workspace: 'Analytics', permissions: ['conn:ddl'] },
]

/** The roles that can be given in a workspace, or in the organization when it is empty. */
export function rolesIn(state: AccessState, workspace: string) {
  return state.roles.filter((r) =>
    workspace === '' ? r.workspace === null : r.workspace === '*' || r.workspace === workspace,
  )
}

/** Names repeat between workspaces and the organization, so where a role was given says which one it is. */
export function findRole(state: AccessState, name: string, at: Path) {
  return rolesIn(state, at.split('/')[0]).find((role) => role.name === name)
}

export type Subject = {
  id: string
  name: string
  kind: 'person' | 'team' | 'everyone'
  detail: string
  members?: string[]
  /** How the directory that owns this record is connected, such as SCIM or LDAP. Absent for people and teams managed here. */
  directory?: string
  /** The directory group a team follows. */
  group?: string
  signsInWith?: string
  joined?: string
  lastActive?: string
  suspended?: 'here' | 'directory'
}

const people: Subject[] = [
  ['sam', 'Sam Ortiz'],
  ['maya', 'Maya Chen'],
  ['priya', 'Priya Nair'],
  ['jonas', 'Jonas Weber'],
  ['aiko', 'Aiko Tanaka'],
  ['leo', 'Leo Martins'],
  ['nora', 'Nora Lindqvist'],
].map(([id, name], i) => ({
  id,
  name,
  kind: 'person',
  detail: id + '@acharya.cloud',
  signsInWith: 'Email and password',
  joined: 'Nov ' + (3 + i) + ', 2026',
  lastActive: i === 0 ? 'Today' : i + ' days ago',
}))

const teams: Subject[] = [
  {
    id: 'data',
    name: 'Data team',
    kind: 'team',
    detail: '3 people',
    members: ['priya', 'aiko', 'leo'],
  },
  {
    id: 'security',
    name: 'Security team',
    kind: 'team',
    detail: '2 people',
    members: ['aiko', 'jonas'],
  },
  { id: 'oncall', name: 'On-call', kind: 'team', detail: '2 people', members: ['jonas', 'priya'] },
]

/** Stands for everyone in one workspace, including people who are there through a team. */
export function everyoneIn(workspace: string, state: AccessState): Subject {
  const added = state.members[workspace] ?? []
  const members = new Set([
    ...state.people.filter((p) => added.includes(p.id)).map((p) => p.id),
    ...state.teams.filter((t) => added.includes(t.id)).flatMap((t) => t.members ?? []),
  ])
  return {
    id: '@' + workspace,
    name: 'Everyone in ' + workspace,
    kind: 'everyone',
    detail: plural(members.size, 'person', 'people'),
    members: [...members],
  }
}

export function subjects(org: string, state: AccessState): Subject[] {
  const { people, teams } = state
  return [
    ...people,
    ...teams.map((t) => ({ ...t, detail: plural(t.members?.length ?? 0, 'person', 'people') })),
    {
      id: 'everyone',
      name: 'Everyone in ' + org,
      kind: 'everyone',
      detail: people.length + ' people',
      members: people.map((p) => p.id),
    },
    ...Object.keys(state.members).map((workspace) => everyoneIn(workspace, state)),
  ]
}

export type Assignment = { id: number; who: string; role: string; at: Path; ends?: string }

export type Invitation = { email: string; expires: string | null; teams?: string[] }

export type DirectoryStatus = { synced: string; failing: boolean }

export type AccessState = {
  roles: Role[]
  people: Subject[]
  teams: Subject[]
  /** Null until the organization connects an identity provider. */
  directory: DirectoryStatus | null
  invitations: Invitation[]
  assignments: Assignment[]
  /** Ids of the people and teams added to each workspace. */
  members: Record<string, string[]>
}

export const initialAccess: AccessState = {
  roles: sampleRoles,
  people,
  teams,
  directory: null,
  invitations: [
    { email: 'ravi@acharya.cloud', expires: '5 days', teams: ['data'] },
    { email: 'tess@acharya.cloud', expires: null },
  ],
  assignments: [
    { id: 1, who: 'sam', role: 'Owner', at: '' },
    { id: 2, who: 'nora', role: 'Administrator', at: '' },
    { id: 3, who: 'everyone', role: 'Member', at: '' },
    { id: 4, who: 'maya', role: 'Workspace Admin', at: 'Analytics' },
    { id: 5, who: 'data', role: 'Viewer', at: 'Analytics/Production' },
    { id: 6, who: 'data', role: 'Developer', at: 'Analytics/Development' },
    {
      id: 7,
      who: 'priya',
      role: 'Table fixer',
      at: 'Analytics/Production/Orders',
      ends: '3 days',
    },
    { id: 8, who: 'oncall', role: 'Viewer', at: 'Commerce/Production', ends: '12 hours' },
    { id: 9, who: 'aiko', role: 'Workspace Admin', at: 'Commerce' },
    { id: 11, who: '@Analytics', role: 'Workspace Member', at: 'Analytics' },
    { id: 12, who: '@Commerce', role: 'Workspace Member', at: 'Commerce' },
    { id: 13, who: '@Infrastructure', role: 'Workspace Member', at: 'Infrastructure' },
    { id: 14, who: 'nora', role: 'Workspace Admin', at: 'Infrastructure' },
    { id: 15, who: 'security', role: 'Connection reviewer', at: everyWorkspace },
    { id: 16, who: 'nora', role: 'Editor', at: 'Analytics/Staging' },
    { id: 10, who: 'leo', role: 'Viewer', at: 'Commerce/Production/Orders' },
  ],
  members: {
    Analytics: ['maya', 'data', 'nora', 'sam'],
    Infrastructure: ['nora'],
    Commerce: ['aiko', 'oncall', 'nora', 'sam', 'leo'],
  },
}

export function levelOf(path: Path): Level {
  return levels[path === '' ? 0 : path.split('/').length]
}

export function placeName(path: Path, org: string) {
  if (path === everyWorkspace) return 'All workspaces'
  return path === '' ? org : path.slice(path.lastIndexOf('/') + 1)
}

/** The sample connection at a path, when the path is a connection. */
export function connectionAt(org: Organization, path: Path) {
  const [workspaceName, environment, name] = path.split('/')
  const workspace = org.workspaces.find((w) => w.name === workspaceName)
  return workspace && name
    ? sampleConnections(workspace).find(
        (c) => c.name === name && c.environment.name === environment,
      )
    : undefined
}

/** Whether an assignment gives access in every workspace, as Owner and Administrator do. */
export function reachesEveryWorkspace(a: Assignment) {
  return a.at === everyWorkspace || (a.at === '' && ['Owner', 'Administrator'].includes(a.role))
}

export function covers(outer: Path, inner: Path) {
  if (outer === everyWorkspace) return inner !== ''
  return outer === '' || outer === inner || inner.startsWith(outer + '/')
}

/** Environments and connections inside one workspace, in tree order. */
export function placesIn(org: Organization, workspaceName: string): Path[] {
  const workspace = org.workspaces.find((w) => w.name === workspaceName)
  if (!workspace) return []
  const connections = sampleConnections(workspace)
  const names = [...new Set(connections.map((c) => c.environment.name))]
  return names.flatMap((name) => [
    workspaceName + '/' + name,
    ...connections
      .filter((c) => c.environment.name === name)
      .map((c) => workspaceName + '/' + name + '/' + c.name),
  ])
}

export function connectionCount(org: Organization, path: Path) {
  if (path === '' || path === everyWorkspace)
    return org.workspaces.reduce((sum, w) => sum + w.connections, 0)
  return placesIn(org, path.split('/')[0]).filter(
    (place) => levelOf(place) === 'Connection' && covers(path, place),
  ).length
}

/** The subject itself plus every group it belongs to. */
export function identities(who: string, org: string, state: AccessState): string[] {
  return [
    who,
    ...subjects(org, state)
      .filter((s) => s.members?.includes(who))
      .map((s) => s.id),
  ]
}

export function assignmentsFor(state: AccessState, who: string, org: string) {
  const ids = identities(who, org, state)
  return state.assignments.filter((a) => ids.includes(a.who))
}

export function capabilitiesOf(state: AccessState, assignments: Assignment[]) {
  return new Set(assignments.flatMap((a) => findRole(state, a.role, a.at)?.permissions ?? []))
}

/**
 * Owners who can sign in without a directory: added here, not suspended, and not
 * an owner only because a synced group says so. There must always be at least one,
 * or a directory outage would lock everyone out.
 */
export function fallbackOwners(state: AccessState) {
  const teams = state.teams.filter((t) => !t.directory)
  const owners = state.assignments
    .filter((a) => a.role === 'Owner' && a.at === '')
    .map((a) => a.who)
  return state.people.filter(
    (p) =>
      !p.directory &&
      !p.suspended &&
      (owners.includes(p.id) ||
        teams.some((t) => owners.includes(t.id) && t.members?.includes(p.id))),
  )
}

export function isLastOwner(state: AccessState, assignment: Assignment) {
  return (
    assignment.role === 'Owner' &&
    fallbackOwners({
      ...state,
      assignments: state.assignments.filter((a) => a.id !== assignment.id),
    }).length === 0
  )
}

export function joinWords(words: string[]) {
  if (words.length < 2) return words.join('')
  return words.slice(0, -1).join(', ') + ' and ' + words[words.length - 1]
}

export const organizationRoles = ['Owner', 'Administrator', 'Access Manager', 'Member'] as const
export type OrganizationRole = (typeof organizationRoles)[number]

function highest(names: string[]): OrganizationRole {
  return organizationRoles.find((role) => names.includes(role)) ?? 'Member'
}

/** The organization role given to this person or team itself. */
export function directRole(state: AccessState, who: string) {
  return highest(state.assignments.filter((a) => a.who === who && a.at === '').map((a) => a.role))
}

/** The highest organization role someone gets from a team, and that team. */
export function roleFromTeams(state: AccessState, who: string) {
  const granting = state.assignments
    .filter((a) => a.at === '' && a.role !== 'Member')
    .flatMap((a) => {
      const team = state.teams.find((t) => t.id === a.who && t.members?.includes(who))
      return team ? [{ role: highest([a.role]), team }] : []
    })
  return granting.sort(
    (a, b) => organizationRoles.indexOf(a.role) - organizationRoles.indexOf(b.role),
  )[0]
}

export function organizationRole(state: AccessState, who: string): OrganizationRole {
  return highest([directRole(state, who), roleFromTeams(state, who)?.role ?? 'Member'])
}

export function withDirectRole(
  state: AccessState,
  who: string,
  role: OrganizationRole,
): AccessState {
  const kept = state.assignments.filter(
    (a) => a.who !== who || a.at !== '' || !organizationRoles.some((name) => name === a.role),
  )
  if (role === 'Member') return { ...state, assignments: kept }
  const id = Math.max(0, ...state.assignments.map((a) => a.id)) + 1
  return { ...state, assignments: [...kept, { id, who, role, at: '' }] }
}

export function plural(count: number, one: string, many = one + 's') {
  return count + ' ' + (count === 1 ? one : many)
}
