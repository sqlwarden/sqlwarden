import { useState } from 'react'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '#/components/ui/alert-dialog'
import { Icon } from '#/lib/icons'
import { Button } from '#/components/ui/button'
import { Sheet, SheetContent, SheetTrigger, SheetTitle } from '#/components/ui/sheet'
import { cn } from '#/lib/utils'
import { sampleAccess, type SignInSetup } from './directoryData'
import { placeInWords } from './ResourceParts'
import { everyWorkspace, subjects, type Assignment } from './accessData'
import { RoleAssignmentsPage } from './RoleAssignmentsPage'
import type { AccessContext, AccessDraft } from './AccessParts'
import { AssignRole } from './AssignRole'
import { EnvironmentsPage } from './EnvironmentsPage'
import { SessionsPage } from './SessionsPage'
import { MembersPage, WorkspaceMembersPage } from './MembersPage'
import { RoleEditorPage } from './RoleEditorPage'
import { RolesPage } from './RolesPage'
import { TeamsPage } from './TeamsPage'
import { ConnectionsPage, type PageState } from './ConnectionsPage'
import {
  all,
  home,
  isAt,
  type Go,
  type Place,
  type DesignSystem,
  type WorkspaceNav,
} from './navigation'
import type { Layout, SidebarMode } from './PagePreview'
import {
  organizations,
  sampleEnvironments,
  sampleOrganization,
  type Organization,
  type SampleEnvironment,
} from './sampleData'
import { Rail, Sidebar, surfaces } from './Sidebar'

function Home({ org, go }: { org: Organization; go: Go }) {
  return (
    <div className="mx-auto max-w-4xl px-5 py-8 sm:p-10">
      <h1 className="font-heading text-2xl font-semibold tracking-tight">Home</h1>
      <p className="mt-1 text-sm text-muted-foreground">
        Choose a workspace in {org.name} to open its SQL editor.
      </p>
      <div className="mt-10 mb-3 flex items-center justify-between">
        <h2 className="text-sm font-semibold">Workspaces</h2>
        <Button variant="ghost" onClick={() => go(all.page)}>
          View all <Icon name="arrow-right-01" />
        </Button>
      </div>
      <div className="divide-y rounded-xl border">
        {org.workspaces.map((w) => (
          <div key={w.name} className="flex flex-wrap items-center gap-3 p-4 hover:bg-muted/30">
            <span className="grid size-9 place-items-center rounded-lg border bg-muted/50">
              <Icon name="briefcase-01" size={18} />
            </span>
            <div className="min-w-36 flex-1">
              <button
                className="text-sm font-medium hover:underline"
                onClick={() => go('Overview', w.name)}
              >
                {w.name}
              </button>
              <div className="mt-1 text-xs text-muted-foreground">
                {w.environments} {w.environments === 1 ? 'environment' : 'environments'} ·{' '}
                {w.connections} connections
              </div>
            </div>
            <Button
              aria-label={'Open SQL editor for ' + w.name}
              variant="outline"
              size="lg"
              onClick={() => go('SQL editor', w.name)}
            >
              <Icon name="terminal" /> Open SQL editor
            </Button>
          </div>
        ))}
      </div>
    </div>
  )
}

export function OrganizationPreview({
  style,
  layout,
  mode,
  setMode,
  count,
  nav,
  state,
  start,
  setup,
}: {
  style: DesignSystem
  layout: Layout
  mode: SidebarMode
  setMode: (mode: SidebarMode) => void
  count: number
  nav: WorkspaceNav
  state: PageState
  start: Place
  setup: SignInSetup
}) {
  const [place, setPlace] = useState(start)
  const [selected, setOrg] = useState(organizations[0])
  const org = sampleOrganization(selected, count, setup !== 'Invites only')
  const workspace = org.workspaces.find((w) => w.name === place.workspace)
  const [open, setOpen] = useState(false)
  const [access, setAccess] = useState(() => sampleAccess(setup))
  const [environmentsByWorkspace, setEnvironments] = useState<
    Partial<Record<string, SampleEnvironment[]>>
  >({})
  const [draft, setDraft] = useState<AccessDraft | null>(null)
  const [removing, setRemoving] = useState<Assignment | null>(null)
  const scope = place.workspace ?? ''
  const context: AccessContext = {
    org,
    state: access,
    go: (page, extra, inOrganization) =>
      go(page, inOrganization || page === 'Identity providers' ? null : place.workspace, extra),
    update: setAccess,
    assign: setDraft,
    remove: setRemoving,
    addMember: (name, who) =>
      setAccess((current) => ({
        ...current,
        members: { ...current.members, [name]: [...(current.members[name] ?? []), who] },
      })),
  }
  const [startSearch, setStartSearch] = useState(false)
  const isIsland = layout === 'Island'
  const isInset = layout === 'Inset'
  const go: Go = (page, target = null, extra) => {
    setPlace({ page, workspace: target, ...extra })
    setOpen(false)
  }
  const sidebar = (
    <Sidebar
      key={org.name}
      style={style}
      nav={nav}
      org={org}
      changeOrg={(next) => {
        setOrg(next)
        go(home.page)
      }}
      place={place}
      go={go}
      startSearch={startSearch}
    />
  )
  return (
    <div
      className={cn(
        'flex min-h-0 flex-1',
        isIsland && 'gap-3 bg-muted p-3',
        isInset && cn(surfaces[style], 'p-2 md:pl-0'),
      )}
    >
      {mode !== 'Hidden' && (
        <div
          className={cn(
            'sidebar-scroll hidden shrink-0 md:block',
            mode === 'Icons'
              ? style === 'Professional workstation'
                ? 'w-11'
                : 'w-14'
              : style === 'Professional workstation'
                ? 'w-52'
                : 'w-64',
            layout === 'Regular' && 'border-r',
            isIsland && 'rounded-xl border shadow-sm',
          )}
        >
          {mode === 'Icons' ? (
            <Rail
              style={style}
              nav={nav}
              org={org}
              go={go}
              place={place}
              expand={(search = false) => {
                setStartSearch(search)
                setMode('Expanded')
              }}
            />
          ) : (
            sidebar
          )}
        </div>
      )}
      <main
        key={
          org.name + place.workspace + place.page + place.sub?.label + JSON.stringify(place.filter)
        }
        className={cn(
          'flex min-w-0 flex-1 flex-col overflow-hidden bg-background',
          layout !== 'Regular' && 'rounded-xl border bg-card shadow-sm',
        )}
      >
        <div className="flex shrink-0 items-center gap-3 border-b px-5 py-3 text-xs text-muted-foreground">
          <Button
            className="hidden md:inline-flex"
            variant="ghost"
            size="icon"
            title={mode === 'Expanded' ? 'Collapse sidebar' : 'Expand sidebar'}
            aria-label={mode === 'Expanded' ? 'Collapse sidebar' : 'Expand sidebar'}
            aria-expanded={mode === 'Expanded'}
            onClick={() => {
              setStartSearch(false)
              setMode(mode === 'Expanded' ? 'Icons' : 'Expanded')
            }}
          >
            <Icon name="sidebar-left" />
          </Button>
          <Sheet open={open} onOpenChange={setOpen}>
            <SheetTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon"
                  className="md:hidden"
                  aria-label="Open navigation"
                />
              }
            >
              <Icon name="sidebar-left" />
            </SheetTrigger>
            <SheetContent side="left" className="gap-0" showCloseButton={false}>
              <SheetTitle className="sr-only">Organization navigation</SheetTitle>
              {sidebar}
            </SheetContent>
          </Sheet>
          <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-2 [&>*]:truncate">
            <button className="hover:text-foreground" onClick={() => go(home.page)}>
              {org.name}
            </button>
            <span>/</span>
            {place.workspace && (
              <>
                <button
                  className="flex min-w-0 items-center gap-1.5 hover:text-foreground"
                  title={'Workspace · ' + place.workspace}
                  onClick={() => go('Overview', place.workspace)}
                >
                  <Icon name="briefcase-01" size={13} className="shrink-0" />
                  <span className="truncate">{place.workspace}</span>
                </button>
                <span>/</span>
              </>
            )}
            {place.sub && (
              <>
                <button
                  className="hover:text-foreground"
                  onClick={() => go(place.page, place.workspace)}
                >
                  {place.page}
                </button>
                <span>/</span>
              </>
            )}
            <span aria-current="page" className="text-foreground">
              {place.sub?.label ?? place.page}
            </span>
          </nav>
        </div>
        {workspace && place.page === 'Connections' ? (
          <ConnectionsPage
            key={state}
            workspace={workspace}
            context={context}
            state={state}
            filter={place.filter}
            go={go}
          />
        ) : workspace && place.page === 'Environments' ? (
          <EnvironmentsPage
            key={state}
            workspace={workspace}
            context={context}
            state={state}
            filter={place.filter}
            go={go}
            items={environmentsByWorkspace[workspace.name] ?? sampleEnvironments(workspace)}
            setItems={(items) => setEnvironments((all) => ({ ...all, [workspace.name]: items }))}
          />
        ) : workspace && place.page === 'Database sessions' ? (
          <SessionsPage key={state} workspace={workspace} context={context} state={state} />
        ) : place.page === 'Members' ? (
          workspace ? (
            <WorkspaceMembersPage view="person" workspace={workspace.name} context={context} />
          ) : (
            <MembersPage context={context} filter={place.filter} />
          )
        ) : place.page === 'Teams' && workspace ? (
          <WorkspaceMembersPage view="team" workspace={workspace.name} context={context} />
        ) : place.page === 'Teams' ? (
          <TeamsPage context={context} filter={place.filter} />
        ) : place.page === 'Role assignments' ? (
          <RoleAssignmentsPage context={context} scope={scope} filter={place.filter} />
        ) : place.page === 'Roles' ? (
          place.sub ? (
            <RoleEditorPage
              scope={scope || (place.sub.shared ? everyWorkspace : '')}
              context={context}
              sub={place.sub}
              close={(saved) =>
                go('Roles', place.workspace, saved ? { filter: { role: saved } } : undefined)
              }
            />
          ) : (
            <RolesPage
              context={context}
              scope={scope}
              initial={place.filter?.role}
              open={(sub) => go('Roles', place.workspace, { sub })}
            />
          )
        ) : (
          <div className="min-h-0 flex-1 overflow-auto">
            {isAt(place, home) ? (
              <Home org={org} go={go} />
            ) : (
              <div className="grid justify-items-center gap-3 px-4 py-24 text-center">
                <h1 className="font-heading text-xl font-semibold">{place.page}</h1>
                <p className="text-sm text-muted-foreground">Page not implemented yet</p>
                <Button
                  variant="outline"
                  onClick={() => (workspace ? go('Connections', workspace.name) : go(home.page))}
                >
                  {workspace ? 'Go to Connections' : 'Back to Home'}
                </Button>
              </div>
            )}
          </div>
        )}
      </main>
      {draft && (
        <AssignRole
          draft={draft}
          scope={scope}
          org={org}
          state={access}
          close={() => setDraft(null)}
          save={(assignment, joinWorkspace) => {
            setAccess((current) => ({
              ...current,
              assignments: [
                ...current.assignments.filter((a) => a.id !== draft.replaces?.id),
                { ...assignment, id: Math.max(0, ...current.assignments.map((a) => a.id)) + 1 },
              ],
            }))
            if (joinWorkspace) context.addMember(joinWorkspace, assignment.who)
            setDraft(null)
          }}
        />
      )}
      <AlertDialog open={removing !== null} onOpenChange={(next) => !next && setRemoving(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Remove this role assignment?</AlertDialogTitle>
            <AlertDialogDescription>
              {removing &&
                subjects(org.name, access).find((s) => s.id === removing.who)?.name +
                  ' loses ' +
                  removing.role +
                  ' on ' +
                  placeInWords(removing.at, org) +
                  '. Permissions they also get another way stay. Open database sessions that need this role close.'}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel variant="ghost">Keep it</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                setAccess((current) => ({
                  ...current,
                  assignments: current.assignments.filter((a) => a.id !== removing?.id),
                }))
                setRemoving(null)
              }}
            >
              Remove
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
