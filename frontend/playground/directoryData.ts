import {
  everyWorkspace,
  initialAccess,
  type AccessState,
  type Role,
  type Subject,
} from './accessData'

export const signInSetups = ['Invites only', 'Directory sync', 'Sync failing'] as const
export type SignInSetup = (typeof signInSetups)[number]

const first =
  'Ada Ben Carla Diego Elif Farid Grace Hana Ivan Julia Kofi Lena Marco Nadia Omar Petra Quinn Rosa Stefan Tara Uma Victor Wanda Xavier Yuki Zane Amara Bruno Chloe Dmitri Esther Felix Gita Hugo Ines Joao Karin Luca Mina Noah Olga Paulo Rania Sofia Theo Ursula Vera Will'.split(
    ' ',
  )
const last =
  'Adler Bauer Costa Dahl Eriksen Fontaine Garcia Haddad Ito Jansen Khan Larsen Moreau Novak Okafor Patel Quist Rossi Silva Tran Ueda Vogel Walsh Xu Yilmaz Zhou Abadi Berg Cruz Doyle Endo Fischer Gomez Hansen Ivanov Joshi Kim Lopez Meyer Nguyen Olsen Park Reyes Sato Torres Ulrich Vance Weiss Young Zapata'.split(
    ' ',
  )
const departments = [
  'Engineering',
  'Data',
  'Finance',
  'Support',
  'Marketing',
  'Sales',
  'Security',
  'Operations',
  'Legal',
  'People',
  'Product',
  'Design',
]
const individualPlaces = [
  'Analytics/Staging',
  'Commerce/Staging',
  'Infrastructure/Development',
  'Analytics/Development/Product events',
  'Commerce/Production/Orders',
]
const regions = ['Europe', 'Americas', 'Asia Pacific']
const scim = 'SCIM'
const ldap = 'LDAP'

const kinds: [suffix: string, keys: string[], description?: string][] = [
  ['reader', ['conn:read', 'conn:dql'], 'Read-only reporting.'],
  ['editor', ['conn:read', 'conn:dql', 'conn:dml', 'wsfile:read']],
  ['migrations', ['conn:read', 'conn:dql', 'conn:ddl', 'env:read', 'env:deploy']],
  ['on-call', ['conn:read', 'conn:execute'], 'Full query access while on call.'],
  ['connection manager', ['conn:read', 'conn:create', 'conn:update', 'conn:delete', 'env:read']],
  ['auditor', ['conn:read', 'policy:read', 'env:read', 'ws:read'], 'Reviews access every quarter.'],
  ['files', ['wsfile:read', 'wsfile:create', 'wsfile:write', 'wsfile:delete']],
]

/** What years of one role per team and task tend to leave behind. */
function manyRoles(perDepartment: number): Role[] {
  return departments.flatMap((department) =>
    kinds.slice(0, perDepartment).map(([suffix, keys, description]) => ({
      name: department + ' ' + suffix,
      builtin: false,
      workspace: everyWorkspace,
      permissions: keys,
      description,
    })),
  )
}

function directoryPerson(i: number): Subject {
  const given = first[i % first.length]
  // 7 and 37 are coprime to 50, so no first and last name repeat together.
  const family = last[(i * 7 + Math.floor(i / first.length)) % last.length]
  const directory = i % 9 === 0 ? ldap : scim
  return {
    id: 'p' + i,
    name: given + ' ' + family,
    kind: 'person',
    detail: (given + '.' + family).toLowerCase() + '@acharya.cloud',
    directory,
    signsInWith: directory === scim ? 'OIDC single sign-on' : 'LDAP password',
    joined: 'Oct ' + (1 + (i % 28)) + ', 2026',
    lastActive: i % 6 === 0 ? 'Never' : i % 5 === 0 ? 'Today' : (i % 40) + 1 + ' days ago',
    suspended: i % 170 === 3 ? 'directory' : i % 900 === 7 ? 'here' : undefined,
  }
}

function syncedTeam(name: string, members: string[], directory = scim): Subject {
  return {
    id: 'group-' + name.toLowerCase().replaceAll(' ', '-'),
    name,
    kind: 'team',
    detail: 'Team',
    members,
    directory,
    group:
      directory === scim ? name.toLowerCase().replaceAll(' ', '-') : 'CN=' + name + ',OU=Groups',
  }
}

/** The small sample organization, or the same one with a 2,400 person directory behind it. */
export function sampleAccess(setup: SignInSetup): AccessState {
  if (setup === 'Invites only') return initialAccess
  const generated = Array.from({ length: first.length * last.length }, (_, i) => directoryPerson(i))
  // Sam keeps a password so that someone can still sign in when the directory is down.
  const known = initialAccess.people.map((p) =>
    p.id === 'sam' ? p : { ...p, directory: scim, signsInWith: 'OIDC single sign-on' },
  )
  const inDepartment = (d: number) => generated.filter((_, i) => i % departments.length === d)
  const teams = departments.flatMap((name, d) => {
    const members = inDepartment(d)
    return [
      syncedTeam(
        name,
        members.map((p) => p.id),
        d === 8 ? ldap : scim,
      ),
      ...regions.map((region, r) =>
        syncedTeam(
          name + ' ' + region,
          members.filter((_, i) => i % regions.length === r).map((p) => p.id),
        ),
      ),
    ]
  })
  const pickPeople = (from: number, count: number) =>
    generated
      .slice(from, from + count)
      .filter((p) => !p.suspended)
      .map((p) => p.id)
  // People given access one by one, as happens before teams are set up well.
  const individuals = generated.slice(100, 340).filter((p) => !p.suspended)
  const joined = (workspace: string) =>
    individuals
      .filter((_, i) => individualPlaces[i % individualPlaces.length].startsWith(workspace))
      .map((p) => p.id)
  const regional = (region: string) =>
    departments.map((name) => 'group-' + name.toLowerCase() + '-' + region)
  const nextId = Math.max(...initialAccess.assignments.map((a) => a.id)) + 1
  return {
    ...initialAccess,
    assignments: [
      ...initialAccess.assignments,
      { id: nextId, who: 'group-organization-owners', role: 'Owner', at: '' },
      { id: nextId + 1, who: 'group-it-admins', role: 'Administrator', at: '' },
      { id: nextId + 2, who: 'group-data-europe', role: 'Viewer', at: 'Analytics' },
      { id: nextId + 3, who: 'group-finance', role: 'Viewer', at: 'Analytics/Production/Billing' },
      { id: nextId + 4, who: 'group-product', role: 'Editor', at: 'Analytics/Development' },
      { id: nextId + 5, who: 'group-support', role: 'Viewer', at: 'Commerce/Production' },
      {
        id: nextId + 6,
        who: 'group-engineering',
        role: 'Developer',
        at: 'Infrastructure/Development',
      },
      ...departments.flatMap((name, i) => {
        const team = 'group-' + name.toLowerCase()
        return [
          {
            id: nextId + 1000 + i,
            who: team + '-americas',
            role: name + ' reader',
            at: 'Commerce',
          },
          {
            id: nextId + 1100 + i,
            who: team + '-europe',
            role: name + ' editor',
            at: 'Analytics/Development',
          },
          {
            id: nextId + 1200 + i,
            who: team + '-asia-pacific',
            role: name + ' migrations',
            at: 'Infrastructure/Staging',
          },
        ]
      }),
      { id: nextId + 7, who: 'group-security', role: 'Security auditor', at: everyWorkspace },
      { id: nextId + 8, who: 'group-operations', role: 'Operations on-call', at: everyWorkspace },
      ...individuals.map((p, i) => ({
        id: nextId + 10 + i,
        who: p.id,
        role: i % 9 === 0 ? 'Developer' : i % 4 === 0 ? 'Editor' : 'Viewer',
        at: individualPlaces[i % individualPlaces.length],
      })),
    ],
    roles: [
      ...initialAccess.roles,
      ...manyRoles(7),
      {
        name: 'People manager',
        builtin: false,
        workspace: null,
        description: 'Invites people and manages teams.',
        permissions: ['org:read', 'org:write', 'org:invite'],
      },
      {
        name: 'Access auditor',
        builtin: false,
        workspace: null,
        description: 'Reviews who has which role.',
        permissions: ['org:read', 'ws:read', 'policy:read'],
      },
      {
        name: 'Workspace creator',
        builtin: false,
        workspace: null,
        permissions: ['org:read', 'ws:read', 'ws:create'],
      },
    ],
    people: [...known, ...generated],
    teams: [
      ...initialAccess.teams,
      ...teams,
      syncedTeam('Organization owners', pickPeople(20, 3)),
      syncedTeam('IT admins', pickPeople(40, 8)),
    ],
    directory: {
      synced: setup === 'Sync failing' ? 'today at 9:14' : '4 minutes ago',
      failing: setup === 'Sync failing',
    },
    members: {
      ...initialAccess.members,
      Commerce: [
        ...initialAccess.members.Commerce,
        'group-support',
        ...regional('americas'),
        ...joined('Commerce'),
      ],
      Infrastructure: [
        'nora',
        'group-engineering',
        ...regional('asia-pacific'),
        ...joined('Infrastructure'),
      ],
      Analytics: [
        ...initialAccess.members.Analytics,
        'group-data-europe',
        'group-finance',
        'group-product',
        ...regional('europe'),
        ...joined('Analytics'),
      ],
    },
  }
}
