import { useId, useState } from 'react'
import { SearchInput } from '#/components/SearchInput'
import { Button } from '#/components/ui/button'
import { Sheet, SheetContent, SheetDescription, SheetTitle } from '#/components/ui/sheet'
import {
  assignmentsFor,
  capabilitiesOf,
  covers,
  everyoneIn,
  everyWorkspace,
  identities,
  levelOf,
  placesIn,
  rolesIn,
  subjects,
  type AccessState,
  type Assignment,
  type Path,
} from './accessData'
import type { AccessDraft } from './AccessParts'
import { SubjectPicker } from './ListParts'
import { expand, surprises } from './permissions'
import { PermissionKeys } from './PermissionParts'
import { placeInWords, PlacePicker } from './ResourceParts'
import type { Organization } from './sampleData'

const durations = ['Never', '1 day', '7 days', '30 days'] as const
type Audience = 'workspace' | 'everyone' | 'team' | 'person'

const chip =
  'h-8 rounded-lg border px-3 text-xs whitespace-nowrap text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring aria-pressed:border-primary aria-pressed:bg-primary/5 aria-pressed:text-foreground'

export function AssignRole({
  draft,
  scope,
  org,
  state,
  close,
  save,
}: {
  draft: AccessDraft
  /** The workspace this happens in, or empty for a role across the organization. */
  scope: string
  org: Organization
  state: AccessState
  close: () => void
  /** The workspace is set when the person or team has to be added to it as well. */
  save: (assignment: Omit<Assignment, 'id'>, joinWorkspace: string | null) => void
}) {
  const { replaces } = draft
  const inWorkspace = scope ? everyoneIn(scope, state) : null
  const known = subjects(org.name, state)
  const all =
    inWorkspace && !known.some((s) => s.id === inWorkspace.id) ? [...known, inWorkspace] : known
  const starting = all.find((s) => s.id === draft.who)
  const [audience, setAudience] = useState<Audience>(
    !starting
      ? 'person'
      : starting.kind !== 'everyone'
        ? starting.kind
        : starting.id === 'everyone'
          ? 'everyone'
          : 'workspace',
  )
  const [picked, setPicked] = useState<string | null>(draft.who ?? null)
  const [at, setAt] = useState<Path>(draft.at ?? scope)
  const [roleName, setRoleName] = useState<string | null>(replaces?.role ?? null)
  const [search, setSearch] = useState('')
  const [ends, setEnds] = useState<(typeof durations)[number]>('Never')
  const id = useId()

  const audiences: { id: Audience; label: string }[] = [
    ...(scope ? [{ id: 'workspace' as const, label: 'Everyone in ' + scope }] : []),
    { id: 'everyone', label: scope ? 'Everyone in the organization' : 'Everyone' },
    { id: 'team', label: 'A team' },
    { id: 'person', label: 'A person' },
  ]
  const whoId =
    audience === 'everyone' ? 'everyone' : audience === 'workspace' ? inWorkspace?.id : picked
  const subject = all.find((s) => s.id === whoId && (s.kind === 'everyone' || s.kind === audience))
  const offered = rolesIn(state, scope || at).filter(
    (r) => !draft.at || !r.only || r.only === levelOf(draft.at),
  )
  const wanted = search.trim().toLowerCase()
  const shown = offered.filter((r) =>
    [r.name, r.description, ...r.permissions].join(' ').toLowerCase().includes(wanted),
  )
  const role = offered.find((r) => r.name === roleName)
  const target = role?.only && scope ? scope : at
  const others = state.assignments.filter((a) => a.id !== replaces?.id)
  const duplicate = others.some(
    (a) => a.who === subject?.id && a.at === target && a.role === roleName,
  )
  const joins = Boolean(
    scope &&
    subject &&
    subject.kind !== 'everyone' &&
    !identities(subject.id, org.name, state).some((s) => state.members[scope]?.includes(s)),
  )
  const had =
    subject && role
      ? expand(
          capabilitiesOf(
            state,
            assignmentsFor({ ...state, assignments: others }, subject.id, org.name).filter((a) =>
              covers(a.at, target),
            ),
          ),
        )
      : null
  const nothingNew =
    had !== null && role !== undefined && role.permissions.every((key) => had.has(key))

  return (
    <Sheet
      open
      onOpenChange={(open) => {
        if (!open) close()
      }}
    >
      <SheetContent className="w-full gap-0 text-sm sm:max-w-md">
        <form
          className="flex min-h-full flex-col"
          onSubmit={(e) => {
            e.preventDefault()
            if (!subject || !role || duplicate) return
            save(
              {
                who: subject.id,
                role: role.name,
                at: target,
                ends: ends === 'Never' ? undefined : ends,
              },
              joins ? scope : null,
            )
          }}
        >
          <div className="p-6 pb-0">
            <SheetTitle className="font-heading text-lg font-semibold">
              {replaces ? 'Change role assignment' : 'Assign role'}
            </SheetTitle>
            <SheetDescription className="mt-1 text-sm">
              {scope
                ? 'For ' + scope + ' only.'
                : 'For the organization, or for all of its workspaces. For just one workspace, open it and assign the role there.'}
            </SheetDescription>
          </div>
          <div className="grid gap-6 p-6">
            <fieldset>
              <legend className="mb-2 font-medium">Who</legend>
              <div className="flex flex-wrap gap-1.5">
                {audiences.map((option) => (
                  <button
                    key={option.id}
                    type="button"
                    className={chip}
                    aria-pressed={audience === option.id}
                    onClick={() => {
                      setAudience(option.id)
                      setPicked(null)
                    }}
                  >
                    {option.label}
                  </button>
                ))}
              </div>
              {audience === 'team' || audience === 'person' ? (
                <div className="mt-2">
                  <SubjectPicker
                    key={audience}
                    label={audience === 'team' ? 'Team' : 'Person'}
                    placeholder={audience === 'team' ? 'Choose a team' : 'Choose a person'}
                    state={state}
                    choices={
                      audience === 'team' ? state.teams : state.people.filter((p) => !p.suspended)
                    }
                    value={subject}
                    onPick={(s) => setPicked(s.id)}
                  />
                </div>
              ) : (
                <p className="mt-2 text-xs text-muted-foreground">
                  {subject?.detail}, and anyone who joins later.
                </p>
              )}
            </fieldset>
            {!scope && (
              <fieldset>
                <legend className="mb-2 font-medium">Where</legend>
                <div className="flex flex-wrap gap-1.5">
                  {[
                    { path: '', label: 'Organization' },
                    { path: everyWorkspace, label: 'All workspaces' },
                  ].map((option) => (
                    <button
                      key={option.path}
                      type="button"
                      className={chip}
                      aria-pressed={at === option.path}
                      onClick={() => {
                        setAt(option.path)
                        setRoleName(null)
                        setSearch('')
                      }}
                    >
                      {option.label}
                    </button>
                  ))}
                </div>
                <p className="mt-2 text-xs text-muted-foreground">
                  {at === ''
                    ? 'For running the organization. Only Owner and Administrator also reach data.'
                    : 'For reaching data in all ' +
                      org.workspaces.length +
                      ' workspaces, and in any created later.'}
                </p>
              </fieldset>
            )}
            <fieldset>
              <legend className="mb-2 font-medium">Role</legend>
              {offered.length > 8 && (
                <SearchInput
                  className="mb-2 w-full"
                  value={search}
                  onValueChange={setSearch}
                  onClear={() => setSearch('')}
                  placeholder={'Search ' + offered.length + ' roles or permissions'}
                />
              )}
              <div className="max-h-72 divide-y overflow-auto rounded-xl border">
                {shown.map((r) => (
                  <label
                    key={r.name}
                    className="flex cursor-pointer gap-3 p-3 hover:bg-muted/40 has-checked:bg-primary/5 has-focus-visible:outline-2 has-focus-visible:-outline-offset-2 has-focus-visible:outline-ring"
                  >
                    <input
                      type="radio"
                      name={id + 'role'}
                      className="mt-0.5 size-4 accent-primary"
                      checked={roleName === r.name}
                      onChange={() => setRoleName(r.name)}
                    />
                    <span className="min-w-0">
                      <span className="font-medium">{r.name}</span>
                      {r.description && <span className="block text-xs">{r.description}</span>}
                      <span className="block text-xs text-muted-foreground">
                        <PermissionKeys keys={r.permissions} />
                      </span>
                    </span>
                  </label>
                ))}
                {shown.length === 0 && (
                  <p className="p-3 text-muted-foreground">No role matches.</p>
                )}
              </div>
            </fieldset>
            {scope && (
              <div className="grid gap-2">
                <label htmlFor={id + 'where'} className="font-medium">
                  Where
                </label>
                {role?.only ? (
                  <p className="text-muted-foreground">
                    {role.name} always applies to the whole workspace.
                  </p>
                ) : (
                  <PlacePicker
                    id={id + 'where'}
                    places={[scope, ...placesIn(org, scope)]}
                    org={org}
                    value={at}
                    onPick={setAt}
                  />
                )}
              </div>
            )}
            <fieldset>
              <legend className="mb-2 font-medium">Ends</legend>
              <div className="flex flex-wrap gap-1.5">
                {durations.map((option) => (
                  <button
                    key={option}
                    type="button"
                    className={chip}
                    aria-pressed={ends === option}
                    onClick={() => setEnds(option)}
                  >
                    {option === 'Never' ? option : 'After ' + option}
                  </button>
                ))}
              </div>
            </fieldset>
          </div>
          <div className="sticky bottom-0 mt-auto border-t bg-popover p-6 py-4">
            <div aria-live="polite" className="mb-3 grid gap-1 empty:hidden">
              {subject && role && (
                <p>
                  {duplicate
                    ? subject.name + ' already has this role here.'
                    : subject.name +
                      ' gets ' +
                      role.name +
                      ' on ' +
                      placeInWords(target, org) +
                      '.'}
                </p>
              )}
              {subject && role && !duplicate && joins && (
                <p className="text-xs text-muted-foreground">
                  {subject.name} isn’t in {scope} yet, and will be added to its{' '}
                  {subject.kind === 'team' ? 'Teams' : 'Members'}.
                </p>
              )}
              {subject && role && !duplicate && nothingNew && (
                <p className="text-xs text-muted-foreground">
                  They already have all of its permissions here.
                </p>
              )}
              {role &&
                surprises(role.permissions).map((note) => (
                  <p key={note} className="text-xs text-amber-700 dark:text-amber-300">
                    {note}
                  </p>
                ))}
            </div>
            <div className="flex justify-end gap-2">
              <Button type="button" size="lg" variant="ghost" onClick={close}>
                Cancel
              </Button>
              <Button type="submit" size="lg" disabled={!subject || !role || duplicate}>
                {replaces ? 'Save' : 'Assign role'}
              </Button>
            </div>
          </div>
        </form>
      </SheetContent>
    </Sheet>
  )
}
