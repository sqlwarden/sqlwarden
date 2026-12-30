import { cn } from '#/lib/utils'

type Status = 'Mocked up' | 'Exists today' | 'New page' | 'Planned'
type Row = [page: string, holds: string, today: string, status: Status]

const areas: { title: string; question: string; rows: Row[] }[] = [
  {
    title: 'Organization',
    question: 'Who is here, what are the rules, and which workspaces exist?',
    rows: [
      [
        'Home',
        'Workspaces to jump into',
        'No home page; the organization opens on Workspaces',
        'Mocked up',
      ],
      ['Workspaces', 'Every workspace you can see', 'Workspaces', 'Exists today'],
      ['Access → Members', 'People and pending invitations', 'Members', 'Mocked up'],
      ['Access → Teams', 'Groups you assign roles to', 'A tab inside Members', 'Mocked up'],
      ['Access → Role assignments', 'Who has which role, on what', 'Role assignments', 'Mocked up'],
      ['Access → Roles', 'What each role allows', 'A tab inside Role assignments', 'Mocked up'],
      [
        'Settings → Data & security',
        'Query and export limits, history, file revisions, stored database structure, revealing secrets',
        'Split between Runtime and General',
        'New page',
      ],
      ['Audit logs', 'Who did what, and when', 'Not available', 'Planned'],
      ['Settings → General', 'Name, slug, delete organization', 'General', 'Exists today'],
      [
        'Settings → Identity providers',
        'Single sign-on, LDAP, and syncing people and groups',
        'Not available',
        'Planned',
      ],
      ['Settings → Vault', 'Keep credentials in an outside vault', 'Not available', 'Planned'],
    ],
  },
  {
    title: 'Workspace',
    question: 'Which databases are here, and who can use them?',
    rows: [
      [
        'Overview',
        'What needs attention, recent work',
        'Mostly links to other pages',
        'Exists today',
      ],
      ['SQL editor', 'Write and run SQL', 'SQL editor', 'Exists today'],
      ['Databases → Connections', 'Find, open, and manage connections', 'Connections', 'Mocked up'],
      [
        'Databases → Environments',
        'Groups of connections, and roles assigned to a whole group',
        'Environments',
        'Mocked up',
      ],
      [
        'Databases → Database sessions',
        'See and end open sessions',
        'API only, no page',
        'Mocked up',
      ],
      ['Access → Members', 'People and teams in this workspace', 'Workspace members', 'Mocked up'],
      [
        'Access → Role assignments',
        'Roles on this workspace, its environments, and its connections',
        'Role assignments',
        'Mocked up',
      ],
      [
        'Access → Roles',
        'Roles that belong to this workspace',
        'A tab inside Role assignments',
        'Mocked up',
      ],
      ['Settings → General', 'Name, description, delete workspace', 'Settings', 'Exists today'],
    ],
  },
  {
    title: 'Connection',
    question: 'What is this database, and who can reach it?',
    rows: [
      ['Details', 'Type, host, TLS, SSH, access mode', 'Only in the edit dialog', 'Mocked up'],
      [
        'Access',
        'Everyone who can use it, grouped by where the role was assigned',
        'Not available in one place',
        'Mocked up',
      ],
    ],
  },
]

const rules = [
  [
    'Each thing has one home.',
    'Everywhere else links to it, so nobody has to guess which copy is the real one.',
  ],
  [
    'Access looks the same at every level.',
    'Organization, workspace, environment, and connection all show who, which role, and where it came from.',
  ],
  [
    'Settings are not permissions.',
    'Settings hold limits that apply to everyone. Access holds what each person may do.',
  ],
  [
    'Running the organization isn’t access to data.',
    'Owners and Administrators reach everything. Any other organization role needs a workspace role to reach data.',
  ],
  ['You only see what you can use.', 'Pages you have no permission for stay out of the sidebar.'],
]

export function PlanPage() {
  return (
    <main className="min-h-0 flex-1 overflow-auto bg-background">
      <div className="mx-auto max-w-5xl px-5 py-10 sm:px-8">
        <h1 className="font-heading text-2xl font-semibold tracking-tight">Product map</h1>
        <p className="mt-1 max-w-2xl text-sm text-muted-foreground">
          Where everything lives. Personal account pages and instance administration stay separate,
          as they are today.
        </p>
        <dl className="mt-8 grid gap-x-10 gap-y-5 sm:grid-cols-2">
          {rules.map(([title, body]) => (
            <div key={title}>
              <dt className="text-sm font-medium">{title}</dt>
              <dd className="mt-0.5 text-sm text-muted-foreground">{body}</dd>
            </div>
          ))}
        </dl>
        {areas.map((area) => (
          <section key={area.title} className="mt-12">
            <h2 className="font-heading text-lg font-semibold">{area.title}</h2>
            <p className="mb-3 text-sm text-muted-foreground">{area.question}</p>
            <div className="overflow-x-auto rounded-xl border">
              <table className="w-full min-w-[44rem] text-left text-sm">
                <thead className="text-xs text-muted-foreground">
                  <tr className="border-b">
                    {['Page', 'What it holds', 'Today', 'Status'].map((h) => (
                      <th key={h} className="px-4 py-2 font-medium">
                        {h}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody className="divide-y">
                  {area.rows.map(([page, holds, today, status]) => (
                    <tr key={page} className="align-top">
                      <td className="w-56 px-4 py-2.5 font-medium">{page}</td>
                      <td className="px-4 py-2.5">{holds}</td>
                      <td className="w-56 px-4 py-2.5 text-muted-foreground">{today}</td>
                      <td className="px-4 py-2.5 whitespace-nowrap">
                        <span
                          className={cn(
                            'rounded-full border px-2 py-0.5 text-xs',
                            status === 'Mocked up' && 'border-primary/30 bg-primary/10',
                            status === 'Planned' && 'border-dashed text-muted-foreground',
                          )}
                        >
                          {status}
                        </span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
        ))}
      </div>
    </main>
  )
}
