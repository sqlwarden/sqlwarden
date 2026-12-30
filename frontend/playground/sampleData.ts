export type SampleWorkspace = {
  name: string
  environments: number
  connections: number
  /** The counts before it was grown for the large sample. Those rows stay the same. */
  base?: { environments: number; connections: number }
}
export type Organization = { name: string; workspaces: SampleWorkspace[] }

export const organizations: Organization[] = [
  {
    name: 'acharya.cloud',
    workspaces: [
      { name: 'Analytics', environments: 3, connections: 8 },
      { name: 'Commerce', environments: 2, connections: 5 },
      { name: 'Infrastructure', environments: 3, connections: 4 },
    ],
  },
  {
    name: 'Studio North',
    workspaces: [
      { name: 'Reporting', environments: 2, connections: 3 },
      { name: 'Development', environments: 1, connections: 2 },
    ],
  },
]

const departments = [
  'Payments',
  'Support',
  'Marketing',
  'Finance',
  'Inventory',
  'Engineering',
  'Security',
  'Customer success',
  'Data science',
  'Operations',
]
const regions = [
  'Europe',
  'North America',
  'Asia Pacific',
  'South America',
  'Central',
  'West',
  'East',
  'South',
  'North',
  'Global',
]
/** What a workspace that many teams share for years tends to hold. */
const growth: Partial<Record<string, { environments: number; connections: number }>> = {
  Analytics: { environments: 24, connections: 320 },
  Commerce: { environments: 10, connections: 85 },
  Infrastructure: { environments: 8, connections: 60 },
}

export function sampleOrganization(org: Organization, count: number, large = false): Organization {
  const workspaces = org.workspaces.map((w) => {
    const grown = large ? growth[w.name] : undefined
    return grown
      ? {
          name: w.name,
          ...grown,
          base: { environments: w.environments, connections: w.connections },
        }
      : w
  })
  const extra = Array.from({ length: Math.max(0, count - workspaces.length) }, (_, i) => ({
    name: departments[i % departments.length] + ' · ' + regions[Math.floor(i / departments.length)],
    environments: 1 + (i % 4),
    connections: 2 + (i % 12),
  }))
  return { ...org, workspaces: [...workspaces, ...extra] }
}

const tones: Record<string, { dot: string; text: string }> = {
  rose: { dot: 'bg-rose-500', text: 'text-rose-500' },
  amber: { dot: 'bg-amber-500', text: 'text-amber-500' },
  emerald: { dot: 'bg-emerald-500', text: 'text-emerald-500' },
  sky: { dot: 'bg-sky-500', text: 'text-sky-500' },
  zinc: { dot: 'bg-zinc-400', text: 'text-zinc-400' },
}

/** Colors are a proposal: environments have no color or tier in the API today. */
export const environments = [
  { name: 'Production', dot: 'bg-rose-500', text: 'text-rose-500' },
  { name: 'Staging', dot: 'bg-amber-500', text: 'text-amber-500' },
  { name: 'Development', dot: 'bg-emerald-500', text: 'text-emerald-500' },
  { name: 'Sandbox', dot: 'bg-sky-500', text: 'text-sky-500' },
  // Only in the large sample.
  ...[
    ...['Production EU', 'Production US', 'Production APAC', 'Production DR'].map((name) => [
      name,
      'rose',
    ]),
    ...['Staging EU', 'Staging US', 'Staging APAC', 'Pre-production'].map((name) => [
      name,
      'amber',
    ]),
    ...[
      'QA',
      'QA automation',
      'Load testing',
      'Integration',
      'Development EU',
      'Development US',
    ].map((name) => [name, 'emerald']),
    ...['Data science', 'Reporting', 'Partner sandbox'].map((name) => [name, 'sky']),
    ...['Training', 'Migration 2026', 'Legacy', 'Disaster drills'].map((name) => [name, 'zinc']),
  ].map(([name, tone]) => ({ name, ...tones[tone] })),
]

const databases = [
  ['Orders', 'postgres'],
  ['Orders replica', 'postgres'],
  ['Product events', 'mysql'],
  ['Billing', 'sqlserver'],
  ['Customer profiles', 'postgres'],
  ['Search index', 'mysql'],
  ['Data warehouse', 'cockroachdb'],
  ['Reporting cache', 'sqlite'],
  ['Inventory', 'mariadb'],
  ['Legacy ERP', 'oracle'],
  ['Feature flags', 'neon'],
  ['Notifications', 'supabase'],
  ['Sessions', 'tidb'],
]

export const environmentColors = [
  { name: 'Red', dot: 'bg-rose-500', text: 'text-rose-500' },
  { name: 'Amber', dot: 'bg-amber-500', text: 'text-amber-500' },
  { name: 'Green', dot: 'bg-emerald-500', text: 'text-emerald-500' },
  { name: 'Blue', dot: 'bg-sky-500', text: 'text-sky-500' },
  { name: 'Purple', dot: 'bg-violet-500', text: 'text-violet-500' },
  { name: 'Gray', dot: 'bg-zinc-400', text: 'text-zinc-400' },
]

export type SampleEnvironment = {
  /** The name the sample connections and role assignments know it by. */
  id: string
  name: string
  description: string
  color: number
}

const descriptions = [
  'Live customer data. Take care.',
  'A copy of production for checking releases.',
  'For everyday work. Safe to break.',
  '',
]

const firstLargeOnly = 4

function environmentsOf(workspace: SampleWorkspace) {
  const base = environments.slice(0, workspace.base?.environments ?? workspace.environments)
  return [
    ...base,
    ...environments.slice(firstLargeOnly, firstLargeOnly + workspace.environments - base.length),
  ]
}

export function sampleEnvironments(workspace: SampleWorkspace): SampleEnvironment[] {
  return environmentsOf(workspace).map(({ name, text }) => ({
    id: name,
    name,
    description: descriptions[environments.findIndex((env) => env.name === name)] ?? '',
    color: environmentColors.findIndex((color) => color.text === text),
  }))
}

export type SampleConnection = ReturnType<typeof buildConnection>

function buildConnection(
  id: number,
  name: string,
  driver: string,
  environment: (typeof environments)[number],
  host: string,
  created: string,
) {
  const i = id - 1
  const slug = name.toLowerCase().replaceAll(' ', '-')
  const file = driver === 'sqlite'
  return {
    id,
    name,
    driver,
    environment,
    host: file ? 'Local file' : host,
    database: file ? '/data/' + slug + '.db' : slug.replaceAll('-', '_'),
    tls: file ? 'Not applicable' : i % 3 === 2 ? 'Prefer' : 'Verify full',
    ssh: !file && i % 4 === 1,
    restricted: i % 3 === 0,
    needsReentry: i % 60 === 4,
    created,
  }
}

const built = new Map<string, SampleConnection[]>()

export function sampleConnections(workspace: SampleWorkspace): SampleConnection[] {
  const key = [workspace.name, workspace.connections, workspace.environments].join('/')
  const known = built.get(key)
  if (known) return known
  const base = workspace.base ?? workspace
  // Training stays empty, so that there is an environment that can be deleted.
  const targets = environmentsOf(workspace).filter((env) => env.name !== 'Training')
  const list = Array.from({ length: workspace.connections }, (_, i) => {
    if (i < base.connections) {
      const [name, driver] = databases[i % databases.length]
      return buildConnection(
        i + 1,
        name,
        driver,
        environments[i % base.environments],
        name.toLowerCase().replaceAll(' ', '-') + '.db.internal',
        'Nov ' + (3 + i) + ', 2026',
      )
    }
    const extra = i - base.connections
    const slot = extra % targets.length
    const round = Math.floor(extra / targets.length)
    // Different in every round, so a name appears once per environment but again in others.
    const [database, driver] = databases[(round * 5 + slot) % databases.length]
    const name =
      departments[round % departments.length] + ' ' + database.toLowerCase().replace('erp', 'ERP')
    const slug = (text: string) => text.toLowerCase().replaceAll(' ', '-')
    return buildConnection(
      i + 1,
      name,
      driver,
      targets[slot],
      slug(name) + '.' + slug(targets[slot].name) + '.db.internal',
      'Oct ' + (1 + (i % 28)) + ', 2026',
    )
  })
  built.set(key, list)
  return list
}
