import { useId, useState } from 'react'
import { EmptyState } from '#/components/EmptyState'
import { DriverBadge } from '#/components/ide/DriverBadge'
import { findFrontendEngine } from '#/components/ide/engines/registry'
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
import { PlaceAccess, type AccessContext } from './AccessParts'
import type { PageState } from './ConnectionsPage'
import { Filter, ListCard, usePages } from './ListParts'
import type { Go, PageFilter } from './navigation'
import { ListError, ListLoading } from './PageStates'
import {
  environmentColors,
  sampleConnections,
  type SampleEnvironment,
  type SampleWorkspace,
} from './sampleData'
import { ConfirmRemoval, PanelSection, SidePanel } from './SidePanel'

const logosShown = 5
const connectionsShown = 5

function engineLabel(driver: string) {
  return findFrontendEngine(driver)?.label ?? driver
}

export function EnvironmentsPage({
  workspace,
  items,
  setItems,
  context,
  state,
  filter,
  go,
}: {
  workspace: SampleWorkspace
  items: SampleEnvironment[]
  setItems: (items: SampleEnvironment[]) => void
  context: AccessContext
  state: PageState
  filter?: PageFilter
  go: Go
}) {
  const [selectedId, setSelectedId] = useState<string | null>(filter?.environment ?? null)
  const [search, setSearch] = useState('')
  const [contains, setContains] = useState('Any')
  const [editing, setEditing] = useState<SampleEnvironment | 'new' | null>(null)
  const manage = state !== 'View only'
  const ready = state === 'Ready' || state === 'View only'
  const shown = state === 'Empty' ? [] : items
  const connections = sampleConnections(workspace)
  const inside = (id: string) => connections.filter((c) => c.environment.name === id)
  const query = search.trim().toLowerCase()
  const found = shown
    .filter((item) => {
      const mine = inside(item.id)
      return (
        (item.name + ' ' + item.description).toLowerCase().includes(query) &&
        (contains === 'Any' ||
          (contains === 'No connections'
            ? mine.length === 0
            : mine.some((c) => engineLabel(c.driver) === contains)))
      )
    })
    .sort((a, b) => a.name.localeCompare(b.name))
  const { page, rows, footer } = usePages(found, 'environments', query + contains)
  const selected = ready ? items.find((item) => item.id === selectedId) : undefined
  const create = (
    <Button size="lg" onClick={() => setEditing('new')}>
      <Icon name="plus-sign" /> Create environment
    </Button>
  )

  return (
    <div className="relative flex min-h-0 flex-1">
      <div className="list-page min-w-0 flex-1 overflow-auto">
        <div className="list-body mx-auto max-w-5xl px-5 py-7 sm:px-7">
          <div className="flex flex-wrap items-end gap-4">
            <div className="min-w-56 flex-1">
              <h1 className="font-heading text-2xl font-semibold tracking-tight">Environments</h1>
              <p className="mt-1 text-sm text-muted-foreground">
                Group connections, and give access to the whole group at once.
              </p>
            </div>
            {manage && state !== 'Loading' && shown.length > 0 && create}
          </div>
          {state === 'Loading' && <ListLoading label="environments" />}
          {state === 'Error' && <ListError message="Environments didn’t load" />}
          {(ready || state === 'Empty') && shown.length === 0 && (
            <EmptyState
              icon="server-stack-01"
              message="No environments yet"
              description="Most teams start with Production and Staging. Every connection belongs to one."
              action={create}
            />
          )}
          {ready && shown.length > 0 && (
            <>
              <div className="mt-6 flex flex-wrap items-center gap-2">
                <SearchInput
                  className="w-full sm:w-64"
                  value={search}
                  onValueChange={setSearch}
                  onClear={() => setSearch('')}
                  placeholder="Search environments"
                />
                <Filter
                  label="Contains"
                  value={contains}
                  options={[...new Set(connections.map((c) => engineLabel(c.driver)))]
                    .sort()
                    .concat('No connections')}
                  onChange={setContains}
                />
              </div>
              {rows.length === 0 ? (
                <EmptyState
                  icon="search-01"
                  message="No environments match"
                  action={
                    <Button
                      size="lg"
                      variant="outline"
                      onClick={() => {
                        setSearch('')
                        setContains('Any')
                      }}
                    >
                      Clear filters
                    </Button>
                  }
                />
              ) : (
                <ListCard
                  key={page}
                  label="Environments"
                  head={
                    <>
                      <span className="flex-1">Name</span>
                      <span className="hidden w-40 sm:block">Database types</span>
                      <span className="w-24 text-right">Connections</span>
                    </>
                  }
                >
                  <ul className="divide-y">
                    {rows.map((item) => {
                      const mine = inside(item.id)
                      const drivers = [...new Set(mine.map((c) => c.driver))]
                      return (
                        <li
                          key={item.id}
                          className={cn(
                            'relative flex min-h-14 items-center gap-4 px-4 py-2 hover:bg-muted/40',
                            selectedId === item.id && 'bg-muted/60',
                          )}
                        >
                          <div className="flex min-w-0 flex-1 items-center gap-3">
                            <Icon
                              name="server-stack-01"
                              size={20}
                              className={cn('shrink-0', environmentColors[item.color].text)}
                            />
                            <div className="min-w-0">
                              <button
                                aria-expanded={selectedId === item.id}
                                onClick={() => setSelectedId(item.id)}
                                className="block max-w-full truncate text-left text-sm font-medium outline-none after:absolute after:inset-0 focus-visible:after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset"
                              >
                                {item.name}
                              </button>
                              {item.description && (
                                <div className="truncate text-xs text-muted-foreground">
                                  {item.description}
                                </div>
                              )}
                            </div>
                          </div>
                          <span
                            className="hidden w-40 items-center gap-1.5 sm:flex"
                            title={drivers.map(engineLabel).join(', ')}
                          >
                            {drivers.slice(0, logosShown).map((driver) => (
                              <DriverBadge key={driver} driver={driver} size="sm" />
                            ))}
                            {drivers.length > logosShown && (
                              <span className="text-xs text-muted-foreground">
                                +{drivers.length - logosShown}
                              </span>
                            )}
                          </span>
                          <span className="w-24 text-right text-sm text-muted-foreground tabular-nums">
                            {mine.length}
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
        <EnvironmentPanel
          key={selected.id}
          item={selected}
          workspace={workspace}
          connections={inside(selected.id)}
          context={context}
          manage={manage}
          go={go}
          close={() => setSelectedId(null)}
          edit={() => setEditing(selected)}
          remove={() => {
            setItems(items.filter((item) => item.id !== selected.id))
            setSelectedId(null)
          }}
        />
      )}
      {editing && (
        <EnvironmentDialog
          item={editing === 'new' ? null : editing}
          others={items.filter((item) => item !== editing)}
          close={() => setEditing(null)}
          save={(fields) => {
            if (editing === 'new') {
              const id = fields.name
              setItems([...items, { id, ...fields }])
              setSelectedId(id)
            } else
              setItems(
                items.map((item) => (item.id === editing.id ? { ...item, ...fields } : item)),
              )
            setEditing(null)
          }}
        />
      )}
    </div>
  )
}

function EnvironmentPanel({
  item,
  workspace,
  connections,
  context,
  manage,
  go,
  close,
  edit,
  remove,
}: {
  item: SampleEnvironment
  workspace: SampleWorkspace
  connections: ReturnType<typeof sampleConnections>
  context: AccessContext
  manage: boolean
  go: Go
  close: () => void
  edit: () => void
  remove: () => void
}) {
  const at = workspace.name + '/' + item.id
  return (
    <SidePanel
      title={item.name}
      subtitle={item.description || 'Environment in ' + workspace.name}
      close={close}
      mark={
        <Icon
          name="server-stack-01"
          size={24}
          className={cn('mt-0.5 shrink-0', environmentColors[item.color].text)}
        />
      }
    >
      <PanelSection title="Connections">
        {connections.length === 0 && (
          <p className="text-sm text-muted-foreground">Nothing here yet.</p>
        )}
        <ul className="divide-y">
          {connections.slice(0, connectionsShown).map((c) => (
            <li key={c.id} className="flex min-h-10 items-center gap-3 py-1.5">
              <DriverBadge driver={c.driver} size="sm" />
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm">{c.name}</span>
                <span className="block truncate font-mono text-xs text-muted-foreground">
                  {c.host}
                </span>
              </span>
            </li>
          ))}
        </ul>
        <div className="mt-3 flex gap-2">
          {connections.length > 0 && (
            <Button
              size="lg"
              variant="outline"
              className="flex-1"
              onClick={() =>
                go('Connections', workspace.name, { filter: { environment: item.id } })
              }
            >
              {connections.length > connectionsShown
                ? 'See all ' + connections.length
                : 'Open in Connections'}
            </Button>
          )}
          {manage && (
            <Button
              size="lg"
              variant="outline"
              className="flex-1"
              onClick={() => go('Add connection', workspace.name)}
            >
              <Icon name="plus-sign" /> Add connection
            </Button>
          )}
        </div>
      </PanelSection>
      {manage && (
        <PanelSection title="Who can use these connections">
          <PlaceAccess at={at} context={context} />
          <Button
            size="lg"
            variant="outline"
            className="mt-4 w-full"
            onClick={() => context.assign({ at })}
          >
            Assign role
          </Button>
        </PanelSection>
      )}
      {manage && (
        <div className="grid gap-2 border-t pt-5">
          <Button size="lg" variant="outline" onClick={edit}>
            Edit
          </Button>
          {connections.length > 0 ? (
            <p className="text-xs text-muted-foreground">
              To delete this environment, move or delete its connections first.
            </p>
          ) : (
            <ConfirmRemoval
              label="Delete environment"
              title={'Delete ' + item.name + '?'}
              onConfirm={remove}
            >
              Roles assigned on it are removed too. This can’t be undone.
            </ConfirmRemoval>
          )}
        </div>
      )}
    </SidePanel>
  )
}

function EnvironmentDialog({
  item,
  others,
  close,
  save,
}: {
  item: SampleEnvironment | null
  others: SampleEnvironment[]
  close: () => void
  save: (fields: Omit<SampleEnvironment, 'id'>) => void
}) {
  const [name, setName] = useState(item?.name ?? '')
  const [description, setDescription] = useState(item?.description ?? '')
  const unused = environmentColors.findIndex((_, i) => !others.some((o) => o.color === i))
  // Gray once every color is taken, so that a new one never looks like production by accident.
  const [color, setColor] = useState(
    item?.color ?? (unused === -1 ? environmentColors.length - 1 : unused),
  )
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
            if (!next) return setError('Enter a name.')
            if (others.some((o) => o.name.toLowerCase() === next.toLowerCase()))
              return setError('This workspace already has an environment with that name.')
            save({ name: next, description: description.trim(), color })
          }}
        >
          <DialogHeader>
            <DialogTitle>{item ? 'Edit ' + item.name : 'Create environment'}</DialogTitle>
            <DialogDescription>
              {item
                ? 'Access and connections stay as they are.'
                : 'You can add connections to it next.'}
            </DialogDescription>
          </DialogHeader>
          <div className="my-5 grid gap-5 text-sm">
            <div className="grid gap-2">
              <label htmlFor={id} className="font-medium">
                Name
              </label>
              <Input
                id={id}
                autoFocus
                className="h-9 text-sm"
                placeholder="Production"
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
            <div className="grid gap-2">
              <label htmlFor={id + 'about'} className="font-medium">
                Description <span className="font-normal text-muted-foreground">(optional)</span>
              </label>
              <Input
                id={id + 'about'}
                className="h-9 text-sm"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
            </div>
            <fieldset>
              <legend className="mb-2 font-medium">Color</legend>
              <div className="flex gap-1.5">
                {environmentColors.map((option, i) => (
                  <label
                    key={option.name}
                    title={option.name}
                    className="grid size-9 cursor-pointer place-items-center rounded-lg border border-transparent hover:bg-muted has-checked:border-foreground has-focus-visible:outline-2 has-focus-visible:outline-ring"
                  >
                    <input
                      type="radio"
                      name={id + 'color'}
                      className="sr-only"
                      checked={color === i}
                      onChange={() => setColor(i)}
                    />
                    <Icon name="server-stack-01" size={18} className={option.text} />
                    <span className="sr-only">{option.name}</span>
                  </label>
                ))}
              </div>
              <p className="mt-2 text-xs text-muted-foreground">
                Shown wherever this environment appears, so people notice when they’re in
                production.
              </p>
            </fieldset>
          </div>
          <DialogFooter>
            <Button type="button" size="lg" variant="ghost" onClick={close}>
              Cancel
            </Button>
            <Button type="submit" size="lg">
              {item ? 'Save' : 'Create environment'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
