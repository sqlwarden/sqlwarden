import { useState, type ReactNode } from 'react'
import { BrandMark } from '#/lib/brand/BrandMark'
import { Icon } from '#/lib/icons'
import { Tooltip, TooltipContent, TooltipTrigger } from '#/components/ui/tooltip'
import { cn } from '#/lib/utils'
import {
  account,
  all,
  home,
  isAt,
  isQuiet,
  organizationNav,
  workspaceLinks,
  workspaceNav,
  type Destination,
  type Go,
  type Place,
  type DesignSystem,
  type WorkspaceNav,
} from './navigation'
import { organizations, type Organization } from './sampleData'

export const surfaces: Record<DesignSystem, string> = {
  Current: 'bg-sidebar',
  'Quiet productivity': 'quiet-surface',
  'Quiet accent': 'quiet-surface quiet-accent',
  'Developer infrastructure': 'bg-sidebar',
  'Professional workstation': 'workstation-surface',
}

/** Row colors shared by the expanded sidebar and the icon rail. The quiet style uses .quiet-row. */
export function rowClass(style: DesignSystem, active: boolean) {
  const compact = style === 'Professional workstation'
  return cn(
    'flex w-full items-center -outline-offset-2 focus-visible:outline-2 focus-visible:outline-ring',
    compact ? 'h-7 rounded-sm text-xs' : 'h-9 rounded-md text-sm',
    !active && 'hover:bg-sidebar-accent hover:text-sidebar-accent-foreground',
    !active && style !== 'Current' && 'text-muted-foreground',
    active && 'bg-sidebar-accent font-medium text-sidebar-accent-foreground',
    active &&
      style === 'Developer infrastructure' &&
      'relative bg-primary/10 text-foreground before:absolute before:inset-y-2 before:left-0 before:w-0.5 before:rounded-full before:bg-primary',
    active && compact && 'bg-primary/15 text-foreground',
  )
}

type SidebarProps = {
  style: DesignSystem
  nav: WorkspaceNav
  org: Organization
  place: Place
  go: Go
}

export function Sidebar({
  style,
  nav,
  org,
  changeOrg,
  place,
  go,
  startSearch,
}: SidebarProps & {
  changeOrg: (org: Organization) => void
  startSearch: boolean
}) {
  const [search, setSearch] = useState<string | null>(startSearch ? '' : null)
  const quiet = isQuiet(style)
  const compact = style === 'Professional workstation'
  const upper = compact || style === 'Current'
  const open = place.workspace
  const switched = nav === 'Switch' && open !== null
  const { primary, groups } = switched ? workspaceNav(style, open) : organizationNav(style)
  const inside = open === null ? null : workspaceNav(style, open)
  const others = workspaceLinks(org).filter((link) => link.workspace !== open)
  const query = quiet ? search?.trim().toLowerCase() : ''
  const matches = (entry: Destination) => !query || entry.label.toLowerCase().includes(query)
  const found = [
    ...primary,
    ...groups.flatMap(([, items]) => items),
    ...(switched ? [] : others),
  ].some(matches)

  function item(target: Destination, shortcut = false) {
    const { label, icon, planned, page, workspace } = target
    const active = isAt(place, target)
    const key = workspace + label
    if (quiet) {
      return (
        <div key={key} className="quiet-row" data-selected={active || undefined}>
          <button
            aria-current={active ? 'page' : undefined}
            title={label}
            onClick={() => go(page, workspace)}
            className="flex h-full min-w-0 flex-1 items-center gap-2.5 px-2.5 text-left"
          >
            <Icon name={icon} size={17} strokeWidth={1.8} className="shrink-0" />
            <span className="truncate">{label}</span>
            {planned && <span className="ml-auto text-[10px] text-muted-foreground">Planned</span>}
          </button>
          {shortcut && (
            <button
              className="quiet-tool mr-1"
              title={'SQL editor · ' + label}
              aria-label={'SQL editor · ' + label}
              onClick={() => go('SQL editor', workspace)}
            >
              <Icon name="terminal" size={15} />
            </button>
          )}
        </div>
      )
    }
    return (
      <button
        key={key}
        type="button"
        aria-current={active ? 'page' : undefined}
        title={label}
        onClick={() => go(page, workspace)}
        className={cn('gap-2.5 px-2 text-left', rowClass(style, active))}
      >
        <Icon name={icon} size={compact ? 14 : 16} className="shrink-0" />
        <span className="flex-1 truncate">{label}</span>
        {planned && <span className="text-[10px] text-muted-foreground">Planned</span>}
      </button>
    )
  }

  function section(title: string, children: ReactNode, action?: ReactNode) {
    return (
      <div key={title} className={cn('relative', quiet ? 'mt-6' : compact ? 'mt-2' : 'mt-4')}>
        <details key={query ? 'filtered' : 'all'} open className="group">
          <summary
            className={cn(
              'mb-1 flex w-fit cursor-pointer list-none items-center gap-1 select-none [&::-webkit-details-marker]:hidden',
              quiet
                ? 'h-7 text-[0.8125rem] font-medium'
                : 'px-2 py-1 text-xs font-medium text-muted-foreground',
              upper && 'text-[10px] font-semibold tracking-wider uppercase',
            )}
          >
            {title}
            <Icon
              name="chevron-down"
              size={quiet ? 14 : 12}
              className="-rotate-90 text-muted-foreground group-open:rotate-0"
            />
          </summary>
          {children}
        </details>
        {action}
      </div>
    )
  }

  const visibleOthers = others.filter(matches)
  return (
    <nav
      aria-label="Organization"
      className={cn(
        'flex min-h-full flex-col text-sidebar-foreground',
        surfaces[style],
        quiet && 'quiet-sidebar',
      )}
    >
      {switched && (
        <button
          onClick={() => go(home.page)}
          className={cn(
            'flex items-center gap-1.5 text-left text-xs text-muted-foreground hover:text-foreground',
            quiet ? 'h-8 px-1.5' : compact ? 'px-2 pt-2' : 'px-4 pt-4',
          )}
        >
          <Icon name="arrow-left-01" size={14} />
          <span className="truncate">{org.name}</span>
        </button>
      )}
      <div
        className={cn(
          'flex items-center gap-2',
          quiet ? 'mb-5 h-10 pl-2.5' : 'px-4 pt-4 pb-2',
          compact && 'p-2',
        )}
      >
        <div className="relative flex min-w-0 flex-1 items-center">
          {switched ? (
            <Icon name="briefcase-01" size={18} className="mr-2.5 shrink-0" />
          ) : (
            !quiet && <BrandMark size={21} className="mr-2 shrink-0" />
          )}
          <span className="min-w-0 flex-1">
            {switched && (
              <span className="block text-[10px] leading-3 text-muted-foreground">Workspace</span>
            )}
            <select
              aria-label={switched ? 'Workspace' : 'Organization'}
              className="block w-full cursor-pointer appearance-none truncate bg-transparent pr-5 text-[0.9375rem] font-semibold tracking-tight [&_option]:bg-background"
              value={switched ? open : org.name}
              onChange={(e) => {
                if (switched) {
                  go('Overview', e.target.value)
                  return
                }
                const next = organizations.find((o) => o.name === e.target.value)
                if (next) changeOrg(next)
              }}
            >
              {(switched ? org.workspaces : organizations).map((o) => (
                <option key={o.name}>{o.name}</option>
              ))}
            </select>
          </span>
          <Icon
            name="chevron-down"
            size={15}
            className="pointer-events-none absolute right-0 text-muted-foreground"
          />
        </div>
        {quiet && (
          <>
            <button
              aria-label="Search navigation"
              aria-expanded={search !== null}
              className="quiet-tool"
              onClick={() => setSearch(search === null ? '' : null)}
            >
              <Icon name="search-01" size={18} />
            </button>
            <button
              aria-label="Account settings"
              title="Maya Chen · Account settings"
              onClick={() => go(account.page)}
              className="grid size-8 shrink-0 place-items-center rounded-full bg-card text-xs font-semibold shadow-xs"
            >
              MC
            </button>
          </>
        )}
      </div>
      {quiet && search !== null && (
        <input
          type="search"
          autoFocus
          aria-label="Filter navigation"
          placeholder="Find a page or workspace"
          className="mb-3 rounded-lg border bg-background p-2 text-sm"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Escape') setSearch(null)
          }}
        />
      )}
      <div className={cn(!quiet && 'p-2', compact && 'p-1')}>
        {primary.filter(matches).map((entry) => item(entry))}
        {query && !found && <p className="p-2 text-xs text-muted-foreground">No matches</p>}
        {!switched &&
          inside &&
          !query &&
          section(
            open ?? '',
            <div className={cn('ml-3 border-l', compact ? 'pl-1' : 'pl-1.5')}>
              {[...inside.primary, ...inside.groups.flatMap(([, items]) => items)].map((entry) =>
                item(entry),
              )}
            </div>,
            quiet ? (
              <button
                className="quiet-tool absolute top-0 right-0"
                title="Close workspace"
                aria-label="Close workspace"
                onClick={() => go(home.page)}
              >
                <Icon name="cancel-01" size={14} />
              </button>
            ) : undefined,
          )}
        {!switched &&
          visibleOthers.length > 0 &&
          section(
            open ? 'Other workspaces' : 'Workspaces',
            <>
              <div
                aria-label="Workspace shortcuts"
                role="group"
                className={cn(
                  'workspace-list -mx-1 px-1',
                  compact && 'workspace-list-compact',
                  open && !query && 'workspace-list-short',
                )}
              >
                {visibleOthers.map((entry) => item(entry, true))}
              </div>
              {!query && (
                <button
                  className={cn(
                    'w-full py-1.5 text-left text-xs text-muted-foreground hover:text-foreground',
                    quiet ? 'px-2.5' : 'px-2',
                  )}
                  onClick={() => go(all.page)}
                >
                  View all {org.workspaces.length} workspaces
                </button>
              )}
            </>,
            quiet ? (
              <button
                className="quiet-tool absolute top-0 right-0"
                aria-label="Create workspace"
                onClick={() => go('Create workspace')}
              >
                <Icon name="plus-sign" size={17} />
              </button>
            ) : undefined,
          )}
        {groups.map(
          ([title, items]) =>
            items.some(matches) &&
            section(
              title,
              items.filter(matches).map((entry) => item(entry)),
            ),
        )}
      </div>
      {!quiet && <div className="mt-auto p-2">{item(account)}</div>}
    </nav>
  )
}

function RailItem({
  label,
  className,
  selected,
  onClick,
  children,
}: {
  label: string
  className: string
  selected?: boolean
  onClick: () => void
  children: ReactNode
}) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            aria-label={label}
            aria-current={selected ? 'page' : undefined}
            data-selected={selected || undefined}
            onClick={onClick}
            className={cn('shrink-0 justify-center', className)}
          />
        }
      >
        {children}
      </TooltipTrigger>
      <TooltipContent side="right" sideOffset={8}>
        {label}
      </TooltipContent>
    </Tooltip>
  )
}

export function Rail({
  style,
  nav,
  org,
  place,
  go,
  expand,
}: SidebarProps & { expand: (search?: boolean) => void }) {
  const quiet = isQuiet(style)
  const compact = style === 'Professional workstation'
  const open = place.workspace
  const switched = nav === 'Switch' && open !== null
  const inside = open === null ? null : workspaceNav(style, open)
  const { primary, groups } = switched && inside ? inside : organizationNav(style)
  const shown =
    !switched && inside
      ? [
          [open, [...inside.primary, ...inside.groups.flatMap(([, items]) => items)]] as const,
          ...groups,
        ]
      : groups
  const name = switched ? open : org.name
  function tile(target: Destination) {
    const selected = isAt(place, target)
    return (
      <RailItem
        key={target.workspace + target.label}
        label={target.label}
        selected={selected}
        onClick={() => go(target.page, target.workspace)}
        className={quiet ? 'quiet-row w-full' : rowClass(style, selected)}
      >
        <Icon name={target.icon} size={quiet ? 17 : compact ? 14 : 16} />
      </RailItem>
    )
  }
  return (
    <nav
      aria-label="Organization shortcuts"
      className={cn(
        'flex min-h-full flex-col text-sidebar-foreground',
        surfaces[style],
        quiet && 'px-2 pt-2 pb-3',
      )}
    >
      <div
        className={cn(
          'grid justify-items-center',
          quiet ? 'mb-3 gap-1' : 'gap-2 pt-4 pb-2',
          compact && 'py-2',
        )}
      >
        {switched && (
          <RailItem
            label={'Back to ' + org.name}
            onClick={() => go(home.page)}
            className="grid size-7 place-items-center rounded-md text-muted-foreground hover:bg-foreground/5"
          >
            <Icon name="arrow-left-01" size={15} />
          </RailItem>
        )}
        <RailItem
          label={name + ' · Expand navigation'}
          onClick={() => expand()}
          className={cn(
            'grid place-items-center',
            quiet || switched
              ? 'size-8 rounded-lg text-[0.9375rem] font-semibold uppercase hover:bg-foreground/5'
              : 'rounded-sm',
          )}
        >
          {quiet || switched ? name[0] : <BrandMark size={21} />}
        </RailItem>
        {quiet && (
          <RailItem
            label="Search navigation"
            onClick={() => expand(true)}
            className="quiet-row w-full"
          >
            <Icon name="search-01" size={18} />
          </RailItem>
        )}
      </div>
      <div className={cn(!quiet && 'p-2', compact && 'p-1')}>
        {primary.map(tile)}
        {shown.map(([title, items]) => (
          <div
            key={title}
            role="group"
            aria-label={title ?? undefined}
            className={quiet ? 'mt-4' : cn('mt-2 border-t pt-2', compact && 'mt-1 pt-1')}
          >
            {items.map(tile)}
          </div>
        ))}
      </div>
      <div
        className={cn(
          'mt-auto',
          quiet ? 'grid justify-items-center pt-4' : 'p-2',
          compact && 'p-1',
        )}
      >
        {quiet ? (
          <RailItem
            label={account.label}
            onClick={() => go(account.page)}
            className="grid size-8 place-items-center rounded-full bg-card text-xs font-semibold shadow-xs"
          >
            MC
          </RailItem>
        ) : (
          tile(account)
        )}
      </div>
    </nav>
  )
}
