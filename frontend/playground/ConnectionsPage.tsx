import { useState, type ReactNode } from 'react'
import { EmptyState } from '#/components/EmptyState'
import { DriverBadge } from '#/components/ide/DriverBadge'
import { findFrontendEngine } from '#/components/ide/engines/registry'
import { SearchInput } from '#/components/SearchInput'
import { Button } from '#/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '#/components/ui/dropdown-menu'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '#/components/ui/tabs'
import { Icon } from '#/lib/icons'
import { cn } from '#/lib/utils'
import { PlaceAccess, type AccessContext } from './AccessParts'
import { plural } from './accessData'
import { Filter, GroupBy, ListCard, ListGroup, usePages } from './ListParts'
import type { Go, PageFilter } from './navigation'
import { ListError, ListLoading } from './PageStates'
import { sampleConnections, type SampleConnection, type SampleWorkspace } from './sampleData'

export const pageStates = ['Ready', 'View only', 'Empty', 'Loading', 'Error'] as const
export type PageState = (typeof pageStates)[number]

function engineLabel(driver: string) {
  return findFrontendEngine(driver)?.label ?? driver
}

function Pill({ children, tone }: { children: ReactNode; tone?: 'warning' }) {
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] text-muted-foreground',
        tone && 'border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-200',
      )}
    >
      {children}
    </span>
  )
}

function Badges({ connection }: { connection: SampleConnection }) {
  return (
    <>
      {connection.restricted && (
        <Pill>
          <Icon name="user-lock-02" size={11} /> Restricted
        </Pill>
      )}
      {connection.needsReentry && (
        <Pill tone="warning">
          <Icon name="alert-triangle" size={11} /> Re-enter settings
        </Pill>
      )}
    </>
  )
}

function Dot({ className }: { className: string }) {
  return <span aria-hidden="true" className={cn('size-2 shrink-0 rounded-full', className)} />
}

/** More than this and groups start folded, so that every group fits on the screen. */
const foldedAbove = 30
const shownPerGroup = 10
const statuses = ['Re-enter settings', 'Restricted']

export function ConnectionsPage({
  workspace,
  context,
  state,
  filter,
  go,
}: {
  workspace: SampleWorkspace
  context: AccessContext
  state: PageState
  filter?: PageFilter
  go: Go
}) {
  const [search, setSearch] = useState('')
  const [environment, setEnvironment] = useState(filter?.environment ?? 'Any')
  const [type, setType] = useState('Any')
  const [status, setStatus] = useState('Any')
  const [groupBy, setGroupBy] = useState('Environment')
  const [toggled, setToggled] = useState<{ filters: string; names: string[] }>({
    filters: '',
    names: [],
  })
  const [selectedId, setSelectedId] = useState<number | null>(filter?.connection ?? null)
  const manage = state !== 'View only'
  const connections = state === 'Empty' ? [] : sampleConnections(workspace)
  const query = search.trim().toLowerCase()
  const found = connections
    .filter(
      (c) =>
        [c.name, c.host, c.database].join(' ').toLowerCase().includes(query) &&
        (environment === 'Any' || c.environment.name === environment) &&
        (type === 'Any' || engineLabel(c.driver) === type) &&
        (status === 'Any' || (status === 'Restricted' ? c.restricted : c.needsReentry)),
    )
    .sort(
      (a, b) =>
        a.name.localeCompare(b.name) || a.environment.name.localeCompare(b.environment.name),
    )
  const filters = [query, environment, type, status, groupBy].join('|')
  const { page, rows, footer } = usePages(found, 'connections', filters)
  const selected = connections.find((c) => c.id === selectedId)
  const ready = state === 'Ready' || state === 'View only'
  const visit = (page: string) => go(page, workspace.name)

  // Grouping by something that is already narrowed to one value would give a single group.
  const byType = groupBy === 'Database type'
  const grouped = groupBy !== 'Nothing' && (byType ? type : environment) === 'Any'
  const groupOf = (c: SampleConnection) => (byType ? engineLabel(c.driver) : c.environment.name)
  const groups = grouped
    ? [...new Set(found.map(groupOf))]
        .sort((a, b) => a.localeCompare(b))
        .map((name) => ({ name, items: found.filter((c) => groupOf(c) === name) }))
    : []
  const openAtFirst = query !== '' || found.length <= foldedAbove
  const flipped = toggled.filters === filters ? toggled.names : []
  const toggle = (name: string) =>
    setToggled({
      filters,
      names: flipped.includes(name) ? flipped.filter((n) => n !== name) : [...flipped, name],
    })
  const clear = () => {
    setSearch('')
    setEnvironment('Any')
    setType('Any')
    setStatus('Any')
  }

  function row(c: SampleConnection) {
    return (
      <li
        key={c.id}
        className={cn(
          'relative flex items-center gap-4 py-2.5 pr-2 pl-4 hover:bg-muted/40',
          selectedId === c.id && 'bg-muted/60',
        )}
      >
        <DriverBadge driver={c.driver} size="sm" />
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 items-center gap-2">
            <button
              onClick={() => setSelectedId(c.id)}
              aria-expanded={selectedId === c.id}
              title={c.name}
              className="truncate text-left text-sm font-medium outline-none after:absolute after:inset-0 focus-visible:after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset"
            >
              {c.name}
            </button>
            <Badges connection={c} />
          </div>
          <div
            className="mt-0.5 truncate font-mono text-xs text-muted-foreground"
            title={c.host + ' · ' + c.database}
          >
            {c.host}
          </div>
        </div>
        {!(grouped && !byType) && (
          <span className="hidden w-36 items-center gap-1.5 text-xs text-muted-foreground sm:flex">
            <Icon name="server-stack-01" size={14} className={cn('shrink-0', c.environment.text)} />
            <span className="truncate">{c.environment.name}</span>
          </span>
        )}
        <div className="relative z-10 flex shrink-0 items-center justify-end gap-1">
          <Button
            variant="ghost"
            size="lg"
            aria-label={'Open ' + c.name + ' in SQL editor'}
            disabled={c.needsReentry}
            onClick={() => visit('SQL editor')}
          >
            <Icon name="terminal" /> <span className="hidden sm:inline">Open editor</span>
          </Button>
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button variant="ghost" size="icon-lg" aria-label={'More actions for ' + c.name} />
              }
            >
              <Icon name="more-horizontal-circle-01" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-44">
              <DropdownMenuItem onClick={() => setSelectedId(c.id)}>View details</DropdownMenuItem>
              {manage && (
                <>
                  <DropdownMenuItem onClick={() => visit('Edit ' + c.name)}>
                    Edit connection
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem variant="destructive" onClick={() => visit('Delete ' + c.name)}>
                    Delete connection
                  </DropdownMenuItem>
                </>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </li>
    )
  }

  return (
    <div className="relative flex min-h-0 flex-1">
      <div className="list-page min-w-0 flex-1 overflow-auto">
        <div className="list-body mx-auto max-w-5xl px-5 py-7 sm:px-7">
          <div className="flex flex-wrap items-end gap-4">
            <div className="min-w-56 flex-1">
              <h1 className="font-heading text-2xl font-semibold tracking-tight">Connections</h1>
              <p className="mt-1 text-sm text-muted-foreground">
                Databases people can reach from {workspace.name}.
              </p>
            </div>
            {manage && state !== 'Empty' && (
              <Button size="lg" onClick={() => visit('Add connection')}>
                <Icon name="plus-sign" /> Add connection
              </Button>
            )}
          </div>
          {state === 'Loading' && <ListLoading label="connections" />}
          {state === 'Error' && <ListError message="Connections didn’t load" />}
          {state === 'Empty' && (
            <div className="mt-6 rounded-xl border px-5 py-12 text-center">
              <h2 className="font-heading text-lg font-semibold">Connect your first database</h2>
              <p className="mx-auto mt-1 max-w-sm text-sm text-muted-foreground">
                Once it’s connected, people with access can browse its tables and run SQL.
              </p>
              <div className="mx-auto mt-6 grid max-w-md grid-cols-2 gap-2 sm:grid-cols-4">
                {['postgres', 'mysql', 'sqlserver', 'sqlite'].map((driver) => (
                  <button
                    key={driver}
                    onClick={() => visit('Add connection')}
                    className="grid justify-items-center gap-2 rounded-lg border p-3 text-xs hover:bg-muted/50 focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <DriverBadge driver={driver} size="sm" />
                    {engineLabel(driver)}
                  </button>
                ))}
              </div>
              <Button
                variant="ghost"
                size="lg"
                className="mt-3"
                onClick={() => visit('Add connection')}
              >
                See all databases
              </Button>
            </div>
          )}
          {ready && (
            <div className="mt-6 flex flex-wrap items-center gap-2">
              <SearchInput
                className="w-full sm:w-60"
                value={search}
                onValueChange={setSearch}
                onClear={() => setSearch('')}
                placeholder="Search names, hosts, databases"
              />
              <Filter
                label="Environment"
                value={environment}
                options={[...new Set(connections.map((c) => c.environment.name))].sort()}
                onChange={setEnvironment}
              />
              <Filter
                label="Type"
                value={type}
                options={[...new Set(connections.map((c) => engineLabel(c.driver)))].sort()}
                onChange={setType}
              />
              <Filter label="Status" value={status} options={statuses} onChange={setStatus} />
              <GroupBy
                value={groupBy}
                options={['Environment', 'Database type']}
                onChange={setGroupBy}
              />
            </div>
          )}
          {ready && found.length === 0 && (
            <EmptyState
              icon="search-01"
              message="No connections match"
              action={
                <Button variant="outline" size="lg" onClick={clear}>
                  Clear filters
                </Button>
              }
            />
          )}
          {ready && found.length > 0 && grouped && (
            <>
              <ListCard key={filters} label="Connections">
                {groups.map(({ name, items }) => (
                  <ListGroup
                    key={name}
                    title={name}
                    count={items.length}
                    open={openAtFirst !== flipped.includes(name)}
                    onToggle={() => toggle(name)}
                    mark={
                      byType ? (
                        <DriverBadge driver={items[0].driver} size="sm" />
                      ) : (
                        <Icon
                          name="server-stack-01"
                          size={16}
                          className={cn('shrink-0', items[0].environment.text)}
                        />
                      )
                    }
                    action={
                      manage &&
                      !byType && (
                        <Button
                          variant="ghost"
                          size="icon"
                          title={'Add connection to ' + name}
                          aria-label={'Add connection to ' + name}
                          onClick={() => visit('Add connection')}
                        >
                          <Icon name="plus-sign" />
                        </Button>
                      )
                    }
                  >
                    <ul className="divide-y">{items.slice(0, shownPerGroup).map(row)}</ul>
                    {items.length > shownPerGroup && (
                      <div className="border-t p-1.5">
                        <Button
                          variant="ghost"
                          size="lg"
                          className="w-full"
                          onClick={() => (byType ? setType : setEnvironment)(name)}
                        >
                          See all {items.length} in {name}
                        </Button>
                      </div>
                    )}
                  </ListGroup>
                ))}
              </ListCard>
              <p className="mt-3 text-sm text-muted-foreground">
                {plural(found.length, 'connection')} in{' '}
                {plural(groups.length, byType ? 'database type' : 'environment')}
              </p>
            </>
          )}
          {ready && found.length > 0 && !grouped && (
            <>
              <ListCard key={filters + page} label="Connections">
                <ul className="divide-y">{rows.map(row)}</ul>
              </ListCard>
              {footer}
            </>
          )}
        </div>
      </div>
      {ready && selected && (
        <ConnectionPanel
          key={selected.id}
          connection={selected}
          workspace={workspace.name}
          context={context}
          manage={manage}
          visit={visit}
          close={() => setSelectedId(null)}
        />
      )}
    </div>
  )
}

function ConnectionPanel({
  connection: c,
  workspace,
  context,
  manage,
  visit,
  close,
}: {
  connection: SampleConnection
  workspace: string
  context: AccessContext
  manage: boolean
  visit: (page: string) => void
  close: () => void
}) {
  const at = [workspace, c.environment.name, c.name].join('/')
  const facts: [string, ReactNode][] = [
    [
      'Environment',
      <span key="env" className="flex items-center gap-2">
        <Dot className={c.environment.dot} />
        {c.environment.name}
      </span>,
    ],
    ['Database type', engineLabel(c.driver)],
    [
      'Host',
      <span key="host" className="font-mono text-xs break-all">
        {c.host}
      </span>,
    ],
    [
      'Database',
      <span key="db" className="font-mono text-xs break-all">
        {c.database}
      </span>,
    ],
    ['TLS', c.tls],
    ['SSH tunnel', c.ssh ? 'On' : 'Off'],
    ['Access mode', c.restricted ? 'Restricted' : 'Open'],
    ['Added', c.created],
  ]
  return (
    <aside
      aria-label={c.name + ' details'}
      onKeyDown={(e) => {
        if (e.key === 'Escape') close()
      }}
      className="absolute inset-y-0 right-0 z-20 w-full max-w-sm shrink-0 overflow-auto border-l bg-card shadow-xl xl:static xl:w-96 xl:shadow-none"
    >
      <div className="flex items-start gap-3 p-5 pb-4">
        <DriverBadge driver={c.driver} size="sm" className="mt-1" />
        <div className="min-w-0 flex-1">
          <h2 className="font-heading text-lg leading-tight font-semibold break-words">{c.name}</h2>
          <div className="mt-2 flex flex-wrap gap-1.5 empty:hidden">
            <Badges connection={c} />
          </div>
        </div>
        <Button autoFocus variant="ghost" size="icon-lg" aria-label="Close details" onClick={close}>
          <Icon name="cancel-01" />
        </Button>
      </div>
      <div className="flex gap-2 px-5">
        {c.needsReentry ? (
          manage ? (
            <Button size="lg" className="flex-1" onClick={() => visit('Edit ' + c.name)}>
              Re-enter settings
            </Button>
          ) : (
            <p className="text-xs text-muted-foreground">
              This connection can’t be used until someone who can edit it re-enters its settings.
            </p>
          )
        ) : (
          <Button size="lg" className="flex-1" onClick={() => visit('SQL editor')}>
            <Icon name="terminal" /> Open SQL editor
          </Button>
        )}
        {manage && !c.needsReentry && (
          <Button size="lg" variant="outline" onClick={() => visit('Edit ' + c.name)}>
            Edit
          </Button>
        )}
      </div>
      <Tabs defaultValue="details" className="mt-4 gap-0">
        <TabsList variant="line" className="mx-3">
          <TabsTrigger value="details">Details</TabsTrigger>
          <TabsTrigger value="access">Access</TabsTrigger>
        </TabsList>
        <TabsContent value="details" className="border-t p-5">
          <dl className="grid grid-cols-[7rem_1fr] gap-y-3.5 text-sm">
            {facts.map(([label, value]) => (
              <div key={label} className="contents">
                <dt className="text-muted-foreground">{label}</dt>
                <dd className="min-w-0">{value}</dd>
              </div>
            ))}
          </dl>
        </TabsContent>
        <TabsContent value="access" className="border-t p-5">
          {!manage ? (
            <p className="text-sm text-muted-foreground">
              You don’t have permission to see role assignments here. Ask a workspace admin.
            </p>
          ) : (
            <>
              <div className="mb-5 flex items-center justify-between gap-3">
                <p className="text-sm text-muted-foreground">
                  Who can use this, and where it comes from.
                </p>
                <Button size="lg" variant="outline" onClick={() => context.assign({ at })}>
                  Assign role
                </Button>
              </div>
              <PlaceAccess at={at} context={context} />
            </>
          )}
        </TabsContent>
      </Tabs>
    </aside>
  )
}
