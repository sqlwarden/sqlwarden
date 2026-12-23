import { errorMessage, isApiError } from '#/lib/api/errors'
import { useWorkspacePageTitle } from '#/lib/page-title'
import { formatDate } from '#/lib/format'
import { useEffect } from 'react'
import { queryKeys } from '#/lib/api/query-keys'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, createFileRoute, useNavigate } from '@tanstack/react-router'
import { Icon } from '#/lib/icons'
import { toast } from 'sonner'
import { toastAccessChange } from '#/lib/toast-access-change'
import {
  orgEffectivePermissionsQueryOptions,
  orgPermissionsQueryOptions,
  orgTeamMembersQueryOptions,
  orgTeamsQueryOptions,
  orgWorkspacePolicyQueryOptions,
  orgWorkspaceRoleQueryOptions,
  deleteWorkspacePolicy,
} from '#/lib/api/query'
import type { PermissionDefinition, TeamMember } from '#/lib/api/types'
import {
  hasPermission,
  permission,
  permissionDefinitionMap,
  permissionDescription,
  permissionDisplayName,
  type Permission,
} from '#/lib/permissions'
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
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from '#/components/ui/breadcrumb'
import { Button } from '#/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '#/components/ui/card'
import { UserAvatar } from '#/components/UserAvatar'
import { RoutePending } from '#/components/RoutePending'
import { Skeleton } from '#/components/ui/skeleton'
import { InfoBlock } from '#/components/InfoBlock'
import {
  groupPermissions,
  PermissionGroupsSkeleton,
} from '#/components/access-control/PermissionGroups'
import { cn } from '#/lib/utils'
import { entityColor } from '#/lib/entity-colors'
import {
  resourceLabelFor,
  subjectDisplayName,
} from './orgs.$org_slug.workspaces.$workspace_id.policies'

export const Route = createFileRoute(
  '/orgs/$org_slug/workspaces/$workspace_id/policies/$binding_id',
)({
  component: WorkspacePolicyContextPage,
  pendingComponent: RoutePending,
})

function WorkspacePolicyContextPage() {
  const { org_slug: orgSlug, workspace_id: workspaceId, binding_id: bindingId } = Route.useParams()
  const queryClient = useQueryClient()
  const navigate = useNavigate()

  const effectivePermissions = useQuery(
    orgEffectivePermissionsQueryOptions(orgSlug, 'workspace', workspaceId),
  )
  const canReadPolicies = hasPermission(
    effectivePermissions.data?.permissions,
    permission.policyRead,
  )
  const canModifyPolicies = hasPermission(
    effectivePermissions.data?.permissions,
    permission.policyModify,
  )

  const binding = useQuery({
    ...orgWorkspacePolicyQueryOptions(orgSlug, workspaceId, bindingId),
    enabled: canReadPolicies,
  })

  const permissionsCatalog = useQuery(orgPermissionsQueryOptions(orgSlug))
  const permissionDefinitions = permissionDefinitionMap(permissionsCatalog.data?.permission_details)

  const role = useQuery({
    ...orgWorkspaceRoleQueryOptions(orgSlug, workspaceId, binding.data?.role_id ?? 0),
    enabled: !!binding.data?.role_id,
  })

  // An assignment names its team by id and name, but the members are read by slug.
  const teams = useQuery({
    ...orgTeamsQueryOptions(orgSlug, { q: binding.data?.subject_name, page_size: 100 }),
    enabled: binding.data?.subject_type === 'team',
  })
  const team = teams.data?.items.find((item) => item.id === binding.data?.subject_id)
  const teamMembers = useQuery({
    ...orgTeamMembersQueryOptions(orgSlug, team?.slug ?? '', { page_size: 100 }),
    enabled: !!team,
  })
  const teamMembersFailed =
    teams.isError || (!!teams.data && !teams.isFetching && !team) || teamMembers.isError

  const pageTitle = binding.data
    ? `${subjectDisplayName(binding.data)} → ${binding.data.role_name ? binding.data.role_name : 'Role assignment'}`
    : `Role assignment #${bindingId}`
  useWorkspacePageTitle(pageTitle)

  useEffect(() => {
    if (!binding.error || isNotFound(binding.error)) return
    toast.error(errorMessage(binding.error, 'Failed to load role assignment'))
  }, [binding.error])

  useEffect(() => {
    if (!effectivePermissions.error) return
    toast.error(errorMessage(effectivePermissions.error, 'Failed to load permissions'))
  }, [effectivePermissions.error])

  const revokePolicy = useMutation({
    mutationFn: async () => deleteWorkspacePolicy(orgSlug, workspaceId, bindingId),
    onSuccess: async (removal) => {
      toastAccessChange('Role assignment revoked', removal)
      // Leave first: this page would load the revoked assignment again and report it missing.
      await navigate({
        to: '/orgs/$org_slug/workspaces/$workspace_id/policies',
        params: { org_slug: orgSlug, workspace_id: workspaceId },
      })
      queryClient.removeQueries({
        queryKey: queryKeys.orgWorkspacePolicy(orgSlug, workspaceId, bindingId),
      })
      await queryClient.invalidateQueries({
        queryKey: queryKeys.orgWorkspacePoliciesScope(orgSlug, workspaceId),
      })
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to revoke role assignment'))
    },
  })

  return (
    <div className="flex flex-col gap-8">
      <div className="flex flex-col gap-4">
        <Breadcrumb>
          <BreadcrumbList>
            <BreadcrumbItem>
              <BreadcrumbLink
                render={
                  <Link
                    to="/orgs/$org_slug/workspaces/$workspace_id/policies"
                    params={{ org_slug: orgSlug, workspace_id: workspaceId }}
                  />
                }
              >
                Role assignments
              </BreadcrumbLink>
            </BreadcrumbItem>
            <BreadcrumbSeparator />
            <BreadcrumbItem>
              <BreadcrumbPage>{pageTitle}</BreadcrumbPage>
            </BreadcrumbItem>
          </BreadcrumbList>
        </Breadcrumb>

        <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div className="flex flex-col gap-1.5">
            <h1 className="font-heading text-2xl font-semibold tracking-tight text-balance">
              {pageTitle}
            </h1>
            {binding.data ? (
              <p className="text-sm text-muted-foreground">
                Role assignment granting{' '}
                <span className="font-medium text-foreground">
                  {binding.data.role_name ? binding.data.role_name : 'a role'}
                </span>{' '}
                to{' '}
                <span className="font-medium text-foreground">
                  {subjectDisplayName(binding.data)}
                </span>
              </p>
            ) : null}
          </div>

          {canModifyPolicies && !binding.isError ? (
            <AlertDialog>
              <AlertDialogTrigger
                render={
                  <Button
                    variant="destructive"
                    disabled={revokePolicy.isPending || !binding.data}
                  />
                }
              >
                Revoke
              </AlertDialogTrigger>
              <AlertDialogContent size="sm">
                <AlertDialogHeader>
                  <AlertDialogTitle>Revoke role assignment?</AlertDialogTitle>
                  <AlertDialogDescription>
                    This will remove the{' '}
                    <span className="font-medium">
                      {binding.data?.role_name ? binding.data.role_name : 'role'}
                    </span>{' '}
                    role assignment from{' '}
                    <span className="font-medium">
                      {binding.data ? subjectDisplayName(binding.data) : '…'}
                    </span>
                    . They will lose any permissions granted by this role.
                  </AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                  <AlertDialogCancel variant="ghost" disabled={revokePolicy.isPending}>
                    Cancel
                  </AlertDialogCancel>
                  <AlertDialogAction
                    variant="destructive"
                    disabled={revokePolicy.isPending}
                    onClick={() => revokePolicy.mutate()}
                  >
                    Revoke
                  </AlertDialogAction>
                </AlertDialogFooter>
              </AlertDialogContent>
            </AlertDialog>
          ) : null}
        </div>
      </div>

      {/* Binding summary card */}
      <Card className="overflow-hidden">
        {effectivePermissions.isLoading || binding.isLoading ? (
          <div className="flex items-center gap-4 border-b border-border bg-muted/30 px-6 py-5">
            <Skeleton className="size-12 shrink-0 rounded-full" />
            <div className="flex flex-col gap-2">
              <Skeleton className="h-5 w-48" />
              <Skeleton className="h-4 w-32" />
            </div>
          </div>
        ) : null}

        {binding.isError ? (
          <CardContent>
            <ContextMessage
              message={
                isNotFound(binding.error)
                  ? 'Role assignment not found.'
                  : 'Failed to load role assignment.'
              }
            />
          </CardContent>
        ) : null}

        {!effectivePermissions.isLoading && !canReadPolicies ? (
          <CardContent>
            <ContextMessage message="You do not have permission to view this role assignment." />
          </CardContent>
        ) : null}

        {binding.data ? (
          <>
            <div className="flex items-center gap-4 border-b border-border bg-muted/30 px-6 py-5">
              <SubjectIconLarge binding={binding.data} />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <h2 className="font-heading text-xl font-semibold leading-tight tracking-tight">
                    {subjectDisplayName(binding.data)}
                  </h2>
                  <SubjectTypeBadge subjectType={binding.data.subject_type} />
                </div>
                <div className="mt-1">
                  {binding.data.role_id ? (
                    <Link
                      to="/orgs/$org_slug/workspaces/$workspace_id/roles/$role_id"
                      params={{
                        org_slug: orgSlug,
                        workspace_id: workspaceId,
                        role_id: String(binding.data.role_id),
                      }}
                      className={cn(
                        'inline-flex items-center rounded-md px-2 py-0.5 text-xs font-medium hover:opacity-80 transition-opacity',
                        entityColor(binding.data.role_name ?? ''),
                      )}
                    >
                      {binding.data.role_name ? binding.data.role_name : '—'}
                    </Link>
                  ) : null}
                </div>
              </div>
            </div>
            <div className="grid gap-5 px-6 py-5 sm:grid-cols-3">
              <InfoBlock label="Assignment ID" value={String(binding.data.binding_id)} />
              <InfoBlock
                label="Resource"
                value={binding.data.resource_name || resourceLabelFor(binding.data.resource_type)}
              />
              <InfoBlock label="Assigned on" value={formatDate(binding.data.created_at)} />
            </div>
          </>
        ) : null}
      </Card>

      {/* Team members card — only when subject is a team */}
      {binding.data?.subject_type === 'team' ? (
        <Card>
          <CardHeader className="border-b border-border">
            <CardTitle>Team members</CardTitle>
          </CardHeader>
          <CardContent>
            {teams.isLoading || teamMembers.isLoading ? <TeamMembersSkeleton /> : null}
            {teamMembersFailed ? <ContextMessage message="Could not load team members." /> : null}
            {teamMembers.data && teamMembers.data.items.length === 0 ? (
              <ContextMessage message="This team has no members." />
            ) : null}
            {teamMembers.data && teamMembers.data.items.length > 0 ? (
              <div className="flex flex-col divide-y divide-border">
                {teamMembers.data.items.map((member) => (
                  <TeamMemberRow key={member.account_id} member={member} />
                ))}
              </div>
            ) : null}
          </CardContent>
        </Card>
      ) : null}

      {/* Role permissions card */}
      {effectivePermissions.isLoading || binding.isLoading || binding.data ? (
        <Card>
          <CardHeader className="border-b border-border">
            <CardTitle>
              {role.data ? (
                <span className="flex items-center gap-2">
                  Role permissions
                  <Link
                    to="/orgs/$org_slug/workspaces/$workspace_id/roles/$role_id"
                    params={{
                      org_slug: orgSlug,
                      workspace_id: workspaceId,
                      role_id: String(binding.data?.role_id),
                    }}
                    className={cn(
                      'inline-flex items-center rounded-md px-2 py-0.5 text-xs font-medium hover:opacity-80 transition-opacity',
                      entityColor(role.data.name),
                    )}
                  >
                    {role.data.name}
                  </Link>
                </span>
              ) : (
                'Role permissions'
              )}
            </CardTitle>
          </CardHeader>
          <CardContent>
            {!binding.data || role.isLoading ? <PermissionGroupsSkeleton /> : null}
            {role.data ? (
              <PermissionGroups
                permissions={(role.data.permissions ?? []) as Permission[]}
                permissionDefinitions={permissionDefinitions}
              />
            ) : null}
            {role.isError ? <ContextMessage message="Could not load role permissions." /> : null}
            {binding.data && !binding.data.role_id ? (
              <ContextMessage message="This role assignment has no role." />
            ) : null}
          </CardContent>
        </Card>
      ) : null}
    </div>
  )
}

function isNotFound(error: unknown) {
  return isApiError(error) && error.status === 404
}

function SubjectIconLarge({
  binding,
}: {
  binding: { subject_type: string; subject_name: string }
}) {
  if (binding.subject_type === 'account') {
    return <UserAvatar value={binding.subject_name} size="lg" />
  }
  if (binding.subject_type === 'team') {
    return (
      <div className="flex size-12 shrink-0 items-center justify-center rounded-md bg-blue-500/10 text-blue-600">
        <Icon name="user-group" size={20} className="size-6" />
      </div>
    )
  }
  return (
    <div className="flex size-12 shrink-0 items-center justify-center rounded-md bg-emerald-500/10 text-emerald-600">
      <Icon name="user-multiple-02" size={20} className="size-6" />
    </div>
  )
}

function SubjectTypeBadge({ subjectType }: { subjectType: string }) {
  switch (subjectType) {
    case 'account':
      return <Badge variant="outline">Member</Badge>
    case 'team':
      return <Badge variant="outline">Team</Badge>
    case 'org_members':
      return <Badge variant="secondary">All members</Badge>
    case 'workspace_members':
      return <Badge variant="secondary">All workspace members</Badge>
    default:
      return null
  }
}

function TeamMemberRow({ member }: { member: TeamMember }) {
  return (
    <div className="flex items-center gap-3 py-3">
      <UserAvatar value={member.name || member.email} size="sm" />
      <div className="min-w-0">
        <div className="truncate text-sm font-medium text-foreground">
          {member.name || member.email}
        </div>
        {member.name ? (
          <div className="truncate text-xs text-muted-foreground">{member.email}</div>
        ) : null}
      </div>
    </div>
  )
}

function TeamMembersSkeleton() {
  return (
    <div className="flex flex-col divide-y divide-border">
      {Array.from({ length: 3 }).map((_, i) => (
        <div key={i} className="flex items-center gap-3 py-3">
          <Skeleton className="size-8 rounded-full shrink-0" />
          <div className="flex flex-col gap-1.5">
            <Skeleton className="h-4 w-32" />
            <Skeleton className="h-3 w-44" />
          </div>
        </div>
      ))}
    </div>
  )
}

function PermissionGroups({
  permissions,
  permissionDefinitions,
}: {
  permissions: Permission[]
  permissionDefinitions: ReadonlyMap<string, PermissionDefinition>
}) {
  const groupedPermissions = groupPermissions(permissions, permissionDefinitions)

  if (permissions.length === 0) {
    return <ContextMessage message="This role does not grant any permissions." />
  }

  return (
    <div className="grid gap-6 sm:grid-cols-2">
      {groupedPermissions.map((group) => (
        <div key={group.name} className="flex flex-col gap-3">
          <p className="text-[10px] font-semibold tracking-widest text-muted-foreground uppercase">
            {group.name}
          </p>
          <div className="flex flex-col gap-3">
            {group.permissions.map((item) => (
              <div key={item}>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-medium text-foreground">
                    {permissionDisplayName(item, permissionDefinitions)}
                  </span>
                  <Badge variant="outline" className="h-4 px-1.5 py-0 text-[10px]">
                    {item}
                  </Badge>
                </div>
                {permissionDescription(item, permissionDefinitions) ? (
                  <p className="mt-0.5 text-xs text-muted-foreground">
                    {permissionDescription(item, permissionDefinitions)}
                  </p>
                ) : null}
              </div>
            ))}
          </div>
        </div>
      ))}
    </div>
  )
}

function ContextMessage({ message }: { message: string }) {
  return (
    <div className="flex min-h-40 flex-col items-center justify-center gap-3 text-center">
      <Icon name="user-shield-01" size={20} className="size-10 text-muted-foreground" />
      <p className="font-medium text-foreground">{message}</p>
    </div>
  )
}
