import { useState, type ReactNode } from 'react'
import { PaginationFooter } from '#/components/PaginationFooter'
import { SearchableCombobox } from '#/components/SearchableCombobox'
import { Button } from '#/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '#/components/ui/select'
import { Icon } from '#/lib/icons'
import { cn } from '#/lib/utils'
import type { AccessContext } from './AccessParts'
import { plural, type AccessState, type Subject } from './accessData'

/** One page of a list, with a footer that only shows once the list outgrows a page. */
export function usePages<T>(items: T[], label: string, resetKey: string) {
  const [size, setSize] = useState(25)
  const [current, setCurrent] = useState({ page: 1, resetKey })
  const pageCount = Math.max(1, Math.ceil(items.length / size))
  const page = current.resetKey === resetKey ? Math.min(current.page, pageCount) : 1
  const footer = items.length > 10 && (
    <div className="mt-3">
      <PaginationFooter
        itemLabel={label}
        page={page}
        pageCount={pageCount}
        pageSize={size}
        total={items.length}
        onPageChange={(next) => setCurrent({ page: next, resetKey })}
        onPageSizeChange={(next) => {
          setSize(next)
          setCurrent({ page: 1, resetKey })
        }}
      />
    </div>
  )
  return { page, rows: items.slice((page - 1) * size, page * size), footer }
}

export function Filter({
  label,
  value,
  options,
  onChange,
}: {
  label: string
  value: string
  options: string[]
  onChange: (value: string) => void
}) {
  const items = ['Any', ...options].map((option) => ({
    value: option,
    label: label + ': ' + (option === 'Any' ? 'any' : option),
  }))
  if (options.length > 12) {
    return (
      <SearchableCombobox
        className="w-auto max-w-64 min-w-36"
        ariaLabel={label}
        placeholder={label}
        searchPlaceholder="Type to find one"
        items={items.map((item) => ({ value: item.value, label: item.value }))}
        value={items.find((item) => item.value === value) ?? null}
        onValueChange={(item) => onChange(item?.value ?? 'Any')}
      />
    )
  }
  return (
    <Select
      items={items}
      value={value}
      onValueChange={(next) => {
        if (next) onChange(next)
      }}
    >
      <SelectTrigger aria-label={label}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {items.map((item) => (
          <SelectItem key={item.value} value={item.value}>
            {item.value}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

export function GroupBy({
  value,
  options,
  onChange,
}: {
  value: string
  options: string[]
  onChange: (value: string) => void
}) {
  const items = ['Nothing', ...options].map((option) => ({
    value: option,
    label: 'Group by: ' + option.toLowerCase(),
  }))
  return (
    <Select
      items={items}
      value={value}
      onValueChange={(next) => {
        if (next) onChange(next)
      }}
    >
      <SelectTrigger aria-label="Group by">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {items.map((item) => (
          <SelectItem key={item.value} value={item.value}>
            {item.value}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

/** A group in a ListCard that folds down to its heading. */
export function ListGroup({
  title,
  count,
  mark,
  open,
  onToggle,
  action,
  children,
}: {
  title: string
  count: number
  mark?: ReactNode
  open: boolean
  onToggle: () => void
  action?: ReactNode
  children: ReactNode
}) {
  return (
    <section aria-label={title} className="border-b last:border-b-0">
      <h2
        className={cn('list-head flex h-11 items-center bg-card pr-2 text-sm', open && 'border-b')}
      >
        <button
          aria-expanded={open}
          onClick={onToggle}
          className="flex h-full min-w-0 flex-1 items-center gap-2.5 px-4 text-left hover:bg-muted/40 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring"
        >
          <Icon
            name="chevron-right"
            size={14}
            className={cn(
              'shrink-0 text-muted-foreground transition-transform motion-reduce:transition-none',
              open && 'rotate-90',
            )}
          />
          {mark}
          <span className="truncate font-medium">{title}</span>
          <span className="text-xs font-normal text-muted-foreground tabular-nums">{count}</span>
        </button>
        {action}
      </h2>
      {open && children}
    </section>
  )
}

export function Segments<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string
  options: { id: T; text: string; count: number }[]
  value: T
  onChange: (value: T) => void
}) {
  return (
    <div role="group" aria-label={label} className="flex gap-5 border-b text-sm">
      {options.map((option) => (
        <button
          key={option.id}
          type="button"
          aria-pressed={value === option.id}
          onClick={() => onChange(option.id)}
          className="-mb-px flex h-9 items-center gap-1.5 whitespace-nowrap border-b-2 border-transparent text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring aria-pressed:border-foreground aria-pressed:font-medium aria-pressed:text-foreground"
        >
          {option.text}
          <span className="text-xs font-normal text-muted-foreground tabular-nums">
            {option.count.toLocaleString('en-US')}
          </span>
        </button>
      ))}
    </div>
  )
}

const shownAtOnce = 20

/** Searches people and teams without rendering thousands of options. */
export function SubjectPicker({
  label,
  placeholder,
  choices,
  state,
  value = null,
  id,
  emptyMessage,
  blocked,
  onPick,
}: {
  label: string
  placeholder: string
  choices: Subject[]
  state: AccessState
  value?: Subject | null
  id?: string
  emptyMessage?: string
  /** Why a choice can’t be picked, when it can’t. */
  blocked?: (choice: Subject) => string | undefined
  onPick: (choice: Subject) => void
}) {
  const [query, setQuery] = useState('')
  const wanted = query.trim().toLowerCase()
  const found = choices.filter((c) =>
    (c.name + ' ' + (c.kind === 'person' ? c.detail : '')).toLowerCase().includes(wanted),
  )
  return (
    <SearchableCombobox
      id={id}
      ariaLabel={label}
      placeholder={placeholder}
      searchPlaceholder={
        state.people.length > shownAtOnce ? 'Type a name to search everyone' : 'Search'
      }
      emptyMessage={wanted ? 'No matches found.' : emptyMessage}
      onSearchChange={setQuery}
      value={value ? { value: value.id, label: value.name } : null}
      items={found.slice(0, shownAtOnce).map((c) => ({
        value: c.id,
        label: c.name,
        sublabel:
          c.kind === 'team'
            ? 'Team · ' + plural(c.members?.length ?? 0, 'person', 'people')
            : c.detail,
        disabledReason: blocked?.(c),
      }))}
      onValueChange={(item) => {
        const choice = choices.find((c) => c.id === item?.value)
        if (choice) onPick(choice)
      }}
    />
  )
}

/** Says how fresh the directory is, and gets loud only when it stops working. */
export function DirectoryNotice({ context }: { context: AccessContext }) {
  const directory = context.state.directory
  if (!directory?.failing) return null
  return (
    <div
      role="status"
      className="mt-6 flex flex-wrap items-center gap-x-4 gap-y-3 rounded-xl border border-amber-500/40 bg-amber-500/10 px-4 py-3 text-sm"
    >
      <Icon
        name="alert-triangle"
        size={18}
        className="shrink-0 text-amber-700 dark:text-amber-300"
      />
      <p className="min-w-60 flex-1">
        <span className="font-medium">Your directory hasn’t synced since {directory.synced}.</span>{' '}
        People removed there may still have access here. If it’s urgent, suspend them yourself.
      </p>
      <Button variant="outline" size="lg" onClick={() => context.go('Identity providers')}>
        Check connection
      </Button>
    </div>
  )
}

export function pageSummary(state: AccessState, text: string) {
  return (
    text +
    (state.directory && !state.directory.failing
      ? ' · Directory synced ' + state.directory.synced
      : '')
  )
}

/**
 * A list that scrolls on its own, so the page title, filters, and page numbers
 * stay put. Give it a new key per page of rows, so that each one starts at the top.
 */
export function ListCard({
  label,
  head,
  children,
}: {
  label: string
  head?: ReactNode
  children: ReactNode
}) {
  return (
    <div
      role="region"
      aria-label={label}
      tabIndex={0}
      className="list-card mt-4 rounded-xl border bg-card focus-visible:outline-2 focus-visible:outline-ring"
    >
      {head && (
        <div
          aria-hidden="true"
          className="list-head flex h-9 items-center gap-4 border-b bg-card px-4 text-xs font-medium text-muted-foreground"
        >
          {head}
        </div>
      )}
      {children}
    </div>
  )
}
