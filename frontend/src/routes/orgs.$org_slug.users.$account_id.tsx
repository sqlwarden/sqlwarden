import { errorMessage } from '#/lib/api/errors'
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
  orgMemberQueryOptions,
  orgMemberTeamsQueryOptions,
  orgTeamsQueryOptions,
  addOrgTeamMember,
  removeOrgTeamMember,
  updateOrgMemberRole,
} from '#/lib/api/query'
import type { Team } from '#/lib/api/types'
import { builtinRole, hasPermission, permission } from '#/lib/permissions'
import { RemoveMemberDialog } from '#/components/access-control/RemoveMemberDialog'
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
import { Badge } from '#/components/ui/badge'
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
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '#/components/ui/dialog'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '#/components/ui/select'
import { UserAvatar } from '#/components/UserAvatar'
import { RoutePending } from '#/components/RoutePending'
import { SearchInput } from '#/components/SearchInput'
import { TableColumnHeader } from '#/components/TableColumnHeader'
import { Skeleton } from '#/components/ui/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '#/components/ui/table'

export const Route = createFileRoute('/orgs/$org_slug/users/$account_id')({
  component: OrganizationUserContextPage,
  pendingComponent: RoutePending,
})

function OrganizationUserContextPage() {
  const { org_slug: orgSlug, account_id: accountId } = Route.useParams()
  const queryClient = useQueryClient()
  const [isAddingTeam, setIsAddingTeam] = useState(false)
  const {
    searchText,
    setSearchText,
    debouncedQuery: teamSearch,
    clearSearch,
  } = useDebouncedQueryText()
  const { query: teamsQuery, toggleSort: toggleTeamsSort } = useListPageState({
    page: 1,
    page_size: 25,
    sort: 'name',
    order: 'asc',
  })
  const effectivePermissions = useQuery(orgEffectivePermissionsQueryOptions(orgSlug, 'org'))
  const canReadUser = hasPermission(effectivePermissions.data?.permissions, permission.orgRead)
  const member = useQuery({
    ...orgMemberQueryOptions(orgSlug, accountId),
    enabled: canReadUser,
  })
  const teams = useQuery({
    ...orgMemberTeamsQueryOptions(orgSlug, accountId, teamsQuery),
    enabled: canReadUser,
  })
  const orgTeams = useQuery({
    ...orgTeamsQueryOptions(orgSlug, {
      page: 1,
      page_size: 8,
      sort: 'name',
      order: 'asc',
      q: teamSearch,
    }),
    enabled: isAddingTeam && canReadUser,
  })
  const teamItems = teams.data?.items ?? []
  const existingTeamSlugs = new Set(teamItems.map((team) => team.slug))
  const displayName = member.data?.name || member.data?.email || `Member #${accountId}`
  const { organizationName } = usePageTitleScope()
  usePageTitle(displayName, organizationName)
  const canManageMembers =
    canReadUser && hasPermission(effectivePermissions.data?.permissions, permission.orgWrite)
  const canManageTeams = canManageMembers
  const canManageMemberRole =
    canReadUser &&
    hasPermission(effectivePermissions.data?.permissions, permission.orgTransferOwnership)

  useEffect(() => {
    if (!canReadUser || !member.error) {
      return
    }
    toast.error(errorMessage(member.error, 'Failed to load member'))
  }, [canReadUser, member.error])

  useEffect(() => {
    if (!canReadUser || !teams.error) {
      return
    }
    toast.error(errorMessage(teams.error, 'Failed to load teams for this member'))
  }, [canReadUser, teams.error])

  useEffect(() => {
    if (!effectivePermissions.error) {
      return
    }
    toast.error(errorMessage(effectivePermissions.error, 'Failed to load permissions'))
  }, [effectivePermissions.error])

  useEffect(() => {
    if (!canReadUser || !orgTeams.error) {
      return
    }
    toast.error(errorMessage(orgTeams.error, 'Failed to load teams'))
  }, [canReadUser, orgTeams.error])

  const addTeam = useMutation({
    mutationFn: async (teamSlug: string) => addOrgTeamMember(orgSlug, teamSlug, Number(accountId)),
    onSuccess: async (_, teamSlug) => {
      toast.success('Done')
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: queryKeys.orgMemberTeamsScope(orgSlug, accountId),
        }),
        queryClient.invalidateQueries({
          queryKey: queryKeys.orgTeamMembersScope(orgSlug, teamSlug),
        }),
      ])
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to add team'))
    },
  })

  const removeTeam = useMutation({
    mutationFn: async (teamSlug: string) => removeOrgTeamMember(orgSlug, teamSlug, accountId),
    onSuccess: async (removal, teamSlug) => {
      toastAccessChange('Done', removal)
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: queryKeys.orgMemberTeamsScope(orgSlug, accountId),
        }),
        queryClient.invalidateQueries({
          queryKey: queryKeys.orgTeamMembersScope(orgSlug, teamSlug),
        }),
      ])
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to remove team'))
    },
  })

  const updateRole = useMutation({
    mutationFn: async (role: string) => updateOrgMemberRole(orgSlug, accountId, role),
    onSuccess: async (update) => {
      toastAccessChange('Role updated', update)
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.orgMember(orgSlug, accountId) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.orgMembersScope(orgSlug) }),
      ])
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to update role'))
    },
  })

  function resetAddTeam() {
    clearSearch()
  }

  return (
    <div className="flex flex-col gap-8">
      <div className="flex flex-col gap-4">
        <Breadcrumb>
          <BreadcrumbList>
            <BreadcrumbItem>
              <BreadcrumbLink
                render={<Link to="/orgs/$org_slug/users" params={{ org_slug: orgSlug }} />}
              >
                Members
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
            {member.data ? (
              <UserAvatar value={member.data.name || member.data.email} size="lg" />
            ) : (
              <Skeleton className="size-10 shrink-0 rounded-full" />
            )}
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <h1 className="font-heading text-2xl font-semibold tracking-tight text-balance">
                  {displayName}
                </h1>
                {member.data && canManageMemberRole ? (
                  <Select
                    value={member.data.role}
                    onValueChange={(value) => {
                      if (value && value !== member.data?.role) {
                        updateRole.mutate(value)
                      }
                    }}
                    disabled={updateRole.isPending}
                  >
                    <SelectTrigger size="sm" className="w-auto">
                      <SelectValue>{roleLabel(member.data.role)}</SelectValue>
                    </SelectTrigger>
                    <SelectContent>
                      <SelectGroup>
                        <SelectItem value={builtinRole.organizationOwner}>
                          {builtinRole.organizationOwner}
                        </SelectItem>
                        <SelectItem value={builtinRole.organizationAdmin}>
                          {builtinRole.organizationAdmin}
                        </SelectItem>
                        <SelectItem value={builtinRole.organizationMember}>
                          {builtinRole.organizationMember}
                        </SelectItem>
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                ) : member.data ? (
                  <Badge variant={roleBadgeVariant(member.data.role)}>
                    {roleLabel(member.data.role)}
                  </Badge>
                ) : null}
              </div>
              {member.data ? (
                <p className="mt-0.5 text-sm text-muted-foreground">{member.data.email}</p>
              ) : null}
            </div>
          </div>

          {member.data && canManageMembers ? (
            <RemoveMemberDialog orgSlug={orgSlug} member={member.data} />
          ) : null}
        </div>
      </div>

      <Card>
        {member.isError ? (
          <CardContent>
            <ContextMessage icon="user-multiple" message="Failed to load member." />
          </CardContent>
        ) : null}
        {!effectivePermissions.isLoading && !canReadUser ? (
          <CardContent>
            <ContextMessage
              icon="user-multiple"
              message="You do not have permission to view this member."
            />
          </CardContent>
        ) : null}
        {effectivePermissions.isLoading || member.isLoading ? (
          <div className="grid gap-5 px-6 py-5 sm:grid-cols-2">
            {Array.from({ length: 2 }).map((_, i) => (
              <div key={i} className="flex flex-col gap-1.5 border-l-2 border-border pl-3">
                <Skeleton className="h-2.5 w-16" />
                <Skeleton className="h-4 w-24" />
              </div>
            ))}
          </div>
        ) : null}
        {member.data ? (
          <div className="grid gap-5 px-6 py-5 sm:grid-cols-2">
            <InfoBlock label="Account ID" value={String(member.data.account_id)} />
            <InfoBlock label="Joined" value={formatDate(member.data.joined_at)} />
          </div>
        ) : null}
      </Card>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between border-b border-border">
          <CardTitle>Teams</CardTitle>
          {canManageTeams ? (
            <Dialog
              open={isAddingTeam}
              onOpenChange={(open) => {
                setIsAddingTeam(open)
                if (!open) {
                  resetAddTeam()
                }
              }}
            >
              <DialogTrigger render={<Button />}>
                <Icon name="plus-sign" size={20} data-icon="inline-start" />
                Add Team
              </DialogTrigger>
              <DialogContent>
                <DialogHeader>
                  <DialogTitle>Add Team</DialogTitle>
                </DialogHeader>
                <div className="mt-6 flex flex-col gap-4">
                  <SearchInput
                    value={searchText}
                    onValueChange={setSearchText}
                    onClear={clearSearch}
                    placeholder="Search teams"
                    className="max-w-none"
                  />

                  <div className="min-h-64">
                    <Table>
                      <TableBody>
                        {orgTeams.isLoading ? <TeamsPickerSkeleton /> : null}
                        {orgTeams.isError ? (
                          <MessageRow
                            colSpan={2}
                            icon="user-group"
                            message="Failed to load teams."
                          />
                        ) : null}
                        {!orgTeams.isLoading &&
                        !orgTeams.isError &&
                        (orgTeams.data?.items ?? []).length === 0 ? (
                          <MessageRow colSpan={2} icon="user-group" message="No teams found." />
                        ) : null}
                        {!orgTeams.isLoading && !orgTeams.isError
                          ? (orgTeams.data?.items ?? []).map((team) => (
                              <TeamPickerRow
                                key={team.id}
                                team={team}
                                isExistingTeam={existingTeamSlugs.has(team.slug)}
                                isPending={addTeam.isPending}
                                onAdd={(teamSlug) => addTeam.mutate(teamSlug)}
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
                  <TableColumnHeader
                    label="Team"
                    sort="name"
                    currentSort={teamsQuery.sort}
                    currentOrder={teamsQuery.order}
                    onSortChange={toggleTeamsSort}
                  />
                </TableHead>
                <TableHead>
                  <TableColumnHeader
                    label="Created"
                    sort="created_at"
                    currentSort={teamsQuery.sort}
                    currentOrder={teamsQuery.order}
                    onSortChange={toggleTeamsSort}
                  />
                </TableHead>
                {canManageTeams ? (
                  <TableHead className="text-end">
                    <TableColumnHeader label="Actions" />
                  </TableHead>
                ) : null}
              </TableRow>
            </TableHeader>
            <TableBody>
              {effectivePermissions.isLoading || teams.isLoading ? <TeamsTableSkeleton /> : null}
              {teams.isError ? (
                <MessageRow
                  colSpan={canManageTeams ? 3 : 2}
                  icon="user-group"
                  message="Failed to load teams."
                />
              ) : null}
              {!effectivePermissions.isLoading && !canReadUser ? (
                <MessageRow
                  colSpan={canManageTeams ? 3 : 2}
                  icon="user-group"
                  message="You do not have permission to view this member's teams."
                />
              ) : null}
              {!effectivePermissions.isLoading &&
              canReadUser &&
              !teams.isLoading &&
              !teams.isError &&
              teamItems.length === 0 ? (
                <MessageRow
                  colSpan={canManageTeams ? 3 : 2}
                  icon="user-group"
                  message="This member does not belong to any teams."
                />
              ) : null}
              {!effectivePermissions.isLoading && canReadUser && !teams.isLoading && !teams.isError
                ? teamItems.map((team) => (
                    <TeamRow
                      key={team.id}
                      orgSlug={orgSlug}
                      team={team}
                      canManageTeams={canManageTeams}
                      isRemoving={removeTeam.isPending}
                      onRemove={(teamSlug) => removeTeam.mutate(teamSlug)}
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

function TeamPickerRow({
  team,
  isExistingTeam,
  isPending,
  onAdd,
}: {
  team: Team
  isExistingTeam: boolean
  isPending: boolean
  onAdd: (teamSlug: string) => void
}) {
  return (
    <TableRow>
      <TableCell>
        <div className="flex min-w-0 items-center gap-3">
          <div
            className={cn(
              'flex size-8 shrink-0 items-center justify-center rounded-md text-xs font-semibold',
              entityColor(team.name),
            )}
          >
            {getInitials(team.name, 'T')}
          </div>
          <div className="min-w-0">
            <div className="truncate font-medium text-foreground">{team.name}</div>
            <div className="truncate text-muted-foreground">@{team.slug}</div>
          </div>
        </div>
      </TableCell>
      <TableCell className="text-end">
        <Button
          variant={isExistingTeam ? 'outline' : 'default'}
          disabled={isExistingTeam || isPending}
          onClick={() => onAdd(team.slug)}
        >
          {isExistingTeam ? 'Added' : 'Add'}
        </Button>
      </TableCell>
    </TableRow>
  )
}

function TeamsPickerSkeleton() {
  return (
    <>
      {Array.from({ length: 4 }).map((_, index) => (
        <TableRow key={index}>
          <TableCell>
            <div className="flex items-center gap-3">
              <Skeleton className="size-8 rounded-full" />
              <div className="flex flex-col gap-2">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-3 w-24" />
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

function TeamRow({
  orgSlug,
  team,
  canManageTeams,
  isRemoving,
  onRemove,
}: {
  orgSlug: string
  team: Team
  canManageTeams: boolean
  isRemoving: boolean
  onRemove: (teamSlug: string) => void
}) {
  return (
    <TableRow>
      <TableCell>
        <Link
          to="/orgs/$org_slug/teams/$team_slug"
          params={{ org_slug: orgSlug, team_slug: team.slug }}
          className="flex min-w-0 items-center gap-3"
        >
          <div
            className={cn(
              'flex size-8 shrink-0 items-center justify-center rounded-md text-xs font-semibold',
              entityColor(team.name),
            )}
          >
            {getInitials(team.name, 'T')}
          </div>
          <div className="min-w-0">
            <div className="truncate font-medium text-foreground">{team.name}</div>
            <div className="truncate text-muted-foreground">@{team.slug}</div>
          </div>
        </Link>
      </TableCell>
      <TableCell className="text-muted-foreground">{formatDate(team.created_at)}</TableCell>
      {canManageTeams ? (
        <TableCell className="text-end">
          <AlertDialog>
            <AlertDialogTrigger render={<Button variant="destructive" disabled={isRemoving} />}>
              Remove
            </AlertDialogTrigger>
            <AlertDialogContent size="sm">
              <AlertDialogHeader>
                <AlertDialogTitle>Remove member from team?</AlertDialogTitle>
                <AlertDialogDescription>
                  This will remove the member from {team.name}. Access granted through this team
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
                  onClick={() => onRemove(team.slug)}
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

function TeamsTableSkeleton() {
  return (
    <>
      {Array.from({ length: 3 }).map((_, index) => (
        <TableRow key={index}>
          <TableCell>
            <div className="flex items-center gap-3">
              <Skeleton className="size-8 rounded-full" />
              <div className="flex flex-col gap-2">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-3 w-24" />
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

function roleBadgeVariant(role: string): 'default' | 'secondary' | 'outline' {
  if (role === builtinRole.organizationOwner) {
    return 'default'
  }
  if (role === builtinRole.organizationAdmin) {
    return 'secondary'
  }
  return 'outline'
}

function roleLabel(role: string) {
  return role || builtinRole.organizationMember
}
