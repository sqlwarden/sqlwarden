import { errorMessage, isApiError } from '#/lib/api/errors'
import { usePageTitle, usePageTitleScope } from '#/lib/page-title'
import { formatDate } from '#/lib/format'
import { useEffect, useState } from 'react'
import { queryKeys } from '#/lib/api/query-keys'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, createFileRoute } from '@tanstack/react-router'
import { Icon } from '#/lib/icons'
import { toast } from 'sonner'
import { toastAccessChange } from '#/lib/toast-access-change'
import { useDebouncedQueryText } from '#/hooks/use-debounced-query-text'
import { useListPageState } from '#/hooks/use-list-page-state'
import {
  orgEffectivePermissionsQueryOptions,
  orgMembersQueryOptions,
  orgTeamMembersQueryOptions,
  orgTeamQueryOptions,
  addOrgTeamMember,
  removeOrgTeamMember,
  updateOrgTeam,
} from '#/lib/api/query'
import type { OrgMember, TeamMember } from '#/lib/api/types'
import { hasPermission, permission } from '#/lib/permissions'
import { DeleteTeamDialog } from '#/components/access-control/DeleteTeamDialog'
import { InfoBlock } from '#/components/InfoBlock'
import { entityColor } from '#/lib/entity-colors'
import { getInitials } from '#/lib/initials'
import { cn } from '#/lib/utils'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from '#/components/ui/alert-dialog'
import { Button } from '#/components/ui/button'
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from '#/components/ui/breadcrumb'
import { Card, CardContent, CardHeader, CardTitle } from '#/components/ui/card'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '#/components/ui/dialog'
import { UserAvatar } from '#/components/UserAvatar'
import { RoutePending } from '#/components/RoutePending'
import { SearchInput } from '#/components/SearchInput'
import { TableColumnHeader } from '#/components/TableColumnHeader'
import { Input } from '#/components/ui/input'
import { Label } from '#/components/ui/label'
import { Skeleton } from '#/components/ui/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '#/components/ui/table'

export const Route = createFileRoute('/orgs/$org_slug/teams/$team_slug')({
  component: OrganizationTeamContextPage,
  pendingComponent: RoutePending,
})

function OrganizationTeamContextPage() {
  const { org_slug: orgSlug, team_slug: teamSlug } = Route.useParams()
  const queryClient = useQueryClient()
  const [isAddingMember, setIsAddingMember] = useState(false)
  const [isEditingTeam, setIsEditingTeam] = useState(false)
  const [editName, setEditName] = useState('')
  const [editNameError, setEditNameError] = useState<string>()
  const {
    searchText,
    setSearchText,
    debouncedQuery: memberSearch,
    clearSearch,
  } = useDebouncedQueryText()
  const { query: membersQuery, toggleSort: toggleMembersSort } = useListPageState({
    page: 1,
    page_size: 25,
    sort: 'created_at',
    order: 'asc',
  })
  const effectivePermissions = useQuery(orgEffectivePermissionsQueryOptions(orgSlug, 'org'))
  const canReadTeam = hasPermission(effectivePermissions.data?.permissions, permission.orgRead)
  const team = useQuery({
    ...orgTeamQueryOptions(orgSlug, teamSlug),
    enabled: canReadTeam,
  })
  const members = useQuery({
    ...orgTeamMembersQueryOptions(orgSlug, teamSlug, membersQuery),
    enabled: canReadTeam,
  })
  const orgMembers = useQuery({
    ...orgMembersQueryOptions(orgSlug, {
      page: 1,
      page_size: 8,
      sort: 'name',
      order: 'asc',
      q: memberSearch,
    }),
    enabled: isAddingMember && canReadTeam,
  })
  const memberItems = members.data?.items ?? []
  const existingMemberIDs = new Set(memberItems.map((member) => member.account_id))
  const displayName = team.data?.name ?? teamSlug
  const { organizationName } = usePageTitleScope()
  usePageTitle(displayName, organizationName)
  const canManageTeam =
    canReadTeam && hasPermission(effectivePermissions.data?.permissions, permission.orgWrite)
  const canManageMembers = canManageTeam

  useEffect(() => {
    if (!canReadTeam || !team.error) {
      return
    }
    toast.error(errorMessage(team.error, 'Failed to load team'))
  }, [canReadTeam, team.error])

  useEffect(() => {
    if (!canReadTeam || !members.error) {
      return
    }
    toast.error(errorMessage(members.error, 'Failed to load team members'))
  }, [canReadTeam, members.error])

  useEffect(() => {
    if (!effectivePermissions.error) {
      return
    }
    toast.error(errorMessage(effectivePermissions.error, 'Failed to load team permissions'))
  }, [effectivePermissions.error])

  useEffect(() => {
    if (!canReadTeam || !orgMembers.error) {
      return
    }
    toast.error(errorMessage(orgMembers.error, 'Failed to load members'))
  }, [canReadTeam, orgMembers.error])

  const addMember = useMutation({
    mutationFn: async (accountID: number) => addOrgTeamMember(orgSlug, teamSlug, accountID),
    onSuccess: async (_, accountID) => {
      toast.success('Done')
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: queryKeys.orgTeamMembersScope(orgSlug, teamSlug),
        }),
        queryClient.invalidateQueries({
          queryKey: queryKeys.orgMemberTeamsScope(orgSlug, accountID),
        }),
      ])
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to add team member'))
    },
  })

  const removeMember = useMutation({
    mutationFn: async (accountID: number) => removeOrgTeamMember(orgSlug, teamSlug, accountID),
    onSuccess: async (removal, accountID) => {
      toastAccessChange('Done', removal)
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: queryKeys.orgTeamMembersScope(orgSlug, teamSlug),
        }),
        queryClient.invalidateQueries({
          queryKey: queryKeys.orgMemberTeamsScope(orgSlug, accountID),
        }),
      ])
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to remove team member'))
    },
  })

  const updateTeam = useMutation({
    mutationFn: async () =>
      updateOrgTeam(orgSlug, teamSlug, {
        name: editName.trim(),
      }),
    onSuccess: async () => {
      setIsEditingTeam(false)
      toast.success('Team updated')
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.orgTeam(orgSlug, teamSlug) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.orgTeamsScope(orgSlug) }),
      ])
    },
    onError: (error) => {
      if (isApiError(error) && error.fieldErrors?.name) {
        setEditNameError(error.fieldErrors.name)
        return
      }
      toast.error(errorMessage(error, 'Failed to update team'))
    },
  })

  function resetAddMember() {
    clearSearch()
  }

  function openEditTeam() {
    if (!team.data) return
    setEditName(team.data.name)
    setEditNameError(undefined)
    setIsEditingTeam(true)
  }

  function submitEditTeam(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!editName.trim()) {
      setEditNameError('Name is required.')
      return
    }
    setEditNameError(undefined)
    void updateTeam.mutateAsync().catch(() => {})
  }

  return (
    <div className="flex flex-col gap-8">
      <div className="flex flex-col gap-4">
        <Breadcrumb>
          <BreadcrumbList>
            <BreadcrumbItem>
              <BreadcrumbLink
                render={<Link to="/orgs/$org_slug/teams" params={{ org_slug: orgSlug }} />}
              >
                Teams
              </BreadcrumbLink>
            </BreadcrumbItem>
            <BreadcrumbSeparator />
            <BreadcrumbItem>
              <BreadcrumbPage>{displayName}</BreadcrumbPage>
            </BreadcrumbItem>
          </BreadcrumbList>
        </Breadcrumb>

        <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div className="flex min-w-0 items-center gap-3">
            {team.data ? (
              <div
                className={cn(
                  'flex size-10 shrink-0 items-center justify-center rounded-md text-sm font-semibold',
                  entityColor(team.data.name),
                )}
              >
                {getInitials(team.data.name, 'T')}
              </div>
            ) : (
              <Skeleton className="size-10 shrink-0 rounded-md" />
            )}
            <div className="min-w-0">
              <h1 className="font-heading text-2xl font-semibold tracking-tight text-balance">
                {displayName}
              </h1>
              {team.data ? (
                <p className="mt-0.5 text-sm text-muted-foreground">@{team.data.slug}</p>
              ) : null}
            </div>
          </div>

          {team.data && canManageTeam ? (
            <div className="flex shrink-0 gap-2">
              <Dialog
                open={isEditingTeam}
                onOpenChange={(open) => {
                  setIsEditingTeam(open)
                  if (open) openEditTeam()
                }}
              >
                <DialogTrigger render={<Button variant="outline" />}>Edit</DialogTrigger>
                <DialogContent>
                  <DialogHeader>
                    <DialogTitle>Edit team</DialogTitle>
                    <DialogDescription>Update the name shown for this team.</DialogDescription>
                  </DialogHeader>
                  <form className="mt-6 flex flex-col gap-4" onSubmit={submitEditTeam}>
                    <div className="flex flex-col gap-2">
                      <Label htmlFor="edit-team-name">Name</Label>
                      <Input
                        id="edit-team-name"
                        value={editName}
                        onChange={(event) => {
                          setEditName(event.target.value)
                          setEditNameError(undefined)
                        }}
                        aria-invalid={editNameError ? true : undefined}
                        disabled={updateTeam.isPending}
                      />
                      {editNameError ? (
                        <p className="text-sm text-destructive">{editNameError}</p>
                      ) : null}
                    </div>
                    <DialogFooter>
                      <DialogClose
                        render={
                          <Button type="button" variant="ghost" disabled={updateTeam.isPending} />
                        }
                      >
                        Cancel
                      </DialogClose>
                      <Button type="submit" disabled={updateTeam.isPending}>
                        {updateTeam.isPending ? 'Saving...' : 'Save'}
                      </Button>
                    </DialogFooter>
                  </form>
                </DialogContent>
              </Dialog>
              <DeleteTeamDialog orgSlug={orgSlug} team={team.data} />
            </div>
          ) : null}
        </div>
      </div>

      <Card>
        {team.isError ? (
          <CardContent>
            <ContextMessage icon="user-group" message="Failed to load team." />
          </CardContent>
        ) : null}
        {!effectivePermissions.isLoading && !canReadTeam ? (
          <CardContent>
            <ContextMessage
              icon="user-group"
              message="You do not have permission to view this team."
            />
          </CardContent>
        ) : null}
        {effectivePermissions.isLoading || team.isLoading ? (
          <div className="grid gap-5 px-6 py-5 sm:grid-cols-3">
            {Array.from({ length: 3 }).map((_, i) => (
              <div key={i} className="flex flex-col gap-1.5 border-l-2 border-border pl-3">
                <Skeleton className="h-2.5 w-16" />
                <Skeleton className="h-4 w-24" />
              </div>
            ))}
          </div>
        ) : null}
        {team.data ? (
          <div className="grid gap-5 px-6 py-5 sm:grid-cols-3">
            <InfoBlock label="Team ID" value={String(team.data.id)} />
            <InfoBlock label="Created" value={formatDate(team.data.created_at)} />
            <InfoBlock label="Team members" value={String(members.data?.total ?? 0)} />
          </div>
        ) : null}
      </Card>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between border-b border-border">
          <CardTitle>Team members</CardTitle>
          {canManageMembers ? (
            <Dialog
              open={isAddingMember}
              onOpenChange={(open) => {
                setIsAddingMember(open)
                if (!open) {
                  resetAddMember()
                }
              }}
            >
              <DialogTrigger render={<Button />}>
                <Icon name="plus-sign" size={20} data-icon="inline-start" />
                Add team member
              </DialogTrigger>
              <DialogContent>
                <DialogHeader>
                  <DialogTitle>Add team member</DialogTitle>
                </DialogHeader>
                <div className="mt-6 flex flex-col gap-4">
                  <SearchInput
                    value={searchText}
                    onValueChange={setSearchText}
                    onClear={clearSearch}
                    placeholder="Search members"
                    className="max-w-none"
                  />

                  <div className="min-h-64">
                    <Table>
                      <TableBody>
                        {orgMembers.isLoading ? <OrgMembersPickerSkeleton /> : null}
                        {orgMembers.isError ? (
                          <MessageRow
                            colSpan={2}
                            icon="user-multiple"
                            message="Failed to load members."
                          />
                        ) : null}
                        {!orgMembers.isLoading &&
                        !orgMembers.isError &&
                        (orgMembers.data?.items ?? []).length === 0 ? (
                          <MessageRow
                            colSpan={2}
                            icon="user-multiple"
                            message="No members found."
                          />
                        ) : null}
                        {!orgMembers.isLoading && !orgMembers.isError
                          ? (orgMembers.data?.items ?? []).map((member) => (
                              <OrgMemberPickerRow
                                key={member.account_id}
                                member={member}
                                isExistingMember={existingMemberIDs.has(member.account_id)}
                                isPending={addMember.isPending}
                                onAdd={(accountID) => addMember.mutate(accountID)}
                              />
                            ))
                          : null}
                      </TableBody>
                    </Table>
                  </div>
                </div>
                <DialogFooter>
                  <DialogClose render={<Button type="button" variant="ghost" />}>Close</DialogClose>
                </DialogFooter>
              </DialogContent>
            </Dialog>
          ) : null}
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>
                  <TableColumnHeader label="Team member" />
                </TableHead>
                <TableHead>
                  <TableColumnHeader
                    label="Added"
                    sort="created_at"
                    currentSort={membersQuery.sort}
                    currentOrder={membersQuery.order}
                    onSortChange={toggleMembersSort}
                  />
                </TableHead>
                {canManageMembers ? (
                  <TableHead className="text-end">
                    <TableColumnHeader label="Actions" />
                  </TableHead>
                ) : null}
              </TableRow>
            </TableHeader>
            <TableBody>
              {effectivePermissions.isLoading || members.isLoading ? (
                <MembersTableSkeleton />
              ) : null}
              {members.isError ? (
                <MessageRow
                  colSpan={canManageMembers ? 3 : 2}
                  icon="user-multiple"
                  message="Failed to load team members."
                />
              ) : null}
              {!effectivePermissions.isLoading && !canReadTeam ? (
                <MessageRow
                  colSpan={canManageMembers ? 3 : 2}
                  icon="user-multiple"
                  message="You do not have permission to view team members."
                />
              ) : null}
              {!effectivePermissions.isLoading &&
              canReadTeam &&
              !members.isLoading &&
              !members.isError &&
              memberItems.length === 0 ? (
                <MessageRow
                  colSpan={canManageMembers ? 3 : 2}
                  icon="user-multiple"
                  message="This team does not have any members."
                />
              ) : null}
              {!effectivePermissions.isLoading &&
              canReadTeam &&
              !members.isLoading &&
              !members.isError
                ? memberItems.map((member) => (
                    <MemberRow
                      key={member.account_id}
                      orgSlug={orgSlug}
                      member={member}
                      canManageMembers={canManageMembers}
                      isRemoving={removeMember.isPending}
                      onRemove={(accountID) => removeMember.mutate(accountID)}
                    />
                  ))
                : null}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
    </div>
  )
}

function MemberRow({
  orgSlug,
  member,
  canManageMembers,
  isRemoving,
  onRemove,
}: {
  orgSlug: string
  member: TeamMember
  canManageMembers: boolean
  isRemoving: boolean
  onRemove: (accountID: number) => void
}) {
  const displayName = member.name || member.email

  return (
    <TableRow>
      <TableCell>
        <Link
          to="/orgs/$org_slug/users/$account_id"
          params={{ org_slug: orgSlug, account_id: String(member.account_id) }}
          className="flex min-w-0 items-center gap-3"
        >
          <UserAvatar value={displayName} />
          <div className="min-w-0">
            <div className="truncate font-medium text-foreground">{displayName}</div>
            <div className="truncate text-muted-foreground">{member.email}</div>
          </div>
        </Link>
      </TableCell>
      <TableCell className="text-muted-foreground">{formatDate(member.created_at)}</TableCell>
      {canManageMembers ? (
        <TableCell className="text-end">
          <AlertDialog>
            <AlertDialogTrigger render={<Button variant="destructive" disabled={isRemoving} />}>
              Remove
            </AlertDialogTrigger>
            <AlertDialogContent size="sm">
              <AlertDialogHeader>
                <AlertDialogTitle>Remove team member?</AlertDialogTitle>
                <AlertDialogDescription>
                  This will remove {displayName} from this team. Access granted through this team
                  will no longer apply.
                </AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel variant="ghost" disabled={isRemoving}>
                  Cancel
                </AlertDialogCancel>
                <AlertDialogAction
                  variant="destructive"
                  disabled={isRemoving}
                  onClick={() => onRemove(member.account_id)}
                >
                  Remove
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        </TableCell>
      ) : null}
    </TableRow>
  )
}

function OrgMemberPickerRow({
  member,
  isExistingMember,
  isPending,
  onAdd,
}: {
  member: OrgMember
  isExistingMember: boolean
  isPending: boolean
  onAdd: (accountID: number) => void
}) {
  const displayName = member.name || member.email

  return (
    <TableRow>
      <TableCell>
        <div className="flex min-w-0 items-center gap-3">
          <UserAvatar value={displayName} />
          <div className="min-w-0">
            <div className="truncate font-medium text-foreground">{displayName}</div>
            <div className="truncate text-muted-foreground">{member.email}</div>
          </div>
        </div>
      </TableCell>
      <TableCell className="text-end">
        <Button
          variant={isExistingMember ? 'outline' : 'default'}
          disabled={isExistingMember || isPending}
          onClick={() => onAdd(member.account_id)}
        >
          {isExistingMember ? 'Added' : 'Add'}
        </Button>
      </TableCell>
    </TableRow>
  )
}

function OrgMembersPickerSkeleton() {
  return (
    <>
      {Array.from({ length: 4 }).map((_, index) => (
        <TableRow key={index}>
          <TableCell>
            <div className="flex items-center gap-3">
              <Skeleton className="size-8 rounded-full" />
              <div className="flex flex-col gap-2">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-3 w-48" />
              </div>
            </div>
          </TableCell>
          <TableCell className="text-end">
            <Skeleton className="ms-auto h-7 w-14" />
          </TableCell>
        </TableRow>
      ))}
    </>
  )
}

function MembersTableSkeleton() {
  return (
    <>
      {Array.from({ length: 3 }).map((_, index) => (
        <TableRow key={index}>
          <TableCell>
            <div className="flex items-center gap-3">
              <Skeleton className="size-8 rounded-full" />
              <div className="flex flex-col gap-2">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-3 w-48" />
              </div>
            </div>
          </TableCell>
          <TableCell>
            <Skeleton className="h-4 w-24" />
          </TableCell>
        </TableRow>
      ))}
    </>
  )
}

function ContextMessage({
  icon,
  message,
}: {
  icon: import('#/lib/icons').AppIcon
  message: string
}) {
  return (
    <div className="flex min-h-40 flex-col items-center justify-center gap-3 text-center">
      <Icon name={icon} size={20} className="size-10 text-muted-foreground" />
      <p className="font-medium text-foreground">{message}</p>
    </div>
  )
}

function MessageRow({
  colSpan,
  icon,
  message,
}: {
  colSpan: number
  icon: import('#/lib/icons').AppIcon
  message: string
}) {
  return (
    <TableRow>
      <TableCell colSpan={colSpan}>
        <ContextMessage icon={icon} message={message} />
      </TableCell>
    </TableRow>
  )
}
