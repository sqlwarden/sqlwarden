import { useId, useState } from 'react'
import { SearchableCombobox } from '#/components/SearchableCombobox'
import { SearchInput } from '#/components/SearchInput'
import { Button } from '#/components/ui/button'
import { Input } from '#/components/ui/input'
import { Switch } from '#/components/ui/switch'
import { Icon } from '#/lib/icons'
import { cn } from '#/lib/utils'
import { findRole, everyWorkspace, fitsRole, plural, rolesIn, type Role } from './accessData'
import type { AccessContext } from './AccessParts'
import type { SubPage } from './navigation'
import { expand, permissionGroups, permissions, surprises } from './permissions'
import { ConfirmDialog } from './SidePanel'

const inOrder = (keys: string[]) =>
  permissions.map((p) => p.key).filter((key) => keys.includes(key))
const same = (a: string[], b: string[]) => inOrder(a).join() === inOrder(b).join()

export function RoleEditorPage({
  scope,
  context,
  sub,
  close,
}: {
  /** The workspace the role belongs to, '*' for one they all share, or empty for an organization role. */
  scope: string
  context: AccessContext
  sub: SubPage
  /** Goes back to the list, with this role open when one was saved. */
  close: (saved?: string) => void
}) {
  const { state, update } = context
  const available = permissions.filter((p) => !p.ownerOnly && fitsRole(p, scope === ''))
  const allowed = (keys: string[]) =>
    inOrder(keys).filter((key) => available.some((p) => p.key === key))
  const roles = rolesIn(state, scope)
  const original = sub.role ? findRole(state, sub.role, scope) : undefined
  const source = sub.copyOf ? findRole(state, sub.copyOf, scope) : undefined
  const startingName = original?.name ?? (source ? source.name + ' copy' : '')
  const startingKeys = allowed((original ?? source)?.permissions ?? [])
  const [name, setName] = useState(startingName)
  const [description, setDescription] = useState((original ?? source)?.description ?? '')
  const [chosen, setChosen] = useState(startingKeys)
  const [search, setSearch] = useState('')
  const [error, setError] = useState('')
  const [leaving, setLeaving] = useState(false)
  const id = useId()
  const query = search.trim().toLowerCase()
  const held = expand(chosen)
  const matches = available.filter((p) =>
    (p.key + ' ' + p.label + ' ' + p.help).toLowerCase().includes(query),
  )
  // A shared role must not take a name that a single workspace already uses.
  const others = (
    scope === everyWorkspace ? state.roles.filter((r) => r.workspace !== null) : roles
  ).filter((r) => r !== original)
  const twin =
    chosen.length > 0
      ? others.find((r) => !r.only && same(allowed(r.permissions), chosen))
      : undefined
  const inScope = (at: string) =>
    scope === everyWorkspace ? at !== '' : at.split('/')[0] === scope
  const uses = original
    ? state.assignments.filter((a) => a.role === original.name && inScope(a.at)).length
    : 0
  const changed =
    name.trim() !== startingName ||
    !same(chosen, startingKeys) ||
    description.trim() !== ((original ?? source)?.description ?? '')

  function toggle(key: string, on: boolean) {
    const requires = ['conn:dml', 'conn:ddl'].includes(key)
      ? 'conn:dql'
      : available.find((p) => p.key === key)?.requires
    setChosen(
      inOrder(
        on ? [...chosen, key, ...(requires ? [requires] : [])] : chosen.filter((x) => x !== key),
      ),
    )
  }

  function save() {
    const next = name.trim()
    if (!next) return setError('Give the role a name.')
    if (others.some((r) => r.name.toLowerCase() === next.toLowerCase()))
      return setError('There’s already a role with that name.')
    const role: Role = {
      ...original,
      name: next,
      builtin: false,
      workspace: scope || null,
      description: description.trim() || undefined,
      permissions: chosen,
    }
    update((s) =>
      original
        ? {
            ...s,
            roles: s.roles.map((r) => (r === original ? role : r)),
            assignments: s.assignments.map((a) =>
              a.role === original.name && inScope(a.at) ? { ...a, role: next } : a,
            ),
          }
        : { ...s, roles: [...s.roles, role] },
    )
    close(next)
  }

  return (
    <form
      noValidate
      className="min-h-0 flex-1 overflow-auto"
      onSubmit={(e) => {
        e.preventDefault()
        save()
      }}
    >
      <div className="mx-auto grid max-w-5xl gap-x-10 gap-y-8 px-5 py-7 sm:px-7 lg:grid-cols-[minmax(0,1fr)_18rem]">
        <div className="grid min-w-0 content-start gap-7 text-sm">
          <div>
            <h1 className="font-heading text-2xl font-semibold tracking-tight">{sub.label}</h1>
            <p className="mt-1 text-muted-foreground">
              {scope === ''
                ? 'For running the organization. To reach data, make a workspace role instead. You can assign one to all workspaces.'
                : scope === everyWorkspace
                  ? 'For reaching data. Assign it to all workspaces at once, or use it in any one of them.'
                  : 'For reaching data. This role only works inside ' + scope + '.'}
            </p>
          </div>
          <div className="grid max-w-sm gap-2">
            <label htmlFor={id} className="font-medium">
              Name
            </label>
            <Input
              id={id}
              autoFocus
              className="h-9 text-sm"
              placeholder="Report writer"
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
          <div className="grid max-w-xl gap-2">
            <label htmlFor={id + 'about'} className="font-medium">
              Description
            </label>
            <Input
              id={id + 'about'}
              className="h-9 text-sm"
              placeholder="What it’s for, and who should have it"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
            />
            <p className="text-xs text-muted-foreground">
              People see this when they choose a role.
            </p>
          </div>
          {!original && (
            <div>
              <h2 className="font-medium">Start from a role</h2>
              <p className="mt-0.5 mb-2 text-xs text-muted-foreground">
                Copies its permissions, replacing the ones below.
              </p>
              <div className="flex flex-wrap items-center gap-1.5">
                {[
                  { name: 'Nothing', permissions: [] },
                  ...roles.filter((r) => r.builtin && r.permissions.length > 1),
                ].map((r) => (
                  <button
                    key={r.name}
                    type="button"
                    aria-pressed={same(allowed(r.permissions), chosen)}
                    title={plural(r.permissions.length, 'permission')}
                    onClick={() => setChosen(allowed(r.permissions))}
                    className="h-8 rounded-lg border px-3 text-xs whitespace-nowrap text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring aria-pressed:border-primary aria-pressed:bg-primary/5 aria-pressed:text-foreground"
                  >
                    {r.name}
                  </button>
                ))}
                {roles.some((r) => !r.builtin) && (
                  <SearchableCombobox
                    className="h-8 w-44"
                    ariaLabel="Copy one of your roles"
                    placeholder="One of your roles"
                    searchPlaceholder="Search your roles"
                    value={null}
                    items={roles
                      .filter((r) => !r.builtin)
                      .map((r) => ({
                        value: r.name,
                        label: r.name,
                        sublabel: r.description ?? plural(r.permissions.length, 'permission'),
                      }))}
                    onValueChange={(item) => {
                      const role = roles.find((r) => r.name === item?.value)
                      if (role) setChosen(allowed(role.permissions))
                    }}
                  />
                )}
              </div>
            </div>
          )}
          <SearchInput
            className="w-full"
            value={search}
            onValueChange={setSearch}
            onClear={() => setSearch('')}
            placeholder="Find a permission, such as conn:ddl"
          />
          {matches.length === 0 && <p className="text-muted-foreground">No permission matches.</p>}
          {permissionGroups.map((group) => {
            const shown = matches.filter((p) => p.group === group)
            const keys = available
              .filter((p) => p.group === group && p.key !== 'conn:execute')
              .map((p) => p.key)
            const every = keys.every((key) => held.has(key))
            return (
              shown.length > 0 && (
                <section key={group} aria-label={group}>
                  <div className="mb-1.5 flex items-center justify-between">
                    <h2 className="font-medium">{group}</h2>
                    {!query && (
                      <Button
                        type="button"
                        variant="ghost"
                        className="text-muted-foreground"
                        aria-label={(every ? 'Turn off all: ' : 'Turn on all: ') + group}
                        onClick={() =>
                          setChosen(
                            inOrder(
                              every
                                ? chosen.filter(
                                    (key) => available.find((p) => p.key === key)?.group !== group,
                                  )
                                : [...chosen, ...keys],
                            ),
                          )
                        }
                      >
                        {every ? 'Turn off all' : 'Turn on all'}
                      </Button>
                    )}
                  </div>
                  <div className="divide-y rounded-xl border">
                    {shown.map((p) => {
                      const included = held.has(p.key) && !chosen.includes(p.key)
                      return (
                        <div key={p.key} className="flex items-center gap-4 px-4 py-2.5">
                          <label htmlFor={id + p.key} className="min-w-0 flex-1 cursor-pointer">
                            {p.label}
                            <span className="block text-xs text-muted-foreground">
                              {included ? 'Already included in conn:execute' : p.help}
                            </span>
                          </label>
                          <span className="hidden font-mono text-xs text-muted-foreground sm:block">
                            {p.key}
                          </span>
                          <Switch
                            id={id + p.key}
                            checked={held.has(p.key)}
                            disabled={included}
                            onCheckedChange={(on) => toggle(p.key, on)}
                          />
                        </div>
                      )
                    })}
                  </div>
                </section>
              )
            )
          })}
        </div>
        <aside
          aria-label="Summary"
          className="sticky bottom-0 -mx-5 self-start border-t bg-card px-5 py-4 text-sm sm:-mx-7 sm:px-7 lg:top-7 lg:bottom-auto lg:mx-0 lg:rounded-xl lg:border lg:p-5"
        >
          <p aria-live="polite" className="font-medium">
            {chosen.length
              ? plural(chosen.length, 'permission')
              : 'Switch on at least one permission.'}
          </p>
          {surprises(chosen).map((note) => (
            <p key={note} className="mt-2 text-xs text-amber-700 dark:text-amber-300">
              {note}
            </p>
          ))}
          {twin && (
            <p className="mt-2 text-xs text-muted-foreground">
              Same as {twin.name}. You could use that instead.
            </p>
          )}
          {uses > 0 && changed && (
            <p className="mt-2 text-xs text-muted-foreground">
              Changes access everywhere it’s been given ({plural(uses, 'time')}).
            </p>
          )}
          {chosen.length > 0 && (
            <ul
              className="mt-4 hidden max-h-72 overflow-auto lg:block"
              tabIndex={0}
              aria-label="Chosen permissions"
            >
              {available
                .filter((p) => chosen.includes(p.key))
                .map((p) => (
                  <li key={p.key} className="flex items-center gap-2 py-0.5">
                    <span
                      className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground"
                      title={p.label}
                    >
                      {p.key}
                    </span>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      className="text-muted-foreground"
                      aria-label={'Turn off ' + p.key}
                      onClick={() => toggle(p.key, false)}
                    >
                      <Icon name="cancel-01" />
                    </Button>
                  </li>
                ))}
            </ul>
          )}
          <div className="mt-4 flex gap-2">
            <Button type="submit" size="lg" className="flex-1" disabled={chosen.length === 0}>
              {original ? 'Save' : 'Create role'}
            </Button>
            <Button
              type="button"
              size="lg"
              variant="ghost"
              className={cn('flex-1')}
              onClick={() => (changed ? setLeaving(true) : close())}
            >
              Cancel
            </Button>
          </div>
        </aside>
      </div>
      {leaving && (
        <ConfirmDialog
          title="Leave without saving?"
          action="Leave"
          onConfirm={() => close()}
          close={() => setLeaving(false)}
        >
          What you changed on this page will be lost.
        </ConfirmDialog>
      )}
    </form>
  )
}
