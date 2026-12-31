import { useId, useState } from 'react'
import { DriverBadge } from '#/components/ide/DriverBadge'
import { SearchInput } from '#/components/SearchInput'
import { Button } from '#/components/ui/button'
import { Checkbox } from '#/components/ui/checkbox'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '#/components/ui/select'
import { findFrontendEngine } from '#/components/ide/engines/registry'
import { cn } from '#/lib/utils'
import { Filter, Segments } from './ListParts'
import {
  agentsSupported,
  hasReadOnlyGap,
  levels,
  rank,
  type AgentConnection,
  type Choices,
  type LevelId,
} from './agentData'

const shownAtOnce = 50

/** Chooses connections for an agent, and what it may do on each one. */
export function ConnectionPicker({
  connections,
  value,
  onChange,
  readOnly,
}: {
  connections: AgentConnection[]
  value: Choices
  onChange: (value: Choices) => void
  /** The organization keeps every agent to reading. */
  readOnly: boolean
}) {
  const [show, setShow] = useState<'all' | 'chosen'>(
    // Earlier choices could be far down a long list.
    Object.keys(value).length > 0 ? 'chosen' : 'all',
  )
  const [search, setSearch] = useState('')
  const [workspace, setWorkspace] = useState('Any')
  const [limit, setLimit] = useState(shownAtOnce)
  const query = search.trim().toLowerCase()
  const chosen = connections.filter((c) => value[c.key])
  const found = (show === 'all' ? connections : chosen).filter(
    (c) =>
      (workspace === 'Any' || c.workspace === workspace) &&
      [c.name, c.environment.name, c.workspace, findFrontendEngine(c.driver)?.label]
        .join(' ')
        .toLowerCase()
        .includes(query),
  )
  const rows = found.slice(0, limit)
  const workspaces = [...new Set(connections.map((c) => c.workspace))]

  function set(key: string, level: LevelId | undefined) {
    const next = { ...value }
    if (level) next[key] = level
    else delete next[key]
    onChange(next)
  }

  return (
    <div>
      <Segments
        label="Show connections"
        value={show}
        onChange={(next) => {
          setShow(next)
          setSearch('')
          setWorkspace('Any')
          setLimit(shownAtOnce)
        }}
        options={[
          { id: 'all', text: 'All', count: connections.length },
          { id: 'chosen', text: 'Chosen', count: chosen.length },
        ]}
      />
      {connections.length > 8 && show === 'all' && (
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <SearchInput
            className="min-w-44 flex-1"
            value={search}
            onValueChange={(next) => {
              setSearch(next)
              setLimit(shownAtOnce)
            }}
            onClear={() => setSearch('')}
            placeholder="Search connections"
          />
          {workspaces.length > 1 && (
            <Filter
              label="Workspace"
              value={workspace}
              options={workspaces}
              onChange={(next) => {
                setWorkspace(next)
                setLimit(shownAtOnce)
              }}
            />
          )}
        </div>
      )}
      <div
        role="region"
        aria-label="Connections"
        tabIndex={0}
        className="mt-3 max-h-80 overflow-auto overscroll-contain rounded-xl border focus-visible:outline-2 focus-visible:outline-ring"
      >
        {rows.length === 0 && (
          <p className="px-4 py-8 text-center text-sm text-muted-foreground">
            {show === 'chosen' ? 'Nothing chosen yet.' : 'No connections match.'}
          </p>
        )}
        {workspaces.map((name) => {
          const inside = rows.filter((c) => c.workspace === name)
          return (
            inside.length > 0 && (
              <section key={name} aria-label={name} className="border-b last:border-b-0">
                <h3 className="sticky top-0 z-10 border-b bg-muted px-4 py-1.5 text-xs font-medium">
                  {name}
                </h3>
                <ul className="divide-y">
                  {inside.map((c) => (
                    <PickerRow
                      key={c.key}
                      connection={c}
                      level={value[c.key]}
                      readOnly={readOnly}
                      onChange={(level) => set(c.key, level)}
                    />
                  ))}
                </ul>
              </section>
            )
          )
        })}
        {found.length > rows.length && (
          <div className="p-2">
            <Button
              type="button"
              variant="ghost"
              className="w-full"
              onClick={() => setLimit(limit + shownAtOnce)}
            >
              Show more ({found.length - rows.length} left)
            </Button>
          </div>
        )}
      </div>
    </div>
  )
}

function PickerRow({
  connection: c,
  level,
  readOnly,
  onChange,
}: {
  connection: AgentConnection
  level?: LevelId
  readOnly: boolean
  onChange: (level: LevelId | undefined) => void
}) {
  const id = useId()
  const supported = agentsSupported(c)
  const engine = findFrontendEngine(c.driver)?.label ?? c.driver
  const most = Math.min(rank(c.most), readOnly ? rank('read') : levels.length)
  const offered = levels.filter((option) => rank(option.id) <= most)
  return (
    <li className={cn('px-4 py-2.5', level && 'bg-primary/5')}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <label
          htmlFor={id}
          className={cn(
            'flex min-w-0 flex-1 basis-44 items-center gap-3',
            supported ? 'cursor-pointer' : 'text-muted-foreground',
          )}
        >
          <Checkbox
            id={id}
            checked={level !== undefined}
            disabled={!supported}
            onCheckedChange={(on) => onChange(on ? 'read' : undefined)}
          />
          <span className={cn('shrink-0', !supported && 'opacity-50')}>
            <DriverBadge driver={c.driver} size="sm" />
          </span>
          <span className="min-w-0">
            <span className="block truncate text-sm">{c.name}</span>
            <span className="block truncate text-xs text-muted-foreground">
              <span className={cn(supported && c.environment.text)}>{c.environment.name}</span>
              {!supported && ' · Agents can’t use ' + engine + ' yet'}
            </span>
          </span>
        </label>
        {level && (
          <Select
            items={offered.map((option) => ({ value: option.id, label: option.label }))}
            value={level}
            onValueChange={(next) => {
              if (next) onChange(next)
            }}
          >
            <SelectTrigger
              className="ml-7 w-36 sm:ml-0"
              aria-label={'What it may do on ' + c.name + ', ' + c.environment.name}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent
              className="w-80 max-w-[calc(100vw-2rem)]"
              align="end"
              alignItemWithTrigger={false}
            >
              {offered.map((option) => (
                <SelectItem key={option.id} value={option.id} className="py-1.5">
                  <span className="grid">
                    <span>
                      {option.label}
                      <span className="text-muted-foreground"> · {option.help}</span>
                    </span>
                    <span className="font-mono text-[0.6875rem] text-muted-foreground">
                      {option.keys.join(' ')}
                    </span>
                  </span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </div>
      {level && hasReadOnlyGap(c) && rank(level) <= rank('read') && (
        <p className="mt-1.5 ml-7 text-xs text-amber-700 dark:text-amber-300">
          On {engine}, a query can still change data through a function or a view. Use a database
          login that can only read.
        </p>
      )}
    </li>
  )
}
