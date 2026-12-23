import { errorMessage } from '#/lib/api/errors'
import { useWorkspacePageTitle } from '#/lib/page-title'
import { formatDate } from '#/lib/format'
import { useEffect, useState } from 'react'
import { queryKeys } from '#/lib/api/query-keys'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useNavigate, useRouter } from '@tanstack/react-router'
import { Icon } from '#/lib/icons'
import { toast } from 'sonner'
import { toastAccessChange } from '#/lib/toast-access-change'
import { useDebouncedQueryText } from '#/hooks/use-debounced-query-text'
import { useListPageState } from '#/hooks/use-list-page-state'
import {
  orgEffectivePermissionsQueryOptions,
  orgMembersQueryOptions,
  orgWorkspaceEffectiveMembersQueryOptions,
  orgWorkspaceMembersQueryOptions,
  addWorkspaceUser,
  removeWorkspaceUser,
} from '#/lib/api/query'
import type {
  OrgMember,
  WorkspaceEffectiveMember,
  WorkspaceMember,
  WorkspaceMembershipSource,
} from '#/lib/api/types'
import { hasPermission, permission } from '#/lib/permissions'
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
import { Card, CardContent } from '#/components/ui/card'
import { Checkbox } from '#/components/ui/checkbox'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '#/components/ui/dialog'
import { UserAvatar } from '#/components/UserAvatar'
import { SectionTabNav } from '#/components/SectionTabNav'
import { PaginationFooter } from '#/components/PaginationFooter'
import { RoutePending } from '#/components/RoutePending'
import { SearchInput } from '#/components/SearchInput'
import { Skeleton } from '#/components/ui/skeleton'
import { TableEmptyState } from '#/components/EmptyState'
import { TableColumnHeader } from '#/components/TableColumnHeader'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '#/components/ui/table'

export const Route = createFileRoute('/orgs/$org_slug/workspaces/$workspace_id/users')({
  component: WorkspaceUsersPage,
  pendingComponent: RoutePending,
})

function WorkspaceUsersPage() {
  useWorkspacePageTitle('Workspace members')
  const { org_slug: orgSlug, workspace_id: workspaceId } = Route.useParams()
  const queryClient = useQueryClient()
  const [isAddingUser, setIsAddingUser] = useState(false)
  const [includeInheritedUsers, setIncludeInheritedUsers] = useState(false)
  const {
    searchText: pickerSearchText,
    setSearchText: setPickerSearchText,
    debouncedQuery: pickerSearch,
    clearSearch: clearPickerSearch,
  } = useDebouncedQueryText()
  const { query, searchText, setSearchText, clearSearch, setPage, setPageSize, toggleSort } =
    useListPageState({
      page: 1,
      page_size: 10,
      sort: 'name',
      order: 'asc',
      q: '',
    })

  const effectivePermissions = useQuery(
    orgEffectivePermissionsQueryOptions(orgSlug, 'workspace', workspaceId),
  )
  const canReadUsers = hasPermission(effectivePermissions.data?.permissions, permission.policyRead)
  const canModifyUsers = hasPermission(
    effectivePermissions.data?.permissions,
    permission.policyModify,
  )
  const directMembers = useQuery({
    ...orgWorkspaceMembersQueryOptions(orgSlug, workspaceId, query),
    enabled: canReadUsers,
  })
  const effectiveMembers = useQuery({
    ...orgWorkspaceEffectiveMembersQueryOptions(orgSlug, workspaceId, query),
    enabled: canReadUsers && includeInheritedUsers,
  })
  const orgMembers = useQuery({
    ...orgMembersQueryOptions(orgSlug, {
      page: 1,
      page_size: 10,
      sort: 'name',
      order: 'asc',
      q: pickerSearch,
    }),
    enabled: isAddingUser && canModifyUsers,
  })

  const activeMembers = includeInheritedUsers ? effectiveMembers : directMembers
  const items: WorkspaceUserRowItem[] = includeInheritedUsers
    ? (effectiveMembers.data?.items ?? [])
    : (directMembers.data?.items ?? []).map(workspaceMemberToRowItem)
  const existingAccountIds = new Set(
    (directMembers.data?.items ?? []).map((member) => member.account_id),
  )
  const page = activeMembers.data?.page ?? Number(query.page ?? 1)
  const pageSize = activeMembers.data?.page_size ?? Number(query.page_size ?? 10)
  const total = activeMembers.data?.total ?? 0
  const pageCount = total > 0 ? Math.ceil(total / pageSize) : 1
  const tableColumnCount = 2 + (includeInheritedUsers ? 1 : 0) + (canModifyUsers ? 1 : 0)

  useEffect(() => {
    if (!effectivePermissions.error) return
    toast.error(errorMessage(effectivePermissions.error, 'Failed to load permissions'))
  }, [effectivePermissions.error])

  useEffect(() => {
    if (!canReadUsers || !activeMembers.error) return
    toast.error(errorMessage(activeMembers.error, 'Failed to load workspace members'))
  }, [canReadUsers, activeMembers.error])

  useEffect(() => {
    if (!isAddingUser || !canModifyUsers || !orgMembers.error) return
    toast.error(errorMessage(orgMembers.error, 'Failed to load organization members'))
  }, [canModifyUsers, isAddingUser, orgMembers.error])

  const addUser = useMutation({
    mutationFn: async (accountId: number) => addWorkspaceUser(orgSlug, workspaceId, accountId),
    onSuccess: async () => {
      toast.success('Workspace member added')
      await invalidateWorkspaceUserQueries(queryClient, orgSlug, workspaceId)
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to add workspace member'))
    },
  })

  const removeUser = useMutation({
    mutationFn: async (accountId: number) => removeWorkspaceUser(orgSlug, workspaceId, accountId),
    onSuccess: async (removal) => {
      toastAccessChange('Workspace member removed', removal)
      await invalidateWorkspaceUserQueries(queryClient, orgSlug, workspaceId)
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to remove workspace member'))
    },
  })

  return (
    <div className="flex flex-col">
      <SectionTabNav
        tabs={[
          {
            label: 'Workspace members',
            to: '/orgs/$org_slug/workspaces/$workspace_id/users',
            params: { org_slug: orgSlug, workspace_id: workspaceId },
            isActive: true,
          },
          {
            label: 'Teams',
            to: '/orgs/$org_slug/workspaces/$workspace_id/teams',
            params: { org_slug: orgSlug, workspace_id: workspaceId },
            isActive: false,
          },
        ]}
      />

      <div className="flex flex-col gap-6 pt-6">
        <div className="flex flex-col gap-3">
          <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
            <div className="flex flex-col gap-1.5">
              <h1 className="font-heading text-2xl font-semibold tracking-tight">
                Workspace members
              </h1>
              <p className="text-sm text-muted-foreground">
                {!activeMembers.isLoading && total > 0
                  ? `${total} workspace member${total !== 1 ? 's' : ''}`
                  : includeInheritedUsers
                    ? 'Members added directly or through a team.'
                    : 'Members added directly to this workspace.'}
              </p>
            </div>
            {canModifyUsers ? (
              <Dialog
                open={isAddingUser}
                onOpenChange={(open) => {
                  setIsAddingUser(open)
                  if (!open) clearPickerSearch()
                }}
              >
                <DialogTrigger render={<Button />}>
                  <Icon name="plus-sign" size={20} data-icon="inline-start" />
                  Add workspace member
                </DialogTrigger>
                <DialogContent>
                  <DialogHeader>
                    <DialogTitle>Add workspace member</DialogTitle>
                  </DialogHeader>
                  <div className="mt-6 flex flex-col gap-4">
                    <SearchInput
                      value={pickerSearchText}
                      onValueChange={setPickerSearchText}
                      onClear={clearPickerSearch}
                      placeholder="Search organization members"
                      className="max-w-none"
                    />
                    <div className="min-h-64">
                      <Table>
                        <TableBody>
                          {orgMembers.isLoading ? <UserPickerSkeleton /> : null}
                          {orgMembers.isError ? (
                            <MessageRow
                              colSpan={2}
                              icon="user-multiple"
                              message="Failed to load organization members."
                            />
                          ) : null}
                          {!orgMembers.isLoading &&
                          !orgMembers.isError &&
                          (orgMembers.data?.items ?? []).length === 0 ? (
                            <MessageRow
                              colSpan={2}
                              icon="user-multiple"
                              message="No organization members found."
                            />
                          ) : null}
                          {!orgMembers.isLoading && !orgMembers.isError
                            ? (orgMembers.data?.items ?? []).map((member) => (
                                <UserPickerRow
                                  key={member.account_id}
                                  member={member}
                                  isExistingMember={existingAccountIds.has(member.account_id)}
                                  isPending={addUser.isPending}
                                  onAdd={(accountId) => addUser.mutate(accountId)}
                                />
                              ))
                            : null}
                        </TableBody>
                      </Table>
                    </div>
                  </div>
                  <DialogFooter>
                    <DialogClose render={<Button type="button" variant="ghost" />}>
                      Close
                    </DialogClose>
                  </DialogFooter>
                </DialogContent>
              </Dialog>
            ) : null}
          </div>

          <div className="flex flex-col gap-3 sm:flex-row sm:items-center">
            <SearchInput
              value={searchText}
              onValueChange={setSearchText}
              onClear={clearSearch}
              placeholder="Search workspace members"
            />
            <label className="flex shrink-0 cursor-pointer items-center gap-2 text-sm text-muted-foreground">
              <Checkbox
                checked={includeInheritedUsers}
                onCheckedChange={(checked) => {
                  setIncludeInheritedUsers(checked === true)
                  setPage(1)
                }}
              />
              Show members added through a team
            </label>
          </div>
        </div>

        <Card>
          <CardContent>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>
                    <TableColumnHeader
                      label="Workspace member"
                      sort="name"
                      currentSort={query.sort}
                      currentOrder={query.order}
                      onSortChange={toggleSort}
                    />
                  </TableHead>
                  <TableHead>
                    <TableColumnHeader
                      label="Added"
                      sort="created_at"
                      currentSort={query.sort}
                      currentOrder={query.order}
                      onSortChange={toggleSort}
                    />
                  </TableHead>
                  {includeInheritedUsers ? (
                    <TableHead>
                      <TableColumnHeader label="Source" />
                    </TableHead>
                  ) : null}
                  {canModifyUsers ? (
                    <TableHead className="text-end">
                      <TableColumnHeader label="Actions" />
                    </TableHead>
                  ) : null}
                </TableRow>
              </TableHeader>
              <TableBody>
                {effectivePermissions.isLoading || activeMembers.isLoading ? (
                  <UsersTableSkeleton
                    canModifyUsers={canModifyUsers}
                    includeSource={includeInheritedUsers}
                  />
                ) : null}
                {activeMembers.isError ? (
                  <TableEmptyState
                    colSpan={tableColumnCount}
                    icon="user-multiple"
                    message="Failed to load workspace members."
                  />
                ) : null}
                {!effectivePermissions.isLoading && !canReadUsers ? (
                  <TableEmptyState
                    colSpan={tableColumnCount}
                    icon="user-multiple"
                    message="You do not have permission to view workspace members."
                  />
                ) : null}
                {!effectivePermissions.isLoading &&
                canReadUsers &&
                !activeMembers.isLoading &&
                !activeMembers.isError &&
                items.length === 0 ? (
                  <TableEmptyState
                    colSpan={tableColumnCount}
                    icon="user-multiple"
                    message={
                      query.q
                        ? 'No workspace members matched your search.'
                        : includeInheritedUsers
                          ? 'No workspace members found.'
                          : 'No members were added directly to this workspace.'
                    }
                  />
                ) : null}
                {!effectivePermissions.isLoading &&
                canReadUsers &&
                !activeMembers.isLoading &&
                !activeMembers.isError
                  ? items.map((member) => (
                      <WorkspaceUserRow
                        key={member.account_id}
                        orgSlug={orgSlug}
                        member={member}
                        canModifyUsers={canModifyUsers}
                        showSource={includeInheritedUsers}
                        isRemoving={removeUser.isPending}
                        onRemove={(accountId) => removeUser.mutate(accountId)}
                      />
                    ))
                  : null}
              </TableBody>
            </Table>
          </CardContent>
        </Card>

        {canReadUsers && !activeMembers.isLoading && !activeMembers.isError && items.length > 0 ? (
          <PaginationFooter
            itemLabel="workspace members"
            page={page}
            pageCount={pageCount}
            pageSize={pageSize}
            total={total}
            isFetching={activeMembers.isFetching}
            onPageChange={setPage}
            onPageSizeChange={setPageSize}
          />
        ) : null}
      </div>
    </div>
  )
}

function UserPickerRow({
  member,
  isExistingMember,
  isPending,
  onAdd,
}: {
  member: OrgMember
  isExistingMember: boolean
  isPending: boolean
  onAdd: (accountId: number) => void
}) {
  return (
    <TableRow>
      <TableCell>
        <div className="flex min-w-0 items-center gap-3">
          <UserAvatar value={member.name || member.email} fallback="?" />
          <div className="min-w-0">
            <div className="truncate font-medium text-foreground">
              {member.name || member.email}
            </div>
            <div className="truncate text-sm text-muted-foreground">{member.email}</div>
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

function WorkspaceUserRow({
  orgSlug,
  member,
  canModifyUsers,
  showSource,
  isRemoving,
  onRemove,
}: {
  orgSlug: string
  member: WorkspaceUserRowItem
  canModifyUsers: boolean
  showSource: boolean
  isRemoving: boolean
  onRemove: (accountId: number) => void
}) {
  const router = useRouter()
  const navigate = useNavigate()

  function preload() {
    void router.preloadRoute({
      to: '/orgs/$org_slug/users/$account_id',
      params: { org_slug: orgSlug, account_id: String(member.account_id) },
    })
  }

  function open() {
    void navigate({
      to: '/orgs/$org_slug/users/$account_id',
      params: { org_slug: orgSlug, account_id: String(member.account_id) },
    })
  }

  return (
    <TableRow
      className="cursor-pointer"
      tabIndex={0}
      role="link"
      onFocus={preload}
      onMouseEnter={preload}
      onClick={open}
      onKeyDown={(event) => {
        if (event.target !== event.currentTarget) return
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault()
          open()
        }
      }}
    >
      <TableCell>
        <div className="flex min-w-0 items-center gap-3">
          <UserAvatar value={member.name || member.email} fallback="?" />
          <div className="min-w-0">
            <div className="truncate font-medium text-foreground">
              {member.name || member.email}
            </div>
            <div className="truncate text-sm text-muted-foreground">{member.email}</div>
          </div>
        </div>
      </TableCell>
      <TableCell className="text-muted-foreground">{formatDate(member.created_at)}</TableCell>
      {showSource ? (
        <TableCell>
          <MembershipSourceBadges sources={member.membership_sources} />
        </TableCell>
      ) : null}
      {canModifyUsers ? (
        <TableCell className="text-end" onClick={(e) => e.stopPropagation()}>
          {member.is_direct_member ? (
            <AlertDialog>
              <AlertDialogTrigger render={<Button variant="destructive" disabled={isRemoving} />}>
                Remove
              </AlertDialogTrigger>
              <AlertDialogContent size="sm">
                <AlertDialogHeader>
                  <AlertDialogTitle>Remove workspace member?</AlertDialogTitle>
                  <AlertDialogDescription>
                    This removes {member.name || member.email} from direct workspace membership.
                    {member.membership_sources.some((s) => s.type === 'team')
                      ? ' They may still be a workspace member through a team.'
                      : ' Permissions granted through workspace membership will no longer apply.'}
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
          ) : (
            <Badge variant="outline" className="text-muted-foreground">
              Inherited
            </Badge>
          )}
        </TableCell>
      ) : null}
    </TableRow>
  )
}

function MembershipSourceBadges({ sources }: { sources: WorkspaceMembershipSource[] }) {
  const teamSources = sources.filter((s) => s.type === 'team')
  const hasDirectSource = sources.some((s) => s.type === 'direct')

  return (
    <div className="flex flex-wrap gap-1.5">
      {hasDirectSource ? <Badge variant="outline">Direct</Badge> : null}
      {teamSources.map((source) => (
        <Badge
          key={`${source.team_id ?? source.team_slug}-${source.team_name ?? 'team'}`}
          variant="outline"
        >
          {source.team_name || source.team_slug || 'Team'}
        </Badge>
      ))}
    </div>
  )
}

function UserPickerSkeleton() {
  return (
    <>
      {Array.from({ length: 4 }).map((_, index) => (
        <TableRow key={index}>
          <TableCell>
            <div className="flex items-center gap-3">
              <Skeleton className="size-8 rounded-md" />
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

function UsersTableSkeleton({
  canModifyUsers,
  includeSource,
}: {
  canModifyUsers: boolean
  includeSource: boolean
}) {
  return (
    <>
      {Array.from({ length: 5 }).map((_, index) => (
        <TableRow key={index}>
          <TableCell>
            <div className="flex items-center gap-3">
              <Skeleton className="size-8 rounded-md" />
              <div className="flex flex-col gap-2">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-3 w-48" />
              </div>
            </div>
          </TableCell>
          <TableCell>
            <Skeleton className="h-4 w-24" />
          </TableCell>
          {includeSource ? (
            <TableCell>
              <Skeleton className="h-5 w-20 rounded-full" />
            </TableCell>
          ) : null}
          {canModifyUsers ? (
            <TableCell className="text-end">
              <Skeleton className="ms-auto h-8 w-20" />
            </TableCell>
          ) : null}
        </TableRow>
      ))}
    </>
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
        <div className="flex min-h-40 flex-col items-center justify-center gap-3 text-center">
          <Icon name={icon} size={20} className="size-10 text-muted-foreground" />
          <p className="font-medium text-foreground">{message}</p>
        </div>
      </TableCell>
    </TableRow>
  )
}

type WorkspaceUserRowItem = WorkspaceEffectiveMember

function workspaceMemberToRowItem(member: WorkspaceMember): WorkspaceUserRowItem {
  return {
    ...member,
    is_direct_member: true,
    membership_sources: [{ type: 'direct', created_at: member.created_at }],
  }
}

async function invalidateWorkspaceUserQueries(
  queryClient: ReturnType<typeof useQueryClient>,
  orgSlug: string,
  workspaceId: string,
) {
  await Promise.all([
    queryClient.invalidateQueries({
      queryKey: queryKeys.orgWorkspaceMembersScope(orgSlug, workspaceId),
    }),
    queryClient.invalidateQueries({
      queryKey: queryKeys.orgWorkspaceEffectiveMembersScope(orgSlug, workspaceId),
    }),
  ])
}
