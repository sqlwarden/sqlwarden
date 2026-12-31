import {
  organizations,
  sampleConnections,
  sampleOrganization,
  type SampleConnection,
} from './sampleData'

export const agentPolicies = ['On', 'Read-only', 'Off'] as const
export type AgentPolicy = (typeof agentPolicies)[number]

export const amounts = ['Large', 'Small', 'None'] as const
export type Amount = (typeof amounts)[number]

/** What an agent may do on one connection, from least to most. Each includes the ones before it. */
export const levels = [
  { id: 'structure', label: 'See tables only', help: 'Names and columns', keys: ['conn:read'] },
  { id: 'read', label: 'Read data', help: 'SELECT', keys: ['conn:read', 'conn:dql'] },
  {
    id: 'change',
    label: 'Change data',
    help: 'INSERT, UPDATE, DELETE',
    keys: ['conn:read', 'conn:dql', 'conn:dml'],
  },
  {
    id: 'tables',
    label: 'Change tables',
    help: 'CREATE, ALTER, DROP',
    keys: ['conn:read', 'conn:dql', 'conn:dml', 'conn:ddl'],
  },
  {
    id: 'anything',
    label: 'Run anything',
    help: 'Any SQL, without checks',
    keys: ['conn:read', 'conn:execute'],
  },
] as const
export type LevelId = (typeof levels)[number]['id']

export function rank(id: LevelId) {
  return levels.findIndex((level) => level.id === id)
}

/** Which connections a grant covers, and what each one allows. */
export type Choices = Partial<Record<string, LevelId>>

export type AgentConnection = SampleConnection & {
  /** Unique across workspaces. */
  key: string
  workspace: string
  /** The most the signed-in person can do there, so the most they can pass on. */
  most: LevelId
}

/** What Maya may do herself. She has no role in Infrastructure, so it stays out of the list. */
function ownLevel(workspace: string, environment: string): LevelId | null {
  if (workspace === 'Infrastructure') return null
  if (workspace !== 'Commerce') return 'anything'
  return environment.startsWith('Production') ? 'read' : 'change'
}

export function agentConnections(organization: string, amount: Amount): AgentConnection[] {
  const org = organizations.find((o) => o.name === organization)
  if (!org || amount === 'None') return []
  return sampleOrganization(org, 0, amount === 'Large').workspaces.flatMap((w) =>
    sampleConnections(w).flatMap((c) => {
      const most = ownLevel(w.name, c.environment.name)
      return most ? [{ ...c, key: w.name + '/' + c.id, workspace: w.name, most }] : []
    }),
  )
}

/** From docs/agent-access.md. The real pages should get these from each engine. */
const notForAgents = ['neon', 'supabase']
const readOnlyGaps = ['oracle', 'tidb', 'sqlserver']

export function agentsSupported(c: AgentConnection) {
  return !notForAgents.includes(c.driver)
}

/** True where a read can still have effects that read-only mode doesn’t stop. */
export function hasReadOnlyGap(c: AgentConnection) {
  return readOnlyGaps.includes(c.driver)
}

export const lifetimes = [1, 7, 30, 90, 366]

export function untilDate(days: number) {
  const date = new Date()
  date.setDate(date.getDate() + days)
  return date.toLocaleDateString('en-US', { month: 'long', day: 'numeric', year: 'numeric' })
}
