import { useState } from 'react'
import { EmptyState } from '#/components/EmptyState'
import { SearchInput } from '#/components/SearchInput'
import { Button } from '#/components/ui/button'
import { Icon } from '#/lib/icons'
import { cn } from '#/lib/utils'
import {
  covers,
  everyWorkspace,
  placeName,
  rolesIn,
  plural,
  subjects,
  type Assignment,
  type Path,
  type Role,
} from './accessData'
import { SubjectMark, type AccessContext } from './AccessParts'
import { Filter, ListCard, Segments, usePages } from './ListParts'
import type { SubPage } from './navigation'
import { expand, permissions, surprises } from './permissions'
import { PermissionKeys, PermissionList } from './PermissionParts'
import { placeKind, PlaceMark } from './ResourceParts'
import { ConfirmRemoval, PanelSection, SidePanel } from './SidePanel'

export function RolesPage({
  context,
  scope,
  initial,
  open,
}: {
  context: AccessContext
  scope: Path
  /** The role to show first, such as one that was just saved. */
  initial?: string
  open: (sub: SubPage) => void
}) {
  const { state, update } = context
  const [selectedName, setSelectedName] = useState<string | null>(initial ?? null)
  const [search, setSearch] = useState('')
  const [allows, setAllows] = useState('Any')
  const [usage, setUsage] = useState('Any')
  const query = search.trim().toLowerCase()
  const [shared, setShared] = useState(
    !scope && rolesIn(state, everyWorkspace).some((r) => r.name === initial),
  )
  const visible = rolesIn(state, shared ? everyWorkspace : scope)
  const uses = (name: string) =>
    state.assignments.filter((a) => {
      if (a.role !== name) return false
      if (scope) return a.at === everyWorkspace || covers(scope, a.at)
      return shared ? a.at !== '' : a.at === ''
    })
  const found = visible
    .filter(
      (r) =>
        (allows === 'Any' || expand(r.permissions).has(allows)) &&
        (usage === 'Any' || (usage === 'Yes') === uses(r.name).length > 0) &&
        [r.name, r.description, ...r.permissions].join(' ').toLowerCase().includes(query),
    )
    .sort(
      (a, b) =>
        Number(b.builtin) - Number(a.builtin) ||
        Number(b.workspace === scope) - Number(a.workspace === scope) ||
        (a.builtin ? 0 : a.name.localeCompare(b.name)),
    )
  const { page, rows, footer } = usePages(found, 'roles', [query, allows, usage, shared].join('|'))
  const newRole: SubPage = {
    label: scope ? 'New role' : shared ? 'New workspace role' : 'New organization role',
    shared,
  }
  const selected = visible.find((r) => r.name === selectedName)
  const groups = [
    { title: 'Built in', roles: rows.filter((r) => r.builtin) },
    ...(scope
      ? [
          {
            title: 'Only in ' + scope,
            roles: rows.filter((r) => !r.builtin && r.workspace === scope),
          },
          {
            title: 'Shared with every workspace',
            roles: rows.filter((r) => !r.builtin && r.workspace === everyWorkspace),
          },
        ]
      : [{ title: 'Custom', roles: rows.filter((r) => !r.builtin) }]),
  ].filter((group) => group.roles.length > 0)

  return (
    <div className="relative flex min-h-0 flex-1">
      <div className="list-page min-w-0 flex-1 overflow-auto">
        <div className="list-body mx-auto max-w-4xl px-5 py-7 sm:px-7">
          <div className="flex flex-wrap items-end gap-4">
            <div className="min-w-56 flex-1">
              <h1 className="font-heading text-2xl font-semibold tracking-tight">Roles</h1>
              <p className="mt-1 text-sm text-muted-foreground">
                {scope
                  ? 'For reaching data in ' +
                    scope +
                    '. You can make your own here, or use the shared ones.'
                  : 'Organization roles run the organization. Workspace roles reach data, in one workspace or all of them.'}
              </p>
            </div>
            <Button size="lg" onClick={() => open(newRole)}>
              <Icon name="plus-sign" /> {newRole.label}
            </Button>
          </div>
          {!scope && (
            <div className="mt-6">
              <Segments
                label="Kind of role"
                value={shared ? 'workspace' : 'organization'}
                onChange={(next) => {
                  setShared(next === 'workspace')
                  setSelectedName(null)
                }}
                options={[
                  {
                    id: 'organization',
                    text: 'Organization roles',
                    count: rolesIn(state, '').length,
                  },
                  {
                    id: 'workspace',
                    text: 'Workspace roles',
                    count: rolesIn(state, everyWorkspace).length,
                  },
                ]}
              />
            </div>
          )}
          <div className={cn('flex flex-wrap items-center gap-2', scope ? 'mt-6' : 'mt-4')}>
            <SearchInput
              className="w-full sm:w-72"
              value={search}
              onValueChange={setSearch}
              onClear={() => setSearch('')}
              placeholder="Search roles or permissions"
            />
            <Filter
              label="Allows"
              value={allows}
              options={permissions.map((p) => p.key)}
              onChange={setAllows}
            />
            <Filter label="In use" value={usage} options={['Yes', 'No']} onChange={setUsage} />
          </div>
          {groups.length === 0 ? (
            <EmptyState
              icon="search-01"
              message="No role matches"
              action={
                <Button
                  size="lg"
                  variant="outline"
                  onClick={() => {
                    setSearch('')
                    setAllows('Any')
                    setUsage('Any')
                  }}
                >
                  Show all roles
                </Button>
              }
            />
          ) : (
            <ListCard key={page} label="Roles">
              {groups.map((group) => (
                <section key={group.title} aria-label={group.title}>
                  <h2 className="list-head flex h-9 items-center border-b bg-card px-4 text-xs font-medium text-muted-foreground">
                    {group.title}
                  </h2>
                  <ul className="divide-y border-b">
                    {group.roles.map((r) => {
                      const count = uses(r.name).length
                      return (
                        <li
                          key={r.name}
                          className={cn(
                            'relative flex items-center gap-4 px-4 py-2 hover:bg-muted/40',
                            selectedName === r.name && 'bg-muted/60',
                          )}
                        >
                          <div className="min-w-0 flex-1">
                            <button
                              aria-expanded={selectedName === r.name}
                              onClick={() => setSelectedName(r.name)}
                              className="block max-w-full truncate text-left text-sm font-semibold outline-none after:absolute after:inset-0 focus-visible:after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset"
                            >
                              {r.name}
                            </button>
                            <p className="mt-0.5 flex flex-wrap items-baseline gap-x-2.5 text-sm">
                              {r.description && <span>{r.description}</span>}
                              <span className="text-xs text-muted-foreground">
                                <PermissionKeys keys={r.permissions} />
                              </span>
                            </p>
                          </div>
                          <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                            {count ? plural(count, 'assignment') : 'Not used'}
                          </span>
                        </li>
                      )
                    })}
                  </ul>
                </section>
              ))}
            </ListCard>
          )}
          {footer}
        </div>
      </div>
      {selected && (
        <RolePanel
          key={selected.name}
          role={selected}
          managedHere={selected.workspace !== everyWorkspace || !scope}
          listed={Boolean(scope) || !shared}
          uses={uses(selected.name)}
          context={context}
          close={() => setSelectedName(null)}
          edit={() => open({ label: 'Edit ' + selected.name, role: selected.name, shared })}
          copy={() => open({ ...newRole, copyOf: selected.name })}
          remove={() => {
            setSelectedName(null)
            update((s) => ({ ...s, roles: s.roles.filter((r) => r !== selected) }))
          }}
        />
      )}
    </div>
  )
}

const firstShown = 5

/** A role can reach thousands of people, so this sums up and links to the full list. */
function WhoHasIt({
  role,
  uses,
  context,
  listed,
}: {
  role: string
  /** Whether Role assignments shows all of these here. The organization’s leaves out single workspaces. */
  listed: boolean
  uses: Assignment[]
  context: AccessContext
}) {
  const { org, state } = context
  const byId = new Map(subjects(org.name, state).map((s) => [s.id, s]))
  const given = uses
    .flatMap((a) => {
      const subject = byId.get(a.who)
      return subject ? [{ a, subject }] : []
    })
    .sort(
      (x, y) =>
        (y.subject.members?.length ?? 0) - (x.subject.members?.length ?? 0) ||
        x.subject.name.localeCompare(y.subject.name),
    )
  const teams = new Set(given.filter((g) => g.subject.kind !== 'person').map((g) => g.subject.id))
    .size
  const people = new Set(given.filter((g) => g.subject.kind === 'person').map((g) => g.subject.id))
    .size
  const reached = new Set(given.flatMap((g) => g.subject.members ?? [g.subject.id])).size
  const parts = [
    teams && plural(teams, 'team'),
    people && plural(people, 'person', 'people') + ' directly',
  ].filter(Boolean)
  return (
    <PanelSection title="Who has it">
      {given.length === 0 ? (
        <p className="text-sm text-muted-foreground">Nobody yet.</p>
      ) : (
        <>
          <p className="text-sm">
            {plural(reached, 'person', 'people')}{' '}
            <span className="text-muted-foreground">· {parts.join(' and ')}</span>
          </p>
          <ul className="mt-2 divide-y">
            {given.slice(0, firstShown).map(({ a, subject }) => (
              <li key={a.id} className="flex items-center gap-3 py-2">
                <SubjectMark subject={subject} size={26} />
                <span className="min-w-0 flex-1 truncate text-sm">
                  {subject.name}
                  {subject.members && (
                    <span className="text-xs text-muted-foreground">
                      {' '}
                      · {subject.members.length}
                    </span>
                  )}
                </span>
                <span
                  className="flex max-w-32 min-w-0 items-center gap-1.5 text-xs text-muted-foreground"
                  title={placeKind(a.at, org)}
                >
                  <PlaceMark path={a.at} org={org} size={14} />
                  <span className="truncate">{placeName(a.at, org.name)}</span>
                </span>
              </li>
            ))}
          </ul>
          {listed ? (
            <Button
              size="lg"
              variant="outline"
              className="mt-2 w-full"
              onClick={() => context.go('Role assignments', { filter: { role: role } })}
            >
              {given.length > firstShown ? 'See all ' + given.length : 'Open in Role assignments'}
            </Button>
          ) : (
            given.length > firstShown && (
              <p className="mt-1 text-xs text-muted-foreground">
                And {given.length - firstShown} more, across all workspaces
              </p>
            )
          )}
        </>
      )}
    </PanelSection>
  )
}

function RolePanel({
  role,
  managedHere,
  listed,
  uses,
  context,
  close,
  edit,
  copy,
  remove,
}: {
  role: Role
  /** False for a shared role seen from inside a workspace. */
  managedHere: boolean
  listed: boolean
  uses: AccessContext['state']['assignments']
  context: AccessContext
  close: () => void
  edit: () => void
  copy: () => void
  remove: () => void
}) {
  return (
    <SidePanel
      title={role.name}
      subtitle={
        role.workspace === null
          ? 'Organization role'
          : role.only
            ? 'Workspace role, given on a whole workspace'
            : 'Workspace role, given on a workspace or anything inside it'
      }
      mark={<Icon name="shield-user" size={24} className="mt-0.5 shrink-0 text-muted-foreground" />}
      close={close}
    >
      <p className={cn('text-sm', !role.description && 'text-muted-foreground')}>
        {role.description ?? 'This role has no description.'}
      </p>
      {surprises(role.permissions).map((note) => (
        <p key={note} className="-mt-4 text-xs text-amber-700 dark:text-amber-300">
          {note}
        </p>
      ))}
      <div className="flex gap-2 [&>*]:flex-1">
        {!role.builtin && managedHere && (
          <Button size="lg" variant="outline" onClick={edit}>
            Edit
          </Button>
        )}
        <Button size="lg" variant="outline" onClick={copy}>
          Make a copy
        </Button>
      </div>
      <WhoHasIt role={role.name} uses={uses} context={context} listed={listed} />
      <PanelSection title={plural(role.permissions.length, 'permission')}>
        <PermissionList keys={role.permissions} />
      </PanelSection>
      <div className="grid gap-2 border-t pt-5">
        {role.builtin ? (
          <p className="text-xs text-muted-foreground">
            This role comes with SQLWarden and can’t be changed. Make a copy to change it.
          </p>
        ) : !managedHere ? (
          <p className="text-xs text-muted-foreground">
            Every workspace shares this role, so it’s changed in the organization’s Roles. Make a
            copy to change it for this workspace only.
          </p>
        ) : uses.length > 0 ? (
          <p className="text-xs text-muted-foreground">
            To delete this role, first remove its role assignments.
          </p>
        ) : (
          <ConfirmRemoval
            label="Delete role"
            title={'Delete ' + role.name + '?'}
            onConfirm={remove}
          >
            Nobody has it, so nobody loses access.
          </ConfirmRemoval>
        )}
      </div>
    </SidePanel>
  )
}
