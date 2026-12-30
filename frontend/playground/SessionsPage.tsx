import { Fragment, useEffect, useMemo, useState, type ReactNode } from 'react'
import { EmptyState } from '#/components/EmptyState'
import { DriverBadge } from '#/components/ide/DriverBadge'
import { findFrontendEngine } from '#/components/ide/engines/registry'
import { SearchInput } from '#/components/SearchInput'
import { Button } from '#/components/ui/button'
import { Icon } from '#/lib/icons'
import { cn } from '#/lib/utils'
import { SubjectMark, type AccessContext } from './AccessParts'
import type { PageState } from './ConnectionsPage'
import { everyoneIn } from './accessData'
import { Filter, GroupBy, ListCard, Segments, usePages } from './ListParts'
import { ListError, ListLoading } from './PageStates'
import { sampleConnections, type SampleConnection, type SampleWorkspace } from './sampleData'
import { ConfirmRemoval, SidePanel } from './SidePanel'

/** The signed-in person in the sample. */
const me = 'maya'
const minute = 60

type Activity = 'running' | 'uncommitted' | 'idle'
const activityNames: Record<Activity, string> = {
  running: 'Running a query',
  uncommitted: 'Uncommitted changes',
  idle: 'Idle',
}

/** Tabs above the list. */
type Show = 'all' | 'attention' | Activity
const activityOrder: Activity[] = ['uncommitted', 'running', 'idle']
const showNames: Record<Show, string> = {
  all: 'All',
  attention: 'Needs attention',
  running: 'Running',
  uncommitted: 'Uncommitted',
  idle: 'Idle',
}

type Session = {
  id: number
  who: string
  connection: SampleConnection
  activity: Activity
  /** Seconds in this activity, and since the session opened, when the page loaded. */
  since: number
  opened: number
  tunnelDown?: boolean
}

// Who, which sample connection, what it is doing, for how long, and how long it has been open.
const seeds: [
  who: string,
  connection: number,
  activity: Activity,
  since: number,
  opened: number,
][] = [
  ['leo', 3, 'uncommitted', 26 * minute, 71 * minute],
  ['aiko', 6, 'running', 14 * minute + 8, 32 * minute],
  ['priya', 0, 'running', 6, 48 * minute],
  ['maya', 0, 'uncommitted', 2 * minute, 19 * minute],
  ['maya', 2, 'idle', 11 * minute, 19 * minute],
  ['nora', 1, 'idle', 4 * minute, 9 * minute],
  ['sam', 7, 'idle', 17 * minute, 55 * minute],
]

/** Sessions of other members, for a workspace that has grown. Most are idle, as in practice. */
function moreSessions(connections: SampleConnection[], members: string[]): Session[] {
  const usable = connections.filter((c) => !c.needsReentry)
  const taken = new Set<string>()
  return Array.from({ length: 190 }, (_, i): Session => {
    const connection = usable[(i * 7) % Math.min(usable.length, 90)]
    const activity: Activity = i % 9 === 0 ? 'uncommitted' : i % 4 === 1 ? 'running' : 'idle'
    const late = activity === 'uncommitted' ? i % 54 === 0 : i % 40 === 1
    const since = late
      ? (12 + (i % 37)) * minute
      : activity === 'idle'
        ? (i * 47) % (25 * minute)
        : (i * 31) % (activity === 'running' ? 90 : 9 * minute)
    return {
      id: seeds.length + i,
      who: members[(i * 13) % members.length],
      connection,
      activity,
      since,
      opened: since + ((i * 97) % (2 * 60 * minute)),
      tunnelDown: connection.ssh && activity === 'idle' && i % 10 === 3,
    }
  }).filter((session) => {
    // One person has at most one session on a connection.
    const key = session.who + '/' + session.connection.id
    if (taken.has(key)) return false
    taken.add(key)
    return true
  })
}

/** Long enough that someone else may be waiting on it. */
function needsAttention(session: Session, elapsed: number) {
  return session.activity !== 'idle' && session.since + elapsed >= 10 * minute
}

function duration(seconds: number) {
  if (seconds < minute) return seconds + ' sec'
  const minutes = Math.floor(seconds / minute)
  if (minutes < 60) return minutes + ' min'
  return Math.floor(minutes / 60) + ' hr ' + (minutes % 60) + ' min'
}

function useElapsed() {
  const [elapsed, setElapsed] = useState(0)
  useEffect(() => {
    const start = Date.now()
    const timer = setInterval(() => setElapsed(Math.floor((Date.now() - start) / 1000)), 1000)
    return () => clearInterval(timer)
  }, [])
  return elapsed
}

export function SessionsPage({
  workspace,
  context,
  state,
}: {
  workspace: SampleWorkspace
  context: AccessContext
  state: PageState
}) {
  const connections = sampleConnections(workspace)
  const [sessions, setSessions] = useState<Session[]>(() => [
    ...seeds.flatMap(([who, index, activity, since, opened], id) => {
      const connection = connections[index]
      return connection && !connection.needsReentry
        ? [
            {
              id,
              who,
              connection,
              activity,
              since,
              opened,
              tunnelDown: connection.ssh && who === 'nora',
            },
          ]
        : []
    }),
    ...(workspace.base
      ? moreSessions(
          connections,
          everyoneIn(workspace.name, context.state).members?.filter(
            (id) => !seeds.some(([who]) => who === id),
          ) ?? [],
        )
      : []),
  ])
  const [search, setSearch] = useState('')
  const [environment, setEnvironment] = useState('Any')
  const [show, setShow] = useState<Show>('all')
  const [database, setDatabase] = useState('Any')
  const [groupBy, setGroupBy] = useState('Nothing')
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const elapsed = useElapsed()
  const ownOnly = state === 'View only'
  const ready = state === 'Ready' || ownOnly
  const people = useMemo(
    () => new Map(context.state.people.map((p) => [p.id, p])),
    [context.state.people],
  )
  const personOf = (id: string) => people.get(id)
  const allowed =
    state === 'Empty' ? [] : sessions.filter((s) => people.has(s.who) && (!ownOnly || s.who === me))
  const query = search.trim().toLowerCase()
  const groupOf = (s: Session) =>
    groupBy === 'Person'
      ? (personOf(s.who)?.name ?? '')
      : groupBy === 'Connection'
        ? s.connection.name + ' · ' + s.connection.environment.name
        : ''
  const inShow = (s: Session, which: Show) =>
    which === 'all' || (which === 'attention' ? needsAttention(s, elapsed) : s.activity === which)
  const narrowed = allowed.filter(
    (s) =>
      (personOf(s.who)?.name + ' ' + personOf(s.who)?.detail + ' ' + s.connection.name)
        .toLowerCase()
        .includes(query) &&
      (environment === 'Any' || s.connection.environment.name === environment) &&
      (database === 'Any' || s.connection.name === database),
  )
  // Ordered by how things were when the page loaded, so that rows don’t move under the pointer as time passes.
  const found = narrowed
    .filter((s) => inShow(s, show))
    .sort(
      (a, b) =>
        groupOf(a).localeCompare(groupOf(b)) ||
        Number(needsAttention(b, 0)) - Number(needsAttention(a, 0)) ||
        activityOrder.indexOf(a.activity) - activityOrder.indexOf(b.activity) ||
        b.since - a.since,
    )
  const { page, rows, footer } = usePages(
    found,
    'sessions',
    [query, environment, database, show, groupBy].join('|'),
  )
  const selected = ready ? allowed.find((s) => s.id === selectedId) : undefined
  const end = (id: number) => {
    setSessions((all) => all.filter((s) => s.id !== id))
    if (selectedId === id) setSelectedId(null)
  }
  const stop = (id: number) =>
    setSessions((all) =>
      all.map((s) => (s.id === id ? { ...s, activity: 'idle', since: -elapsed } : s)),
    )

  return (
    <div className="relative flex min-h-0 flex-1">
      <div className="list-page min-w-0 flex-1 overflow-auto">
        <div className="list-body mx-auto max-w-5xl px-5 py-7 sm:px-7">
          <h1 className="font-heading text-2xl font-semibold tracking-tight">Database sessions</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            {ownOnly
              ? 'Your open connections to databases in ' + workspace.name + '.'
              : 'Who is connected to a database in ' + workspace.name + ' right now.'}
          </p>
          {state === 'Loading' && <ListLoading label="database sessions" />}
          {state === 'Error' && <ListError message="Database sessions didn’t load" />}
          {(ready || state === 'Empty') && allowed.length === 0 && (
            <EmptyState
              icon="monitor"
              message={ownOnly ? 'You have no open sessions' : 'Nobody is connected right now'}
              description="A session opens when someone connects in the SQL editor, and closes when they disconnect or leave it idle."
            />
          )}
          {ready && allowed.length > 0 && (
            <>
              <div className="mt-6">
                <Segments
                  label="Show"
                  value={show}
                  onChange={setShow}
                  options={(['all', 'attention', ...activityOrder] as const).map((id) => ({
                    id,
                    text: showNames[id],
                    count: narrowed.filter((s) => inShow(s, id)).length,
                  }))}
                />
              </div>
              <div className="mt-4 flex flex-wrap items-center gap-2">
                <SearchInput
                  className="w-full sm:w-60"
                  value={search}
                  onValueChange={setSearch}
                  onClear={() => setSearch('')}
                  placeholder={ownOnly ? 'Search connections' : 'Search people and connections'}
                />
                <Filter
                  label="Environment"
                  value={environment}
                  options={[...new Set(allowed.map((s) => s.connection.environment.name))].sort()}
                  onChange={setEnvironment}
                />
                <Filter
                  label="Connection"
                  value={database}
                  options={[...new Set(allowed.map((s) => s.connection.name))].sort()}
                  onChange={setDatabase}
                />
                <GroupBy
                  value={groupBy}
                  options={ownOnly ? ['Connection'] : ['Person', 'Connection']}
                  onChange={setGroupBy}
                />
              </div>
              {rows.length === 0 && (
                <EmptyState
                  icon="search-01"
                  message={
                    show === 'attention' && query === ''
                      ? 'Nothing needs attention'
                      : 'No sessions match'
                  }
                  description={
                    show === 'attention'
                      ? 'Queries and uncommitted changes show up here after 10 minutes.'
                      : undefined
                  }
                  action={
                    <Button
                      variant="outline"
                      size="lg"
                      onClick={() => {
                        setSearch('')
                        setEnvironment('Any')
                        setDatabase('Any')
                        setShow('all')
                      }}
                    >
                      Show all sessions
                    </Button>
                  }
                />
              )}
              {rows.length > 0 && (
                <ListCard key={page} label="Database sessions">
                  <ul className="divide-y">
                    {rows.map((s, i) => {
                      const person = personOf(s.who)
                      const heading = groupOf(s)
                      return (
                        person && (
                          <Fragment key={s.id}>
                            {heading && (i === 0 || groupOf(rows[i - 1]) !== heading) && (
                              <li className="bg-muted/50 px-4 py-1.5 text-xs font-medium">
                                {heading}
                              </li>
                            )}
                            <li
                              className={cn(
                                'relative flex flex-wrap items-center gap-x-4 gap-y-2 py-3 pr-2 pl-4 hover:bg-muted/40',
                                selectedId === s.id && 'bg-muted/60',
                              )}
                            >
                              <div className="flex min-w-44 flex-1 items-center gap-3">
                                <SubjectMark subject={person} size={32} />
                                <button
                                  aria-expanded={selectedId === s.id}
                                  aria-label={person.name + ' on ' + s.connection.name}
                                  onClick={() => setSelectedId(s.id)}
                                  className="truncate text-left text-sm font-medium outline-none after:absolute after:inset-0 focus-visible:after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset"
                                >
                                  {person.name}
                                  {s.who === me && (
                                    <span className="font-normal text-muted-foreground">
                                      {' '}
                                      (you)
                                    </span>
                                  )}
                                </button>
                              </div>
                              <div className="flex w-52 min-w-0 items-center gap-2.5">
                                <DriverBadge driver={s.connection.driver} size="sm" />
                                <div className="min-w-0">
                                  <div className="truncate text-sm">{s.connection.name}</div>
                                  <div className="flex items-center gap-1 text-xs text-muted-foreground">
                                    <Icon
                                      name="server-stack-01"
                                      size={12}
                                      className={s.connection.environment.text}
                                    />{' '}
                                    {s.connection.environment.name}
                                  </div>
                                </div>
                              </div>
                              <ActivityText session={s} elapsed={elapsed} />
                              <div className="relative z-10">
                                <EndSession
                                  session={s}
                                  name={person.name}
                                  end={() => end(s.id)}
                                  quiet
                                />
                              </div>
                            </li>
                          </Fragment>
                        )
                      )
                    })}
                  </ul>
                </ListCard>
              )}
              {footer}
            </>
          )}
        </div>
      </div>
      {selected && (
        <SessionPanel
          key={selected.id}
          session={selected}
          elapsed={elapsed}
          context={context}
          close={() => setSelectedId(null)}
          end={() => end(selected.id)}
          stop={() => stop(selected.id)}
        />
      )}
    </div>
  )
}

function ActivityText({ session, elapsed }: { session: Session; elapsed: number }) {
  const late = needsAttention(session, elapsed)
  return (
    <div className="w-44 text-xs text-muted-foreground">
      <div
        className={cn(
          'flex items-center gap-1.5',
          session.activity !== 'idle' && 'text-foreground',
          late && 'font-medium text-amber-700 dark:text-amber-300',
        )}
      >
        {late && <Icon name="alert-triangle" size={13} className="shrink-0" />}
        {activityNames[session.activity]}
      </div>
      <div className="mt-0.5 tabular-nums">
        for {duration(session.since + elapsed)}
        {session.tunnelDown && ' · SSH tunnel down'}
      </div>
    </div>
  )
}

function EndSession({
  session,
  name,
  end,
  quiet,
}: {
  session: Session
  name: string
  end: () => void
  quiet?: boolean
}) {
  const mine = session.who === me
  return (
    <ConfirmRemoval
      label="End session"
      quiet={quiet}
      title={
        mine
          ? 'End your session on ' + session.connection.name + '?'
          : 'End ' + name + '’s session on ' + session.connection.name + '?'
      }
      onConfirm={end}
    >
      {session.activity === 'uncommitted' &&
        'Uncommitted changes are rolled back and can’t be recovered. '}
      {session.activity === 'running' && 'The running query stops. '}
      {mine
        ? 'You can connect again at any time.'
        : 'They stay signed in and can connect again. To keep them out, change their role.'}
    </ConfirmRemoval>
  )
}

function SessionPanel({
  session,
  elapsed,
  context,
  close,
  end,
  stop,
}: {
  session: Session
  elapsed: number
  context: AccessContext
  close: () => void
  end: () => void
  stop: () => void
}) {
  const person = context.state.people.find((p) => p.id === session.who)
  if (!person) return null
  const { connection } = session
  const facts: [string, ReactNode][] = [
    [
      'Connection',
      <span key="c" className="flex items-center gap-2">
        <DriverBadge driver={connection.driver} size="sm" />
        {connection.name}
      </span>,
    ],
    ['Database type', findFrontendEngine(connection.driver)?.label ?? connection.driver],
    [
      'Environment',
      <span key="e" className="flex items-center gap-2">
        <Icon name="server-stack-01" size={16} className={connection.environment.text} />
        {connection.environment.name}
      </span>,
    ],
    ['Commit mode', session.activity === 'uncommitted' ? 'Manual commit' : 'Auto-commit'],
    ['SSH tunnel', connection.ssh ? (session.tunnelDown ? 'Down' : 'Connected') : 'Not used'],
    ['Open for', duration(session.opened + elapsed)],
  ]
  return (
    <SidePanel
      title={person.name}
      subtitle={person.detail}
      mark={<SubjectMark subject={person} size={40} />}
      close={close}
    >
      <div
        className={cn(
          'rounded-xl bg-muted p-3 text-sm',
          needsAttention(session, elapsed) && 'bg-amber-500/10',
        )}
      >
        <p className="font-medium">
          {activityNames[session.activity]} for {duration(session.since + elapsed)}
        </p>
        <p className="mt-0.5 text-muted-foreground">
          {session.activity === 'uncommitted'
            ? 'Rows they changed may stay locked for other people until they commit or roll back.'
            : session.activity === 'running'
              ? 'The query text is private to the person running it.'
              : 'Nothing is running. Idle sessions close on their own.'}
        </p>
        {session.activity === 'running' && (
          <Button size="lg" variant="outline" className="mt-3 bg-background" onClick={stop}>
            Stop query
          </Button>
        )}
      </div>
      {session.tunnelDown && (
        <p className="text-sm text-amber-700 dark:text-amber-300">
          The SSH tunnel has dropped. They need to reconnect before running anything else.
        </p>
      )}
      <dl className="grid grid-cols-[7rem_1fr] gap-y-3 text-sm">
        {facts.map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="min-w-0">{value}</dd>
          </div>
        ))}
      </dl>
      <div className="border-t pt-5">
        <EndSession session={session} name={person.name} end={end} />
      </div>
    </SidePanel>
  )
}
