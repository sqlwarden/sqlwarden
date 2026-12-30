import { useId, useState } from 'react'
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
  joinWords,
  directRole,
  fallbackOwners,
  withDirectRole,
  type OrganizationRole,
  plural,
  type Subject,
} from './accessData'
import { AssignmentList, SubjectMark, type AccessContext } from './AccessParts'
import {
  DirectoryNotice,
  Filter,
  ListCard,
  pageSummary,
  SubjectPicker,
  usePages,
} from './ListParts'
import type { PageFilter } from './navigation'
import { fallbackNote, OrganizationRolePicker } from './OrganizationRolePicker'
import { ConfirmDialog, ConfirmRemoval, PanelSection, SidePanel } from './SidePanel'

const local = 'Added here'

export function TeamsPage({ context, filter }: { context: AccessContext; filter?: PageFilter }) {
  const { state, update } = context
  const [search, setSearch] = useState('')
  const [source, setSource] = useState('Any')
  const [selectedId, setSelectedId] = useState<string | null>(filter?.who ?? null)
  const [creating, setCreating] = useState(false)
  const query = search.trim().toLowerCase()
  const directories = [...new Set(state.teams.flatMap((t) => t.directory ?? []))]
  const found = state.teams
    .filter(
      (t) =>
        (t.name + ' ' + (t.group ?? '')).toLowerCase().includes(query) &&
        (source === 'Any' || (t.directory ?? local) === source),
    )
    .sort((a, b) => a.name.localeCompare(b.name))
  const { page, rows, footer } = usePages(found, 'teams', query + source)
  const selected = state.teams.find((t) => t.id === selectedId)
  const create = (
    <Button size="lg" onClick={() => setCreating(true)}>
      <Icon name="plus-sign" /> Create team
    </Button>
  )
  return (
    <div className="relative flex min-h-0 flex-1">
      <div className="list-page min-w-0 flex-1 overflow-auto">
        <div className="list-body mx-auto max-w-5xl px-5 py-7 sm:px-7">
          <div className="flex flex-wrap items-end gap-4">
            <div className="min-w-56 flex-1">
              <h1 className="font-heading text-2xl font-semibold tracking-tight">Teams</h1>
              <p className="mt-1 text-sm text-muted-foreground">
                {pageSummary(state, 'Give a group the same access, and change it in one place')}
              </p>
            </div>
            {state.teams.length > 0 && create}
          </div>
          <DirectoryNotice context={context} />
          {state.teams.length === 0 ? (
            <EmptyState
              icon="user-group"
              message="No teams yet"
              description="Create one for people who need the same databases."
              action={create}
            />
          ) : (
            <>
              <div className="mt-6 flex flex-wrap items-center gap-2">
                <SearchInput
                  className="w-full sm:w-64"
                  value={search}
                  onValueChange={setSearch}
                  onClear={() => setSearch('')}
                  placeholder="Search teams"
                />
                {directories.length > 0 && (
                  <Filter
                    label="Managed in"
                    value={source}
                    options={[...directories, local]}
                    onChange={setSource}
                  />
                )}
              </div>
              {rows.length === 0 ? (
                <EmptyState icon="search-01" message="No teams match" />
              ) : (
                <ListCard
                  key={page}
                  label="Teams"
                  head={
                    <>
                      <span className="flex-1">Name</span>
                      {directories.length > 0 && (
                        <span className="hidden w-32 sm:block">Managed in</span>
                      )}
                      <span className="w-20 text-right">People</span>
                    </>
                  }
                >
                  <ul className="divide-y">
                    {rows.map((t) => (
                      <li
                        key={t.id}
                        className={cn(
                          'relative flex h-12 items-center gap-4 px-4 last:rounded-b-xl hover:bg-muted/40',
                          selectedId === t.id && 'bg-muted/60',
                        )}
                      >
                        <div className="min-w-0 flex-1">
                          <button
                            aria-expanded={selectedId === t.id}
                            onClick={() => setSelectedId(t.id)}
                            className="block max-w-full truncate text-left text-sm font-medium outline-none after:absolute after:inset-0 focus-visible:after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset"
                          >
                            {t.name}
                          </button>
                        </div>
                        {directories.length > 0 && (
                          <span className="hidden w-32 truncate text-xs text-muted-foreground sm:block">
                            {t.directory ?? local}
                          </span>
                        )}
                        <span className="w-20 text-right text-xs text-muted-foreground tabular-nums">
                          {t.members?.length ?? 0}
                          <span className="sr-only"> people</span>
                        </span>
                      </li>
                    ))}
                  </ul>
                </ListCard>
              )}
              {footer}
            </>
          )}
        </div>
      </div>
      {selected && (
        <TeamPanel
          key={selected.id}
          team={selected}
          context={context}
          close={() => setSelectedId(null)}
        />
      )}
      {creating && (
        <TeamName
          context={context}
          title="Create team"
          action="Create team"
          close={() => setCreating(false)}
          description={
            state.directory
              ? 'Groups from your directory show up here on their own. Create a team for anything else.'
              : 'You’ll add people and access next.'
          }
          save={(name) => {
            const id = 'team-' + state.teams.length + '-' + name.toLowerCase().replaceAll(' ', '-')
            update((s) => ({
              ...s,
              teams: [...s.teams, { id, name, kind: 'team', detail: 'Team', members: [] }],
            }))
            setCreating(false)
            setSelectedId(id)
          }}
        />
      )}
    </div>
  )
}

const firstShown = 8

function TeamPanel({
  team,
  context,
  close,
}: {
  team: Subject
  context: AccessContext
  close: () => void
}) {
  const { org, state, update } = context
  const [search, setSearch] = useState('')
  const [limit, setLimit] = useState(firstShown)
  const [renaming, setRenaming] = useState(false)
  const ids = new Set(team.members)
  const members = state.people.filter((p) => ids.has(p.id))
  const found = members.filter((p) =>
    (p.name + ' ' + p.detail).toLowerCase().includes(search.trim().toLowerCase()),
  )
  const role = directRole(state, team.id)
  const holdsLastOwner =
    fallbackOwners({ ...state, teams: state.teams.filter((t) => t.id !== team.id) }).length === 0
  const [pendingRole, setPendingRole] = useState<OrganizationRole | null>(null)
  const setRole = (next: OrganizationRole) => update((s) => withDirectRole(s, team.id, next))
  const workspaces = Object.keys(state.members).filter((name) =>
    state.members[name].includes(team.id),
  )
  const change = (fields: Partial<Subject>) =>
    update((s) => ({
      ...s,
      teams: s.teams.map((t) => (t.id === team.id ? { ...t, ...fields } : t)),
    }))
  return (
    <SidePanel
      title={team.name}
      subtitle={plural(members.length, 'person', 'people')}
      mark={<SubjectMark subject={team} size={40} />}
      close={close}
    >
      {team.directory && (
        <div className="rounded-xl bg-muted p-3 text-sm">
          <p className="font-medium">Follows a group in your directory ({team.directory})</p>
          <p className="mt-0.5 font-mono text-xs break-all text-muted-foreground">{team.group}</p>
          <p className="mt-2 text-muted-foreground">
            Its name and people are managed there. Its roles are managed here.
          </p>
        </div>
      )}
      <OrganizationRolePicker
        legend={'Everyone in this team is'}
        value={role}
        locked={holdsLastOwner}
        note={
          holdsLastOwner
            ? fallbackNote(state, fallbackOwners(state)[0]?.name ?? 'Someone here')
            : team.directory && role !== 'Member'
              ? 'Anyone added to this group in your directory gets this role too.'
              : undefined
        }
        onChange={(next) => (next === 'Member' ? setRole(next) : setPendingRole(next))}
      />
      {pendingRole && (
        <ConfirmDialog
          title={'Make everyone in ' + team.name + ' an ' + pendingRole.toLowerCase() + '?'}
          action={'Make ' + pendingRole.toLowerCase() + 's'}
          onConfirm={() => setRole(pendingRole)}
          close={() => setPendingRole(null)}
        >
          {plural(members.length, 'person gets', 'people get')} this role now
          {team.directory
            ? ', and so does anyone added to the group in your directory later. '
            : ', and so does anyone you add later. '}
          {pendingRole === 'Owner'
            ? 'Owners can delete the organization and choose other owners.'
            : pendingRole === 'Administrator'
              ? 'Administrators have full access to every workspace and its data.'
              : 'Access managers can assign roles to anyone, including themselves.'}
        </ConfirmDialog>
      )}
      <PanelSection title="Role assignments">
        <AssignmentList who={team.id} context={context} />
        <Button
          size="lg"
          variant="outline"
          className="mt-3 w-full"
          onClick={() => context.assign({ who: team.id })}
        >
          Assign role
        </Button>
      </PanelSection>
      <PanelSection title="Workspaces">
        <p className="text-sm text-muted-foreground">
          {workspaces.length ? joinWords(workspaces) : 'Not in any workspace yet.'}
        </p>
      </PanelSection>
      <PanelSection title="People">
        {!team.directory && (
          <SubjectPicker
            key={members.length}
            label="Add someone"
            placeholder="Add someone"
            state={state}
            emptyMessage="Everyone is already in this team"
            choices={state.people.filter((p) => !ids.has(p.id) && !p.suspended)}
            onPick={(p) => change({ members: [...ids, p.id] })}
          />
        )}
        {members.length > firstShown && (
          <SearchInput
            className="mt-2 w-full"
            value={search}
            onValueChange={(next) => {
              setSearch(next)
              setLimit(firstShown)
            }}
            onClear={() => setSearch('')}
            placeholder="Search this team"
          />
        )}
        <ul className="mt-2 divide-y">
          {found.slice(0, limit).map((p) => (
            <li key={p.id} className="flex min-h-10 items-center gap-3 py-1.5">
              <SubjectMark subject={p} size={26} />
              <span className="min-w-0 flex-1 truncate text-sm">{p.name}</span>
              {p.suspended && <span className="text-xs text-muted-foreground">Suspended</span>}
              {!team.directory && !(holdsLastOwner && fallbackOwners(state)[0]?.id === p.id) && (
                <ConfirmRemoval
                  quiet
                  label="Remove"
                  title={'Remove ' + p.name + ' from ' + team.name + '?'}
                  onConfirm={() => change({ members: [...ids].filter((id) => id !== p.id) })}
                >
                  They lose the access they get through this team, and database sessions that depend
                  on it close.
                </ConfirmRemoval>
              )}
            </li>
          ))}
        </ul>
        {members.length === 0 && <p className="mt-2 text-sm text-muted-foreground">Nobody yet.</p>}
        {members.length > 0 && found.length === 0 && (
          <p className="mt-2 text-sm text-muted-foreground">No matches.</p>
        )}
        {found.length > limit && (
          <Button variant="ghost" className="mt-1 w-full" onClick={() => setLimit(limit + 25)}>
            Show {Math.min(25, found.length - limit)} more of {found.length - limit}
          </Button>
        )}
      </PanelSection>
      <div className="grid gap-2 border-t pt-5">
        {team.directory ? (
          <ConfirmRemoval
            outline
            label="Stop following the group"
            title={'Stop following the group for ' + team.name + '?'}
            onConfirm={() => change({ directory: undefined, group: undefined })}
          >
            {team.name} keeps its {plural(members.length, 'person', 'people')} and its access, and
            you manage it here from now on. Later changes in your directory, including removals, no
            longer reach this team.
          </ConfirmRemoval>
        ) : (
          <>
            <Button size="lg" variant="outline" onClick={() => setRenaming(true)}>
              Rename
            </Button>
            {!holdsLastOwner && (
              <ConfirmRemoval
                label="Delete team"
                title={'Delete ' + team.name + '?'}
                onConfirm={() => {
                  update((s) => ({
                    ...s,
                    teams: s.teams.filter((t) => t.id !== team.id),
                    assignments: s.assignments.filter((a) => a.who !== team.id),
                    members: Object.fromEntries(
                      Object.entries(s.members).map(([name, list]) => [
                        name,
                        list.filter((id) => id !== team.id),
                      ]),
                    ),
                  }))
                  close()
                }}
              >
                {plural(members.length, 'person loses', 'people lose')} the access they get through
                this team, and database sessions that depend on it close. Nobody is removed from{' '}
                {org.name}.
              </ConfirmRemoval>
            )}
          </>
        )}
      </div>
      {renaming && (
        <TeamName
          context={context}
          title="Rename team"
          action="Save name"
          initial={team.name}
          close={() => setRenaming(false)}
          description="People keep their access."
          save={(name) => {
            change({ name })
            setRenaming(false)
          }}
        />
      )}
    </SidePanel>
  )
}

function TeamName({
  context,
  title,
  description,
  action,
  initial = '',
  close,
  save,
}: {
  context: AccessContext
  title: string
  description: string
  action: string
  initial?: string
  close: () => void
  save: (name: string) => void
}) {
  const [name, setName] = useState(initial)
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
            const next = name.trim()
            if (!/[\p{L}\p{N}]/u.test(next))
              return setError('Enter a team name with at least one letter or number.')
            if (
              next !== initial &&
              context.state.teams.some((t) => t.name.toLowerCase() === next.toLowerCase())
            )
              return setError('A team with this name already exists.')
            save(next)
          }}
        >
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            <DialogDescription>{description}</DialogDescription>
          </DialogHeader>
          <div className="my-5 grid gap-2 text-sm">
            <label htmlFor={id} className="font-medium">
              Team name
            </label>
            <Input
              id={id}
              autoFocus
              className="h-9 text-sm"
              value={name}
              aria-invalid={error ? true : undefined}
              aria-describedby={id + 'error'}
              onChange={(e) => {
                setName(e.target.value)
                setError('')
              }}
            />
            <p id={id + 'error'} role="alert" className="text-xs text-destructive empty:hidden">
              {error}
            </p>
          </div>
          <DialogFooter>
            <Button type="button" size="lg" variant="ghost" onClick={close}>
              Cancel
            </Button>
            <Button type="submit" size="lg">
              {action}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
