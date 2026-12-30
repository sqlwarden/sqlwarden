import { useId, useMemo, useState } from 'react'
import { EmptyState } from '#/components/EmptyState'
import { SearchInput } from '#/components/SearchInput'
import { Button } from '#/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '#/components/ui/dialog'
import { Input } from '#/components/ui/input'
import { Icon } from '#/lib/icons'
import { cn } from '#/lib/utils'
import {
  reachesEveryWorkspace,
  assignmentsFor,
  joinWords,
  organizationRole,
  organizationRoles,
  fallbackOwners,
  directRole,
  roleFromTeams,
  withDirectRole,
  plural,
  type AccessState,
  type Subject,
} from './accessData'
import { AssignmentList, SubjectMark, type AccessContext } from './AccessParts'
import {
  DirectoryNotice,
  Filter,
  ListCard,
  pageSummary,
  Segments,
  SubjectPicker,
  usePages,
} from './ListParts'
import type { PageFilter } from './navigation'
import { fallbackNote, OrganizationRolePicker } from './OrganizationRolePicker'
import { ConfirmRemoval, PanelSection, SidePanel } from './SidePanel'

const invited = 'Added here'

const without = (list: string[] | undefined, id: string) =>
  (list ?? []).filter((entry) => entry !== id)
const rowButton =
  'block max-w-full truncate text-left text-sm font-medium outline-none after:absolute after:inset-0 focus-visible:after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset'

/** Team names by person, built once because the lists can be long. */
function useTeamNames(teams: Subject[]) {
  return useMemo(() => {
    const names = new Map<string, string[]>()
    for (const team of teams)
      for (const id of team.members ?? []) names.set(id, [...(names.get(id) ?? []), team.name])
    return names
  }, [teams])
}

function summarize(names: string[]) {
  return names.length > 2 ? names[0] + ' and ' + (names.length - 1) + ' more' : names.join(', ')
}

export function MembersPage({ context, filter }: { context: AccessContext; filter?: PageFilter }) {
  const { org, state } = context
  const [view, setView] = useState<'active' | 'invited' | 'suspended'>('active')
  const [search, setSearch] = useState('')
  const [role, setRole] = useState('Any')
  const [source, setSource] = useState('Any')
  const [selectedId, setSelectedId] = useState<string | null>(filter?.who ?? null)
  const [inviting, setInviting] = useState(false)
  const teamNames = useTeamNames(state.teams)
  const query = search.trim().toLowerCase()
  const directories = [...new Set(state.people.flatMap((p) => p.directory ?? []))]
  const suspended = state.people.filter((p) => p.suspended)
  const pool = view === 'suspended' ? suspended : state.people.filter((p) => !p.suspended)
  const found = pool.filter(
    (p) =>
      (p.name + ' ' + p.detail).toLowerCase().includes(query) &&
      (role === 'Any' || organizationRole(state, p.id) === role) &&
      (source === 'Any' || (p.directory ?? invited) === source),
  )
  const { page, rows, footer } = usePages(found, 'people', [view, query, role, source].join('|'))
  const selected = state.people.find((p) => p.id === selectedId)
  const filtered = query !== '' || role !== 'Any' || source !== 'Any'

  return (
    <div className="relative flex min-h-0 flex-1">
      <div className="list-page min-w-0 flex-1 overflow-auto">
        <div className="list-body mx-auto max-w-5xl px-5 py-7 sm:px-7">
          <div className="flex flex-wrap items-end gap-4">
            <div className="min-w-56 flex-1">
              <h1 className="font-heading text-2xl font-semibold tracking-tight">Members</h1>
              <p className="mt-1 text-sm text-muted-foreground">
                {pageSummary(state, 'Everyone who can sign in to ' + org.name)}
              </p>
            </div>
            <Button size="lg" onClick={() => setInviting(true)}>
              <Icon name="plus-sign" /> Invite people
            </Button>
          </div>
          <DirectoryNotice context={context} />
          <div className="mt-6">
            <Segments
              label="Show"
              value={view}
              onChange={setView}
              options={[
                { id: 'active', text: 'Active', count: state.people.length - suspended.length },
                { id: 'invited', text: 'Invited', count: state.invitations.length },
                { id: 'suspended', text: 'Suspended', count: suspended.length },
              ]}
            />
          </div>
          {view === 'invited' ? (
            <Invitations context={context} invite={() => setInviting(true)} />
          ) : (
            <>
              <div className="mt-4 flex flex-wrap items-center gap-2">
                <SearchInput
                  className="w-full sm:w-64"
                  value={search}
                  onValueChange={setSearch}
                  onClear={() => setSearch('')}
                  placeholder="Search by name or email"
                />
                <Filter
                  label="Role"
                  value={role}
                  options={[...organizationRoles]}
                  onChange={setRole}
                />
                {directories.length > 0 && (
                  <Filter
                    label="Managed in"
                    value={source}
                    options={[...directories, invited]}
                    onChange={setSource}
                  />
                )}
              </div>
              {rows.length === 0 ? (
                filtered ? (
                  <EmptyState
                    icon="search-01"
                    message="Nobody matches"
                    description="Try another name, or clear the filters."
                    action={
                      <Button
                        variant="outline"
                        size="lg"
                        onClick={() => {
                          setSearch('')
                          setRole('Any')
                          setSource('Any')
                        }}
                      >
                        Clear filters
                      </Button>
                    }
                  />
                ) : (
                  <EmptyState icon="user-multiple" message="Nobody is suspended" />
                )
              ) : (
                <ListCard
                  key={page}
                  label="Members"
                  head={
                    <>
                      <span className="flex-1">Name</span>
                      <span className="hidden w-44 md:block">Teams</span>
                      {directories.length > 0 && (
                        <span className="hidden w-28 lg:block">Managed in</span>
                      )}
                      <span className="w-24 text-right">Role</span>
                    </>
                  }
                >
                  <ul className="divide-y">
                    {rows.map((p) => {
                      const own = organizationRole(state, p.id)
                      const names = teamNames.get(p.id) ?? []
                      return (
                        <li
                          key={p.id}
                          className={cn(
                            'relative flex items-center gap-4 px-4 py-2.5 last:rounded-b-xl hover:bg-muted/40',
                            selectedId === p.id && 'bg-muted/60',
                          )}
                        >
                          <div className="flex min-w-0 flex-1 items-center gap-3">
                            <SubjectMark subject={p} size={32} />
                            <div className="min-w-0 flex-1">
                              <button
                                aria-expanded={selectedId === p.id}
                                onClick={() => setSelectedId(p.id)}
                                className={rowButton}
                              >
                                {p.name}
                              </button>
                              <div className="truncate text-xs text-muted-foreground">
                                {p.detail}
                              </div>
                            </div>
                          </div>
                          <span
                            className="hidden w-44 truncate text-xs text-muted-foreground md:block"
                            title={names.join(', ')}
                          >
                            {summarize(names)}
                          </span>
                          {directories.length > 0 && (
                            <span className="hidden w-28 truncate text-xs text-muted-foreground lg:block">
                              {p.directory ?? invited}
                            </span>
                          )}
                          <span
                            className={cn(
                              'w-24 text-right text-xs',
                              own === 'Member' ? 'text-muted-foreground' : 'font-medium',
                            )}
                          >
                            {own}
                          </span>
                        </li>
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
        <MemberPanel
          key={selected.id}
          person={selected}
          context={context}
          close={() => setSelectedId(null)}
        />
      )}
      {inviting && (
        <InviteDialog
          context={context}
          close={() => setInviting(false)}
          sent={() => {
            setInviting(false)
            setView('invited')
          }}
        />
      )}
    </div>
  )
}

function Invitations({ context, invite }: { context: AccessContext; invite: () => void }) {
  const { state, update } = context
  if (state.invitations.length === 0) {
    return (
      <EmptyState
        icon="user-multiple"
        message="No open invitations"
        action={
          <Button variant="outline" size="lg" onClick={invite}>
            Invite people
          </Button>
        }
      />
    )
  }
  return (
    <ul className="mt-4 divide-y rounded-xl border">
      {state.invitations.map((item) => {
        const teams = state.teams.filter((t) => item.teams?.includes(t.id)).map((t) => t.name)
        return (
          <li
            key={item.email}
            className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2.5 pr-2 pl-4 text-sm"
          >
            <div className="min-w-48 flex-1">
              <div className="truncate font-medium">{item.email}</div>
              {teams.length > 0 && (
                <div className="text-xs text-muted-foreground">Joins {joinWords(teams)}</div>
              )}
            </div>
            <span
              className={cn(
                'text-xs text-muted-foreground',
                !item.expires && 'text-amber-700 dark:text-amber-300',
              )}
            >
              {item.expires ? 'Expires in ' + item.expires : 'Expired'}
            </span>
            <span className="flex">
              <Button
                variant="ghost"
                onClick={() =>
                  update((s) => ({
                    ...s,
                    invitations: s.invitations.map((i) =>
                      i.email === item.email ? { ...i, expires: '7 days' } : i,
                    ),
                  }))
                }
              >
                Resend
              </Button>
              <Button
                variant="ghost"
                className="text-muted-foreground"
                aria-label={'Cancel invitation for ' + item.email}
                onClick={() =>
                  update((s) => ({
                    ...s,
                    invitations: s.invitations.filter((i) => i.email !== item.email),
                  }))
                }
              >
                Cancel
              </Button>
            </span>
          </li>
        )
      })}
    </ul>
  )
}

function MemberPanel({
  person,
  context,
  close,
}: {
  person: Subject
  context: AccessContext
  close: () => void
}) {
  const { org, state, update } = context
  const role = organizationRole(state, person.id)
  const fromTeam = roleFromTeams(state, person.id)
  const fallback = fallbackOwners(state)
  const lastOwner = fallback.length === 1 && fallback[0].id === person.id
  const mine = state.teams.filter((t) => t.members?.includes(person.id))
  const workspaces = Object.entries(state.members).flatMap(([name, ids]) => {
    const through = mine.filter((t) => ids.includes(t.id)).map((t) => t.name)
    const direct = ids.includes(person.id)
    return direct || through.length ? [{ name, through: direct ? null : joinWords(through) }] : []
  })
  const setTeam = (team: string, join: boolean) =>
    update((s) => ({
      ...s,
      teams: s.teams.map((t) =>
        t.id === team
          ? {
              ...t,
              members: join ? [...(t.members ?? []), person.id] : without(t.members, person.id),
            }
          : t,
      ),
    }))
  const setSuspended = (suspended: Subject['suspended']) =>
    update((s) => ({
      ...s,
      people: s.people.map((p) => (p.id === person.id ? { ...p, suspended } : p)),
    }))
  const facts = [
    ['Managed in', person.directory ?? org.name],
    ['Signs in with', person.signsInWith ?? 'Email and password'],
    ['Joined', person.joined],
    ['Last active', person.lastActive],
  ]
  return (
    <SidePanel
      title={person.name}
      subtitle={person.detail}
      mark={<SubjectMark subject={person} size={40} />}
      close={close}
    >
      {person.suspended && (
        <div className="rounded-xl bg-muted p-3 text-sm">
          <p className="font-medium">
            {person.suspended === 'directory' ? 'Deactivated in your directory' : 'Suspended'}
          </p>
          <p className="mt-0.5 text-muted-foreground">
            They can’t sign in. Their roles and teams are kept
            {person.suspended === 'directory' ? ' in case they’re reactivated there.' : '.'}
          </p>
          {person.suspended === 'here' && (
            <Button
              size="lg"
              variant="outline"
              className="mt-3 bg-background"
              onClick={() => setSuspended(undefined)}
            >
              Restore access
            </Button>
          )}
        </div>
      )}
      <dl className="grid grid-cols-[7rem_1fr] gap-y-2 text-sm">
        {facts.map(
          ([label, value]) =>
            value && (
              <div key={label} className="contents">
                <dt className="text-muted-foreground">{label}</dt>
                <dd>{value}</dd>
              </div>
            ),
        )}
      </dl>
      <OrganizationRolePicker
        legend={'Role in ' + org.name}
        value={role}
        minimum={fromTeam?.role}
        locked={lastOwner}
        note={
          lastOwner
            ? fallbackNote(state, person.name)
            : fromTeam
              ? fromTeam.role +
                ' comes from the team ' +
                fromTeam.team.name +
                (fromTeam.team.directory ? ', which follows a group in your directory.' : '.')
              : undefined
        }
        onChange={(next) =>
          update((s) => withDirectRole(s, person.id, next === fromTeam?.role ? 'Member' : next))
        }
      />
      <PanelSection title="Teams">
        {mine.length > 0 && (
          <ul className="mb-2 divide-y">
            {mine.map((t) => (
              <li key={t.id} className="flex min-h-10 items-center gap-3 py-1.5 text-sm">
                <span className="min-w-0 flex-1 truncate">{t.name}</span>
                {lastOwner && directRole(state, t.id) === 'Owner' ? null : t.directory ? (
                  <span className="pr-2 text-xs text-muted-foreground">From {t.directory}</span>
                ) : (
                  <ConfirmRemoval
                    quiet
                    label="Remove"
                    title={'Remove ' + person.name + ' from ' + t.name + '?'}
                    onConfirm={() => setTeam(t.id, false)}
                  >
                    They lose the access they get through this team, and database sessions that
                    depend on it close.
                  </ConfirmRemoval>
                )}
              </li>
            ))}
          </ul>
        )}
        <SubjectPicker
          key={mine.length}
          label="Add to a team"
          placeholder="Add to a team"
          state={state}
          emptyMessage="No other teams"
          choices={state.teams
            .filter((t) => !mine.includes(t))
            .sort((a, b) => Number(!!a.directory) - Number(!!b.directory))}
          blocked={(t) => t.directory && 'Add them to this group in your directory'}
          onPick={(t) => setTeam(t.id, true)}
        />
      </PanelSection>
      <PanelSection title="Role assignments">
        <AssignmentList who={person.id} context={context} />
      </PanelSection>
      <PanelSection title="Workspaces">
        {workspaces.length === 0 ? (
          <p className="text-sm text-muted-foreground">Not in any workspace yet.</p>
        ) : (
          <ul className="grid gap-2 text-sm">
            {workspaces.map((item) => (
              <li key={item.name}>
                {item.name}
                {item.through && (
                  <span className="text-muted-foreground"> · through {item.through}</span>
                )}
              </li>
            ))}
          </ul>
        )}
      </PanelSection>
      {!lastOwner && (
        <div className="grid gap-2 border-t pt-5">
          {!person.suspended && (
            <ConfirmRemoval
              label="Suspend"
              outline
              title={'Suspend ' + person.name + '?'}
              onConfirm={() => setSuspended('here')}
            >
              They’re signed out right away and can’t sign back in. Open database sessions close and
              uncommitted changes are rolled back. Their roles and teams are kept so you can restore
              them.
            </ConfirmRemoval>
          )}
          {person.directory ? (
            <p className="text-xs text-muted-foreground">
              To remove {person.name} for good, deactivate them in your directory. Suspending takes
              effect right away, without waiting for the next sync.
            </p>
          ) : (
            <ConfirmRemoval
              label="Remove from organization"
              title={'Remove ' + person.name + ' from ' + org.name + '?'}
              onConfirm={() => {
                update((s) => removePerson(s, person.id))
                close()
              }}
            >
              They lose their roles, teams, and workspaces here, and inviting them again won’t bring
              those back. Open database sessions close and uncommitted changes are rolled back.
              Their account isn’t deleted.
            </ConfirmRemoval>
          )}
        </div>
      )}
    </SidePanel>
  )
}

function removePerson(s: AccessState, id: string): AccessState {
  return {
    ...s,
    people: s.people.filter((p) => p.id !== id),
    teams: s.teams.map((t) => ({ ...t, members: without(t.members, id) })),
    assignments: s.assignments.filter((a) => a.who !== id),
    members: Object.fromEntries(
      Object.entries(s.members).map(([name, ids]) => [name, without(ids, id)]),
    ),
  }
}

function InviteDialog({
  context,
  close,
  sent,
}: {
  context: AccessContext
  close: () => void
  sent: () => void
}) {
  const { org, state, update } = context
  const [emails, setEmails] = useState('')
  const [teams, setTeams] = useState<Subject[]>([])
  const [error, setError] = useState('')
  const id = useId()
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) close()
      }}
    >
      <DialogContent>
        <form
          noValidate
          onSubmit={(e) => {
            e.preventDefault()
            const list = [
              ...new Set(
                emails
                  .toLowerCase()
                  .split(/[\s,;]+/)
                  .filter(Boolean),
              ),
            ]
            const invalid = list.find((email) => !/^[^@]+@[^@]+\.[^@]+$/.test(email))
            const known = state.people.find((p) => list.includes(p.detail))
            if (list.length === 0) return setError('Enter at least one email address.')
            if (invalid) return setError('“' + invalid + '” isn’t a complete email address.')
            if (known)
              return setError(
                known.detail +
                  (known.suspended ? ' is already here, but suspended.' : ' is already a member.'),
              )
            update((s) => ({
              ...s,
              invitations: [
                ...list.map((email) => ({
                  email,
                  expires: '7 days',
                  teams: teams.map((t) => t.id),
                })),
                ...s.invitations.filter((i) => !list.includes(i.email)),
              ],
            }))
            sent()
          }}
        >
          <DialogHeader>
            <DialogTitle>Invite people to {org.name}</DialogTitle>
            <DialogDescription>
              {state.directory
                ? 'People in your directory are added automatically. Invite only people outside it, such as contractors.'
                : 'They get an email with a link to join.'}
            </DialogDescription>
          </DialogHeader>
          <div className="my-5 grid gap-5 text-sm">
            <div className="grid gap-2">
              <label htmlFor={id} className="font-medium">
                Email addresses
              </label>
              <Input
                id={id}
                autoFocus
                className="h-9 text-sm"
                value={emails}
                aria-invalid={error ? true : undefined}
                aria-describedby={id + 'help'}
                onChange={(e) => {
                  setEmails(e.target.value)
                  setError('')
                }}
              />
              <p
                id={id + 'help'}
                role={error ? 'alert' : undefined}
                className={cn('text-xs text-muted-foreground', error && 'text-destructive')}
              >
                {error || 'Separate more than one with commas.'}
              </p>
            </div>
            <div className="grid gap-2">
              <label htmlFor={id + 'team'} className="font-medium">
                Teams <span className="font-normal text-muted-foreground">(optional)</span>
              </label>
              {teams.length > 0 && (
                <ul className="flex flex-wrap gap-1.5">
                  {teams.map((t) => (
                    <li
                      key={t.id}
                      className="flex items-center gap-1 rounded-full border py-0.5 pr-1 pl-2.5 text-xs"
                    >
                      {t.name}
                      <Button
                        type="button"
                        size="icon-xs"
                        variant="ghost"
                        className="rounded-full"
                        aria-label={'Don’t add to ' + t.name}
                        onClick={() => setTeams(teams.filter((x) => x !== t))}
                      >
                        <Icon name="cancel-01" />
                      </Button>
                    </li>
                  ))}
                </ul>
              )}
              <SubjectPicker
                key={teams.length}
                id={id + 'team'}
                label="Teams"
                placeholder="Choose a team"
                state={state}
                emptyMessage="No other teams"
                choices={state.teams.filter((t) => !t.directory && !teams.includes(t))}
                onPick={(t) => setTeams([...teams, t])}
              />
              <p className="text-xs text-muted-foreground">
                They’ll have the team’s access as soon as they join.
              </p>
            </div>
          </div>
          <DialogFooter>
            <Button type="button" size="lg" variant="ghost" onClick={close}>
              Cancel
            </Button>
            <Button type="submit" size="lg">
              Send invitations
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** The people, or the teams, that have been added to one workspace. */
export function WorkspaceMembersPage({
  workspace,
  view,
  context,
}: {
  workspace: string
  view: 'person' | 'team'
  context: AccessContext
}) {
  const { state, update } = context
  const [search, setSearch] = useState('')
  const [adding, setAdding] = useState(false)
  const query = search.trim().toLowerCase()
  const ids = state.members[workspace] ?? []
  const teams = state.teams.filter((t) => ids.includes(t.id))
  const through = useTeamNames(teams)
  const people = state.people.filter(
    (p) => !p.suspended && (ids.includes(p.id) || through.has(p.id)),
  )
  const isTeam = view === 'team'
  const listed: Subject[] = isTeam ? teams : people
  const { page, rows, footer } = usePages(
    listed.filter((s) => (s.name + ' ' + (isTeam ? '' : s.detail)).toLowerCase().includes(query)),
    isTeam ? 'teams' : 'members',
    view + query,
  )
  const rolesHere = (id: string) =>
    state.assignments.filter((a) => a.who === id && a.at.split('/')[0] === workspace)
  const remove = (id: string) =>
    update((s) => ({
      ...s,
      members: { ...s.members, [workspace]: without(s.members[workspace], id) },
      assignments: s.assignments.filter((a) => a.who !== id || a.at.split('/')[0] !== workspace),
    }))

  function lossNote(s: Subject) {
    const stays = assignmentsFor(state, s.id, context.org.name).some(reachesEveryWorkspace)
    const count = rolesHere(s.id).length
    const lost = count
      ? 'Also removes ' + plural(count, 'role assignment') + ' in this workspace. '
      : ''
    if (stays)
      return (
        lost +
        (isTeam ? 'This team also has' : 'They also have') +
        ' access to every workspace from the organization. That stays, and is managed there.'
      )
    if (isTeam)
      return (
        lost +
        'People who are only here through this team can no longer open the workspace, and their database sessions here close.'
      )
    const others = through.get(s.id)
    return (
      lost +
      (others
        ? 'They stay in the workspace through ' + joinWords(others) + '.'
        : 'They can no longer open the workspace, and their database sessions here close.')
    )
  }

  return (
    <div className="list-page min-h-0 flex-1 overflow-auto">
      <div className="list-body mx-auto max-w-5xl px-5 py-7 sm:px-7">
        <div className="flex flex-wrap items-end gap-4">
          <div className="min-w-56 flex-1">
            <h1 className="font-heading text-2xl font-semibold tracking-tight">
              {isTeam ? 'Teams' : 'Members'}
            </h1>
            <p className="mt-1 text-sm text-muted-foreground">
              {isTeam
                ? 'Teams added to ' + workspace + '. Everyone in them is a member here.'
                : 'Everyone in ' + workspace + ', added directly or through a team.'}
            </p>
          </div>
          <Button size="lg" onClick={() => setAdding(true)}>
            <Icon name="plus-sign" /> {isTeam ? 'Add team' : 'Add member'}
          </Button>
        </div>
        <DirectoryNotice context={context} />
        <SearchInput
          className="mt-6 w-full sm:w-64"
          value={search}
          onValueChange={setSearch}
          onClear={() => setSearch('')}
          placeholder={isTeam ? 'Search teams' : 'Search by name or email'}
        />
        {rows.length === 0 ? (
          query ? (
            <EmptyState icon="search-01" message="No matches" />
          ) : (
            <EmptyState
              icon="user-multiple"
              message={
                isTeam ? 'No teams in ' + workspace + ' yet' : 'Nobody is in ' + workspace + ' yet'
              }
              description={
                isTeam
                  ? 'Adding a team brings in everyone in it, now and later.'
                  : 'Add people here, or add a whole team.'
              }
            />
          )
        ) : (
          <ListCard
            key={page}
            label={isTeam ? 'Teams' : 'Members'}
            head={
              <>
                <span className="flex-1">Name</span>
                {isTeam ? (
                  <span className="w-20 text-right">People</span>
                ) : (
                  <span className="hidden w-48 sm:block">Added</span>
                )}
                <span className="w-20" />
              </>
            }
          >
            <ul className="divide-y">
              {rows.map((s) => {
                const direct = ids.includes(s.id)
                const names = through.get(s.id) ?? []
                return (
                  <li key={s.id} className="flex min-h-14 items-center gap-4 px-4 py-2">
                    <div className="flex min-w-0 flex-1 items-center gap-3">
                      <SubjectMark subject={s} size={32} />
                      <div className="min-w-0">
                        <div className="truncate text-sm font-medium">{s.name}</div>
                        {!(isTeam && !s.directory) && (
                          <div className="truncate text-xs text-muted-foreground">
                            {isTeam ? 'Synced from ' + s.directory : s.detail}
                          </div>
                        )}
                      </div>
                    </div>
                    {isTeam ? (
                      <span className="w-20 text-right text-xs text-muted-foreground tabular-nums">
                        {s.members?.length ?? 0}
                      </span>
                    ) : (
                      <span
                        className="hidden w-48 truncate text-xs text-muted-foreground sm:block"
                        title={names.join(', ')}
                      >
                        {[
                          direct && 'Directly',
                          names.length > 0 && (direct ? 'through ' : 'Through ') + summarize(names),
                        ]
                          .filter(Boolean)
                          .join(' and ')}
                      </span>
                    )}
                    <div className="flex w-20 justify-end">
                      {direct && (
                        <ConfirmRemoval
                          quiet
                          label="Remove"
                          title={'Remove ' + s.name + ' from ' + workspace + '?'}
                          onConfirm={() => remove(s.id)}
                        >
                          {lossNote(s)}
                        </ConfirmRemoval>
                      )}
                    </div>
                  </li>
                )
              })}
            </ul>
          </ListCard>
        )}
        {footer}
      </div>
      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {isTeam ? 'Add a team to ' : 'Add someone to '}
              {workspace}
            </DialogTitle>
            <DialogDescription>
              {isTeam ? 'Everyone in it becomes a member here, now and later. ' : ''}They start with
              the Workspace Member role. Assign another role to let them use connections.
            </DialogDescription>
          </DialogHeader>
          <SubjectPicker
            label={isTeam ? 'Team' : 'Person'}
            placeholder={isTeam ? 'Choose a team' : 'Choose a person'}
            state={state}
            emptyMessage="Everyone is already here"
            choices={(isTeam ? state.teams : state.people.filter((p) => !p.suspended)).filter(
              (s) => !ids.includes(s.id),
            )}
            onPick={(s) => {
              context.addMember(workspace, s.id)
              setAdding(false)
            }}
          />
        </DialogContent>
      </Dialog>
    </div>
  )
}
