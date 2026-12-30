import { Fragment, useState } from 'react'
import { EmptyState } from '#/components/EmptyState'
import { SearchInput } from '#/components/SearchInput'
import { Button } from '#/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '#/components/ui/dialog'
import { Icon } from '#/lib/icons'
import { cn } from '#/lib/utils'
import {
  assignmentsFor,
  capabilitiesOf,
  connectionAt,
  connectionCount,
  covers,
  everyWorkspace,
  reachesEveryWorkspace,
  findRole,
  levelOf,
  placeName,
  placesIn,
  subjects,
  type Assignment,
  type Path,
  type Subject,
} from './accessData'
import {
  AssignmentActions,
  AssignmentList,
  PlaceAccess,
  SubjectMark,
  type AccessContext,
} from './AccessParts'
import {
  DirectoryNotice,
  Filter,
  GroupBy,
  ListCard,
  Segments,
  SubjectPicker,
  usePages,
} from './ListParts'
import type { PageFilter } from './navigation'
import { expand, isAboutConnections, permissions } from './permissions'
import { PermissionList } from './PermissionParts'
import { placeInWords, placeKind, PlaceMark, PlacePicker } from './ResourceParts'
import { PanelSection, SidePanel } from './SidePanel'

/** The columns that open details. */
type Column = 'who' | 'role' | 'where'
type Row = { a: Assignment; subject: Subject; inside?: Subject }

/** The kinds of place in the Where column, in the order the filter lists them. */
const places = {
  Organization: 'Organization',
  All: 'All workspaces',
  Workspace: 'This workspace',
  Environment: 'Environments',
  Connection: 'Connections',
} as const

function placeType(at: Path) {
  return places[at === everyWorkspace ? 'All' : levelOf(at)]
}

const audiences = { person: 'People', team: 'Teams', everyone: 'Everyone' } as const

export function RoleAssignmentsPage({
  context,
  scope,
  filter,
}: {
  context: AccessContext
  scope: Path
  filter?: PageFilter
}) {
  const { org, state } = context
  const [source, setSource] = useState<'here' | 'organization'>(
    scope && (filter?.at === everyWorkspace || filter?.at === '') ? 'organization' : 'here',
  )
  const [search, setSearch] = useState('')
  const [roleName, setRoleName] = useState(filter?.role ?? 'Any')
  const [allows, setAllows] = useState('Any')
  const [kind, setKind] = useState('Any')
  const [audience, setAudience] = useState('Any')
  const [at, setAt] = useState<Path | null>(filter?.at || null)
  const [groupBy, setGroupBy] = useState('Nothing')
  const [open, setOpen] = useState<{ id: number; show: Column } | null>(null)
  const [checking, setChecking] = useState(false)
  const byId = new Map(subjects(org.name, state).map((s) => [s.id, s]))
  const query = search.trim().toLowerCase()
  const matching =
    query.length < 2 ? [] : state.people.filter((p) => p.name.toLowerCase().includes(query))
  const everywhere = state.assignments.filter(reachesEveryWorkspace)
  const own = scope
    ? state.assignments.filter((a) => covers(scope, a.at))
    : state.assignments.filter((a) => a.at === '' || a.at === everyWorkspace)
  const pool = source === 'here' ? own : everywhere
  const groupKeys: Record<string, (row: Row) => string> = {
    Nothing: () => '',
    Who: (row) => row.subject.name,
    Role: (row) => row.a.role,
    Where: (row) => placeName(row.a.at, org.name) + ' · ' + placeKind(row.a.at, org),
  }
  const groupOf = groupKeys[groupBy]

  const found = pool
    .flatMap((a): Row[] => {
      const subject = byId.get(a.who)
      if (!subject) return []
      const inside =
        subject.kind === 'person'
          ? undefined
          : matching.find((p) => subject.members?.includes(p.id))
      const text = [subject.name, subject.detail, a.role, placeName(a.at, org.name)]
        .join(' ')
        .toLowerCase()
      if (query && !inside && !text.includes(query)) return []
      if (audience !== 'Any' && audiences[subject.kind] !== audience) return []
      if (roleName !== 'Any' && a.role !== roleName) return []
      if (allows !== 'Any' && !expand(findRole(state, a.role, a.at)?.permissions ?? []).has(allows))
        return []
      if (at !== null && a.at !== at) return []
      if (kind !== 'Any' && placeType(a.at) !== kind) return []
      return [{ a, subject, inside }]
    })
    .sort(
      (x, y) =>
        groupOf(x).localeCompare(groupOf(y)) ||
        Number(y.subject.kind === 'everyone') - Number(x.subject.kind === 'everyone') ||
        x.subject.name.localeCompare(y.subject.name) ||
        x.a.at.localeCompare(y.a.at),
    )
  const { page, rows, footer } = usePages(
    found,
    'role assignments',
    [source, query, audience, roleName, allows, kind, at, groupBy].join('|'),
  )
  const opened = pool.find((a) => a.id === open?.id)
  const openedSubject = opened && byId.get(opened.who)

  return (
    <div className="relative flex min-h-0 flex-1">
      <div className="list-page min-w-0 flex-1 overflow-auto">
        <div className="list-body mx-auto max-w-5xl px-5 py-7 sm:px-7">
          <div className="flex flex-wrap items-end gap-3">
            <div className="min-w-56 flex-1">
              <h1 className="font-heading text-2xl font-semibold tracking-tight">
                Role assignments
              </h1>
              <p className="mt-1 text-sm text-muted-foreground">
                {scope
                  ? 'Who has which role in ' + scope + ', and where.'
                  : 'Who runs ' +
                    org.name +
                    ', and who has a role in all of its workspaces. For one workspace, open that workspace.'}
              </p>
            </div>
            <Button size="lg" variant="outline" onClick={() => setChecking(true)}>
              Check someone
            </Button>
            <Button size="lg" onClick={() => context.assign({})}>
              <Icon name="plus-sign" /> Assign role
            </Button>
          </div>
          <DirectoryNotice context={context} />
          {scope && (
            <div className="mt-6">
              <Segments
                label="Show"
                value={source}
                onChange={(next) => {
                  setSource(next)
                  setRoleName('Any')
                  setOpen(null)
                }}
                options={[
                  { id: 'here', text: 'In ' + scope, count: own.length },
                  {
                    id: 'organization',
                    text: 'From the organization',
                    count: everywhere.length,
                  },
                ]}
              />
            </div>
          )}
          <div className={cn('flex flex-wrap items-center gap-2', scope ? 'mt-4' : 'mt-6')}>
            <SearchInput
              className="w-full sm:w-60"
              value={search}
              onValueChange={setSearch}
              onClear={() => setSearch('')}
              placeholder="Search people, teams, roles"
            />
            <Filter
              label="Assigned to"
              value={audience}
              options={Object.values(audiences)}
              onChange={setAudience}
            />
            <Filter
              label="Role"
              value={roleName}
              options={[...new Set(pool.map((a) => a.role))].sort()}
              onChange={setRoleName}
            />
            <Filter
              label="Allows"
              value={allows}
              options={permissions.map((p) => p.key)}
              onChange={setAllows}
            />
            {at === null ? (
              <Filter
                label="Where"
                value={kind}
                options={Object.values(places).filter((name) =>
                  pool.some((a) => placeType(a.at) === name),
                )}
                onChange={setKind}
              />
            ) : (
              <Button
                variant="secondary"
                onClick={() => setAt(null)}
                aria-label={'Stop showing only ' + placeName(at, org.name)}
              >
                <PlaceMark path={at} org={org} size={13} /> {placeName(at, org.name)}{' '}
                <Icon name="cancel-01" />
              </Button>
            )}
            <GroupBy value={groupBy} options={['Who', 'Role', 'Where']} onChange={setGroupBy} />
          </div>
          {rows.length === 0 ? (
            <EmptyState
              icon="search-01"
              message="No role assignments match"
              action={
                <Button
                  size="lg"
                  variant="outline"
                  onClick={() => {
                    setSearch('')
                    setAudience('Any')
                    setRoleName('Any')
                    setAllows('Any')
                    setKind('Any')
                    setAt(null)
                  }}
                >
                  Clear filters
                </Button>
              }
            />
          ) : (
            <ListCard
              key={source + page}
              label="Role assignments"
              head={
                <>
                  <span className="flex-1">Who</span>
                  <span className="hidden w-36 md:block">Role</span>
                  <span className="hidden w-44 md:block">Where</span>
                  {!opened && <span className="hidden w-20 lg:block">Ends</span>}
                  {source === 'here' && <span className="w-16" />}
                </>
              }
            >
              <ul className="divide-y">
                {rows.map((row, i) => {
                  const { a, subject, inside } = row
                  const heading = groupOf(row)
                  const cell = (show: Column, text: string, hint: string) => (
                    <button
                      aria-expanded={open?.id === a.id && open.show === show}
                      title={hint}
                      onClick={() => setOpen({ id: a.id, show })}
                      className={cn(
                        'block max-w-full truncate rounded-sm text-left text-sm underline decoration-border underline-offset-4 hover:decoration-foreground focus-visible:outline-2 focus-visible:outline-ring aria-expanded:decoration-primary',
                        show === 'who' && 'font-medium',
                      )}
                    >
                      {text}
                    </button>
                  )
                  const roleButton = cell('role', a.role, 'See what this role allows')
                  const whereButton = cell(
                    'where',
                    a.at === ''
                      ? 'Organization'
                      : a.at === scope
                        ? 'This workspace'
                        : placeName(a.at, org.name),
                    'See who can use this',
                  )
                  return (
                    <Fragment key={a.id}>
                      {heading && (i === 0 || groupOf(rows[i - 1]) !== heading) && (
                        <li className="bg-muted/50 px-4 py-1.5 text-xs font-medium">{heading}</li>
                      )}
                      <li
                        className={cn(
                          'flex min-h-14 items-center gap-4 px-4 py-2',
                          opened === a && 'bg-muted/60',
                        )}
                      >
                        <div className="flex min-w-0 flex-1 items-center gap-3">
                          <SubjectMark subject={subject} size={32} />
                          <div className="min-w-0">
                            {cell('who', subject.name, 'See their teams and roles')}
                            <div className="truncate text-xs text-muted-foreground">
                              {inside ? 'Includes ' + inside.name : subject.detail}
                            </div>
                            <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs md:hidden">
                              {roleButton}
                              {(a.at !== scope || !scope) && (
                                <span className="flex items-center gap-1.5 text-muted-foreground">
                                  <PlaceMark path={a.at} org={org} size={13} />
                                  {whereButton}
                                </span>
                              )}
                              {a.ends && (
                                <span className="text-amber-700 dark:text-amber-300">
                                  Ends in {a.ends}
                                </span>
                              )}
                            </div>
                          </div>
                        </div>
                        <div className="hidden w-36 md:block">{roleButton}</div>
                        <div className="hidden w-44 min-w-0 items-center gap-2.5 md:flex">
                          <PlaceMark path={a.at} org={org} size={16} />
                          <div className="min-w-0">
                            {whereButton}
                            {(a.at !== scope || !scope) && (
                              <div
                                className="truncate text-xs text-muted-foreground"
                                title={placeKind(a.at, org)}
                              >
                                {a.at === ''
                                  ? reachesEveryWorkspace(a)
                                    ? 'And every workspace'
                                    : 'No access to data'
                                  : a.at === everyWorkspace
                                    ? 'Including new ones'
                                    : levelOf(a.at) === 'Environment'
                                      ? 'Environment'
                                      : 'Connection in ' + a.at.split('/')[1]}
                              </div>
                            )}
                          </div>
                        </div>

                        {!opened && (
                          <div className="hidden w-20 text-xs text-muted-foreground lg:block">
                            {a.ends ? (
                              <span className="text-amber-700 dark:text-amber-300">
                                In {a.ends}
                              </span>
                            ) : (
                              'Never'
                            )}
                          </div>
                        )}
                        {source === 'here' && (
                          <div className="flex w-16 justify-end">
                            <AssignmentActions
                              assignment={a}
                              name={subject.name}
                              context={context}
                            />
                          </div>
                        )}
                      </li>
                    </Fragment>
                  )
                })}
              </ul>
            </ListCard>
          )}
          {footer}
        </div>
      </div>
      {opened && open?.show === 'role' && (
        <RoleDetails
          key={opened.id}
          assignment={opened}
          context={context}
          close={() => setOpen(null)}
        />
      )}
      {openedSubject && open?.show === 'who' && (
        <WhoDetails
          key={openedSubject.id}
          subject={openedSubject}
          scope={scope}
          context={context}
          close={() => setOpen(null)}
        />
      )}
      {opened && open?.show === 'where' && (
        <WhereDetails
          key={opened.at}
          at={opened.at}
          context={context}
          close={() => setOpen(null)}
        />
      )}
      {checking && (
        <CheckSomeone context={context} scope={scope} close={() => setChecking(false)} />
      )}
    </div>
  )
}

function RoleDetails({
  assignment,
  context,
  close,
}: {
  assignment: Assignment
  context: AccessContext
  close: () => void
}) {
  const role = findRole(context.state, assignment.role, assignment.at)
  const keys = role?.permissions ?? []
  return (
    <SidePanel
      title={assignment.role}
      subtitle={assignment.at === '' ? 'Organization role' : 'Workspace role'}
      close={close}
      mark={<Icon name="shield-user" size={24} className="mt-0.5 shrink-0 text-muted-foreground" />}
    >
      <p className={cn('text-sm', !role?.description && 'text-muted-foreground')}>
        {role?.description ?? 'This role has no description.'}
      </p>
      <PanelSection title={keys.length + (keys.length === 1 ? ' permission' : ' permissions')}>
        <PermissionList keys={keys} />
      </PanelSection>
      <Button
        size="lg"
        variant="outline"
        onClick={() =>
          context.go(
            'Roles',
            { filter: { role: assignment.role } },
            assignment.at === '' || assignment.at === everyWorkspace,
          )
        }
      >
        Open in Roles
      </Button>
    </SidePanel>
  )
}

const peopleShown = 5

function WhoDetails({
  subject,
  scope,
  context,
  close,
}: {
  subject: Subject
  scope: string
  context: AccessContext
  close: () => void
}) {
  const { state } = context
  const teams = state.teams.filter((t) => t.members?.includes(subject.id))
  const inside = new Set(subject.members)
  const people = subject.kind === 'team' ? state.people.filter((p) => inside.has(p.id)) : []
  const page = subject.kind === 'person' ? 'Members' : 'Teams'
  return (
    <SidePanel
      title={subject.name}
      subtitle={subject.detail}
      mark={<SubjectMark subject={subject} size={40} />}
      close={close}
    >
      {subject.kind === 'everyone' && (
        <p className="text-sm text-muted-foreground">
          Includes people who join later, and stops applying to anyone who leaves.
        </p>
      )}
      {subject.kind === 'person' && (
        <PanelSection title="Teams">
          <p className={cn('text-sm', teams.length === 0 && 'text-muted-foreground')}>
            {teams.map((t) => t.name).join(', ') || 'Not in any team.'}
          </p>
        </PanelSection>
      )}
      {subject.kind === 'team' && (
        <PanelSection title="People">
          <ul className="divide-y">
            {people.slice(0, peopleShown).map((p) => (
              <li key={p.id} className="flex items-center gap-3 py-1.5 text-sm">
                <SubjectMark subject={p} size={26} />
                <span className="truncate">{p.name}</span>
              </li>
            ))}
          </ul>
          {people.length === 0 && <p className="text-sm text-muted-foreground">Nobody yet.</p>}
          {people.length > peopleShown && (
            <p className="mt-1 text-xs text-muted-foreground">
              And {people.length - peopleShown} more
            </p>
          )}
        </PanelSection>
      )}
      <PanelSection
        title={scope ? 'Roles in ' + scope + ' and the organization' : 'All role assignments'}
      >
        <AssignmentList who={subject.id} context={context} within={scope} />
      </PanelSection>
      <div className="grid gap-2">
        <Button size="lg" variant="outline" onClick={() => context.assign({ who: subject.id })}>
          Assign another role
        </Button>
        {subject.kind !== 'everyone' && (
          <Button
            size="lg"
            variant="outline"
            onClick={() => context.go(page, { filter: { who: subject.id } }, true)}
          >
            Open in {page}
          </Button>
        )}
      </div>
    </SidePanel>
  )
}

function WhereDetails({
  at,
  context,
  close,
}: {
  at: Path
  context: AccessContext
  close: () => void
}) {
  const { org } = context
  const level = levelOf(at)
  const connection = connectionAt(org, at)
  const environment = at.split('/')[1]
  return (
    <SidePanel
      title={placeName(at, org.name)}
      subtitle={placeKind(at, org)}
      mark={
        <span className="mt-0.5 flex size-6 shrink-0">
          <PlaceMark path={at} org={org} size={24} />
        </span>
      }
      close={close}
    >
      {connection && (
        <p className="-mt-3 font-mono text-xs break-all text-muted-foreground">{connection.host}</p>
      )}
      {level === 'Environment' && (
        <p className="-mt-3 text-sm text-muted-foreground">
          Roles here apply to all {connectionCount(org, at)} connections in it.
        </p>
      )}
      {level === 'Workspace' && (
        <p className="-mt-3 text-sm text-muted-foreground">
          {at === everyWorkspace
            ? 'Roles here apply to every environment and connection in all ' +
              org.workspaces.length +
              ' workspaces, and in any created later.'
            : 'Roles here apply to every environment and connection in the workspace.'}
        </p>
      )}
      {level === 'Organization' ? (
        <p className="-mt-3 text-sm text-muted-foreground">
          Owners and Administrators have full access to every workspace and its data. Other roles
          here don’t reach data, but someone who can give access can still assign a workspace role,
          even to themselves.
        </p>
      ) : (
        <PanelSection
          title={level === 'Connection' ? 'Who can use it' : 'Who can use its connections'}
        >
          <PlaceAccess at={at} context={context} />
        </PanelSection>
      )}
      <div className="grid gap-2">
        <Button size="lg" variant="outline" onClick={() => context.assign({ at })}>
          Assign role here
        </Button>
        {connection && (
          <Button
            size="lg"
            variant="outline"
            onClick={() =>
              context.go('Connections', { filter: { environment, connection: connection.id } })
            }
          >
            Open in Connections
          </Button>
        )}
        {level === 'Environment' && (
          <Button
            size="lg"
            variant="outline"
            onClick={() => context.go('Environments', { filter: { environment } })}
          >
            Open in Environments
          </Button>
        )}
      </div>
    </SidePanel>
  )
}

/** Shown when checking someone: everything about using and managing connections. */
const checkable = permissions.filter((p) => isAboutConnections(p.key) && p.key !== 'conn:execute')

function CheckSomeone({
  context,
  scope,
  close,
}: {
  context: AccessContext
  scope: Path
  close: () => void
}) {
  const { org, state } = context
  const [person, setPerson] = useState<Subject | null>(null)
  const [at, setAt] = useState<Path | null>(scope || null)
  const byId = new Map(subjects(org.name, state).map((s) => [s.id, s]))
  const options = scope
    ? [scope, ...placesIn(org, scope)]
    : org.workspaces.flatMap((w) => [w.name, ...placesIn(org, w.name)])
  const reasons =
    person && at !== null
      ? assignmentsFor(state, person.id, org.name).filter((a) => covers(a.at, at))
      : []
  const held = expand(capabilitiesOf(state, reasons))
  const count = checkable.filter((p) => held.has(p.key)).length

  function why(key: string) {
    const from = reasons.find((a) =>
      expand(findRole(state, a.role, a.at)?.permissions ?? []).has(key),
    )
    if (!from) return null
    return (
      from.role +
      ' on ' +
      placeInWords(from.at, org) +
      (from.who === person?.id ? '' : ', through ' + byId.get(from.who)?.name)
    )
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) close()
      }}
    >
      <DialogContent className="max-h-[85dvh] overflow-auto sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Check someone</DialogTitle>
          <DialogDescription>
            See exactly which permissions a person has in one place, and why.
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-4 py-2 text-sm">
          <div className="grid gap-1.5">
            <label htmlFor="check-who" className="font-medium">
              Person
            </label>
            <SubjectPicker
              id="check-who"
              label="Person"
              placeholder="Choose a person"
              state={state}
              choices={state.people}
              value={person}
              onPick={setPerson}
            />
          </div>
          <div className="grid gap-1.5">
            <label htmlFor="check-where" className="font-medium">
              Where
            </label>
            <PlacePicker id="check-where" places={options} org={org} value={at} onPick={setAt} />
          </div>
          {person && at !== null && (
            <div aria-live="polite">
              <p className="mb-2 font-medium">
                {person.suspended
                  ? person.name + ' is suspended, so none of these apply.'
                  : count + ' of ' + checkable.length + ' connection and access permissions'}
              </p>
              <ul className="divide-y rounded-xl border">
                {checkable.map((p) => {
                  const yes = held.has(p.key) && !person.suspended
                  return (
                    <li
                      key={p.key}
                      className={cn(
                        'flex items-start gap-2.5 px-3 py-2',
                        !yes && 'text-muted-foreground',
                      )}
                    >
                      <Icon
                        name={yes ? 'tick-02' : 'cancel-01'}
                        size={16}
                        className={cn(
                          'mt-0.5 shrink-0',
                          yes ? 'text-emerald-600 dark:text-emerald-400' : 'opacity-60',
                        )}
                      />
                      <div className="min-w-0 flex-1">
                        <span className="sr-only">{yes ? 'Yes: ' : 'No: '}</span>
                        <span className="font-mono text-xs">{p.key}</span>
                        <span className="block text-xs text-muted-foreground">
                          {yes ? why(p.key) : p.label}
                        </span>
                      </div>
                    </li>
                  )
                })}
              </ul>
            </div>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}
