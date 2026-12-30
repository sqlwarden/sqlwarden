import { useState } from 'react'
import { UserAvatar } from '#/components/UserAvatar'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '#/components/ui/dropdown-menu'
import { Button } from '#/components/ui/button'
import { Icon } from '#/lib/icons'
import {
  assignmentsFor,
  capabilitiesOf,
  placeName,
  covers,
  everyWorkspace,
  findRole,
  isLastOwner,
  subjects,
  type AccessState,
  type Assignment,
  type Path,
  type Subject,
} from './accessData'
import { PermissionKeys } from './PermissionParts'
import { placeInWords, placeKind, PlaceMark } from './ResourceParts'
import type { PageExtra } from './navigation'
import type { Organization } from './sampleData'

export type AccessDraft = { who?: string; at?: Path; replaces?: Assignment }

export type AccessContext = {
  org: Organization
  /** Opens a page in the current workspace, or in the organization. */
  go: (page: string, extra?: PageExtra, inOrganization?: boolean) => void
  state: AccessState
  update: (change: (state: AccessState) => AccessState) => void
  /** Opens the panel that gives someone access, or changes what they have. */
  assign: (draft: AccessDraft) => void
  remove: (assignment: Assignment) => void
  addMember: (workspace: string, who: string) => void
}

export function SubjectMark({ subject, size = 28 }: { subject: Subject; size?: number }) {
  if (subject.kind === 'person')
    return <UserAvatar value={subject.detail} size={size} className="shrink-0" />
  return (
    <span
      style={{ width: size, height: size }}
      className="grid shrink-0 place-items-center rounded-lg bg-muted text-muted-foreground"
    >
      {subject.kind === 'team' ? (
        <span aria-hidden="true" className="font-semibold" style={{ fontSize: size * 0.36 }}>
          {subject.name
            .split(' ')
            .slice(0, 2)
            .map((word) => word[0])
            .join('')
            .toUpperCase()}
        </span>
      ) : (
        <Icon name="user-multiple" size={size / 2} />
      )}
    </span>
  )
}

export function AssignmentActions({
  assignment,
  name,
  context,
}: {
  assignment: Assignment
  name: string
  context: AccessContext
}) {
  if (isLastOwner(context.state, assignment)) {
    return (
      <span
        className="shrink-0 px-2 text-xs text-muted-foreground"
        title="Someone must always be able to get in, even when the directory is down"
      >
        Last owner
      </span>
    )
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button
            variant="ghost"
            size="icon-lg"
            className="shrink-0"
            aria-label={'Change access for ' + name}
          />
        }
      >
        <Icon name="more-horizontal-circle-01" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-40">
        <DropdownMenuItem
          onClick={() =>
            context.assign({ who: assignment.who, at: assignment.at, replaces: assignment })
          }
        >
          Change
        </DropdownMenuItem>
        <DropdownMenuItem variant="destructive" onClick={() => context.remove(assignment)}>
          Remove
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

export function Ends({ assignment }: { assignment: Assignment }) {
  if (!assignment.ends) return null
  return <span className="text-amber-700 dark:text-amber-300">Ends in {assignment.ends}</span>
}

const shownPerGroup = 5

/** Everyone who can use one place, grouped by where their access was given. */
export function PlaceAccess({ at, context }: { at: Path; context: AccessContext }) {
  const { org, state } = context
  const all = subjects(org.name, state)
  const reach = state.assignments.filter(
    (a) =>
      covers(a.at, at) && [...capabilitiesOf(state, [a])].some((key) => key.startsWith('conn:')),
  )
  // The most specific place first, and all workspaces last.
  const depth = (path: Path) => (path === everyWorkspace ? 0 : path.split('/').length)
  const groups = [...new Set(reach.map((a) => a.at))]
    .sort((x, y) => depth(y) - depth(x))
    .map((from) => reach.filter((a) => a.at === from))
  if (groups.length === 0) return <p className="text-sm text-muted-foreground">Nobody yet.</p>
  return (
    <div className="grid gap-6">
      {groups.map((group) => {
        const from = group[0].at
        const here = from === at
        return (
          <section key={from}>
            <h3 className="mb-1 text-xs text-muted-foreground">
              {here ? (
                'Assigned here'
              ) : (
                <>
                  From{' '}
                  <span className="font-medium text-foreground">{placeInWords(from, org)}</span>
                </>
              )}
            </h3>
            <ul className="divide-y">
              {group.slice(0, shownPerGroup).map((a) => {
                const subject = all.find((s) => s.id === a.who)
                return (
                  subject && (
                    <li key={a.id} className="flex items-center gap-3 py-2.5">
                      <SubjectMark subject={subject} />
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-sm font-medium">{subject.name}</div>
                        <div className="text-xs text-muted-foreground">
                          <span className="text-foreground">{a.role}</span> ·{' '}
                          <PermissionKeys keys={findRole(state, a.role, a.at)?.permissions ?? []} />
                          {a.ends && ' · '}
                          <Ends assignment={a} />
                        </div>
                      </div>
                      {here && (
                        <AssignmentActions assignment={a} name={subject.name} context={context} />
                      )}
                    </li>
                  )
                )
              })}
            </ul>
            {group.length > shownPerGroup && (
              <Button
                variant="outline"
                size="lg"
                className="mt-2 w-full"
                onClick={() => context.go('Role assignments', { filter: { at: from } })}
              >
                See all {group.length}
              </Button>
            )}
          </section>
        )
      })}
    </div>
  )
}

/** The role assignments of one person or team, across the organization and its workspaces. */
export function AssignmentList({
  who,
  context,
  within = '',
}: {
  who: string
  context: AccessContext
  /** Leaves out other workspaces, which someone managing just this one may not see. */
  within?: string
}) {
  const { org, state } = context
  const [all, setAll] = useState(false)
  const names = new Map(subjects(org.name, state).map((s) => [s.id, s.name]))
  const list = assignmentsFor(state, who, org.name)
    .filter((a) => !within || a.at === '' || a.at === everyWorkspace || covers(within, a.at))
    .sort((a, b) => a.at.localeCompare(b.at))
  if (list.length === 0) return <p className="text-sm text-muted-foreground">No roles yet.</p>
  return (
    <>
      <ul className="divide-y">
        {list.slice(0, all ? undefined : shownPerGroup).map((a) => (
          <li key={a.id} className="flex items-start gap-3 py-2">
            <span className="flex size-4 shrink-0 translate-y-0.5">
              <PlaceMark path={a.at} org={org} size={16} />
            </span>
            <div className="min-w-0 flex-1 text-sm">
              <div>
                {a.role} <span className="text-muted-foreground">on</span>{' '}
                {placeName(a.at, org.name)}
              </div>
              <div className="text-xs text-muted-foreground">
                {placeKind(a.at, org)}
                {a.who !== who && ' · through ' + names.get(a.who)}
                {a.ends && ' · '}
                <Ends assignment={a} />
              </div>
            </div>
          </li>
        ))}
      </ul>
      {!all && list.length > shownPerGroup && (
        <Button variant="ghost" className="mt-1 w-full" onClick={() => setAll(true)}>
          Show all {list.length}
        </Button>
      )}
    </>
  )
}
