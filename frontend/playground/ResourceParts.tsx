import { useState } from 'react'
import { DriverBadge } from '#/components/ide/DriverBadge'
import { findFrontendEngine } from '#/components/ide/engines/registry'
import {
  Combobox,
  ComboboxEmpty,
  ComboboxIcon,
  ComboboxInput,
  ComboboxInputGroup,
  ComboboxItem,
  ComboboxItemIndicator,
  ComboboxList,
  ComboboxPopup,
  ComboboxTrigger,
  ComboboxValue,
} from '#/components/ui/combobox'
import { BrandMark } from '#/lib/brand/BrandMark'
import { Icon } from '#/lib/icons'
import { cn } from '#/lib/utils'
import { connectionAt, everyWorkspace, levelOf, placeName, type Path } from './accessData'
import { environments, type Organization } from './sampleData'

/** One icon per kind of resource. A connection shows the logo of its database. */
export function PlaceMark({
  path,
  org,
  size = 16,
}: {
  path: Path
  org: Organization
  size?: number
}) {
  const level = levelOf(path)
  if (level === 'Organization') return <BrandMark size={size} className="shrink-0" />
  if (level === 'Workspace')
    return <Icon name="briefcase-01" size={size} className="shrink-0 text-muted-foreground" />
  if (level === 'Environment') {
    const color = environments.find((env) => env.name === placeName(path, org.name))?.text
    return <Icon name="server-stack-01" size={size} className={cn('shrink-0', color)} />
  }
  const connection = connectionAt(org, path)
  return (
    <span
      style={{ width: size, height: size }}
      className="grid shrink-0 place-items-center [&>*]:size-full"
    >
      <DriverBadge driver={connection?.driver ?? ''} size="sm" />
    </span>
  )
}

/** What a resource is and where it sits, such as "Environment in Analytics". */
export function placeKind(path: Path, org: Organization) {
  const parts = path.split('/')
  const level = levelOf(path)
  if (level === 'Environment') return 'Environment in ' + parts[0]
  if (level === 'Organization') return 'Organization'
  if (path === everyWorkspace) return 'Every workspace, including new ones'
  if (level !== 'Connection') return level
  const engine = findFrontendEngine(connectionAt(org, path)?.driver ?? '')?.label
  return (engine ? engine + ' connection' : 'Connection') + ' in ' + parts[0] + ', ' + parts[1]
}

/** A resource named in running text, such as "the Production environment". */
export function placeInWords(path: Path, org: Organization) {
  const name = placeName(path, org.name)
  const level = levelOf(path)
  if (level === 'Organization') return name
  if (path === everyWorkspace) return 'all workspaces'
  return (
    'the ' +
    name +
    ' ' +
    level.toLowerCase() +
    (path.includes('/') ? ' in ' + path.split('/')[0] : '')
  )
}

export function PlaceLabel({ path, org }: { path: Path; org: Organization }) {
  return (
    <span className="flex min-w-0 items-center gap-2.5">
      <PlaceMark path={path} org={org} size={18} />
      <span className="min-w-0">
        <span className="block truncate text-sm font-medium">{placeName(path, org.name)}</span>
        <span className="block truncate text-xs font-normal text-muted-foreground">
          {placeKind(path, org)}
        </span>
      </span>
    </span>
  )
}

const shownAtOnce = 40

export function PlacePicker({
  id,
  places,
  org,
  value,
  onPick,
}: {
  id: string
  places: Path[]
  org: Organization
  value: Path | null
  onPick: (path: Path) => void
}) {
  const [query, setQuery] = useState('')
  const wanted = query.trim().toLowerCase()
  const found = places.filter((path) =>
    (path + ' ' + placeName(path, org.name) + ' ' + placeKind(path, org))
      .toLowerCase()
      .includes(wanted),
  )
  return (
    <Combobox
      items={found.slice(0, shownAtOnce)}
      value={value}
      filter={null}
      onValueChange={(path: Path | null) => {
        if (path !== null) onPick(path)
      }}
      onInputValueChange={setQuery}
      itemToStringLabel={(path: Path) => placeName(path, org.name)}
    >
      <ComboboxTrigger
        id={id}
        aria-label="Where"
        className="h-auto min-h-9 w-full justify-between gap-2 border border-input bg-input/20 px-2.5 py-1.5 text-left hover:bg-input/30 focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30 dark:bg-input/30"
      >
        {value === null ? (
          <span className="flex-1">
            <ComboboxValue placeholder="Choose where it applies" />
          </span>
        ) : (
          <span className="min-w-0 flex-1">
            <PlaceLabel path={value} org={org} />
          </span>
        )}
        <ComboboxIcon />
      </ComboboxTrigger>
      <ComboboxPopup>
        <ComboboxInputGroup>
          <Icon
            name="search-01"
            size={12}
            className="pointer-events-none absolute start-2 top-1/2 size-3 -translate-y-1/2 text-muted-foreground"
          />
          <ComboboxInput
            placeholder="Search workspaces, environments, connections"
            className="ps-7"
          />
        </ComboboxInputGroup>
        <ComboboxList>
          {(path: Path) => (
            <ComboboxItem key={path} value={path} className="h-auto min-h-10 py-1.5">
              <span className="min-w-0 flex-1">
                <PlaceLabel path={path} org={org} />
              </span>
              <ComboboxItemIndicator />
            </ComboboxItem>
          )}
        </ComboboxList>
        <ComboboxEmpty>No matches found.</ComboboxEmpty>
      </ComboboxPopup>
    </Combobox>
  )
}
