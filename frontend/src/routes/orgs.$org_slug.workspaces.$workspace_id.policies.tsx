import { errorMessage } from '#/lib/api/errors'
import { trimTrailingSlash } from '#/lib/utils'
import { useWorkspacePageTitle } from '#/lib/page-title'
import { formatDate } from '#/lib/format'
import { useEffect, useState, type FormEvent } from 'react'
import { queryKeys } from '#/lib/api/query-keys'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Outlet, createFileRoute, useNavigate, useRouterState } from '@tanstack/react-router'
import { Icon } from '#/lib/icons'
import { toast } from 'sonner'
import { toastAccessChange } from '#/lib/toast-access-change'
import { useListPageState } from '#/hooks/use-list-page-state'
import { isApiError } from '#/lib/api/errors'
import {
  orgEffectivePermissionsQueryOptions,
  orgEnvironmentsQueryOptions,
  orgMembersQueryOptions,
  orgQueryOptions,
  orgTeamsQueryOptions,
  orgWorkspaceConnectionsQueryOptions,
  orgWorkspacePoliciesQueryOptions,
  orgWorkspaceRolesQueryOptions,
  createWorkspacePolicy,
  deleteWorkspacePolicy,
} from '#/lib/api/query'
import type {
  Connection,
  Environment,
  OrgMember,
  PolicyBinding,
  ResourceType,
  Role,
  Team,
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
import { Button } from '#/components/ui/button'
import { Card, CardContent } from '#/components/ui/card'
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
import { Label } from '#/components/ui/label'
import { PaginationFooter } from '#/components/PaginationFooter'
import { RoutePending } from '#/components/RoutePending'
import { SearchInput } from '#/components/SearchInput'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '#/components/ui/select'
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
import { cn } from '#/lib/utils'
import { entityColor } from '#/lib/entity-colors'
import { SectionTabNav } from '#/components/SectionTabNav'
import { SearchableCombobox } from '#/components/SearchableCombobox'
import { FormField } from '#/components/ui/field'
import {
  PoliciesTableSkeleton,
  PolicySubjectCell,
  policySubjectDisplayName,
} from '#/components/access-control/PolicyTablePrimitives'

export const Route = createFileRoute('/orgs/$org_slug/workspaces/$workspace_id/policies')({
  component: WorkspacePoliciesRoute,
  pendingComponent: RoutePending,
})

type WorkspaceSubjectType = 'account' | 'team' | 'org_members' | 'workspace_members'
type WorkspacePolicyResourceType = Extract<ResourceType, 'workspace' | 'environment' | 'connection'>

const SUBJECT_TYPE_LABELS: Record<WorkspaceSubjectType, string> = {
  account: 'Member',
  team: 'Team',
  org_members: 'All members',
  workspace_members: 'All workspace members',
}

function WorkspacePoliciesRoute() {
  const { org_slug: orgSlug, workspace_id: workspaceId } = Route.useParams()
  const pathname = useRouterState({ select: (state) => state.location.pathname })
  const listPath = `/orgs/${orgSlug}/workspaces/${workspaceId}/policies`

  if (trimTrailingSlash(pathname) !== listPath) {
    return <Outlet />
  }

  return <WorkspacePoliciesPage orgSlug={orgSlug} workspaceId={workspaceId} />
}

function WorkspacePoliciesPage({ orgSlug, workspaceId }: { orgSlug: string; workspaceId: string }) {
  useWorkspacePageTitle('Role assignments')
  const queryClient = useQueryClient()
  const [isCreating, setIsCreating] = useState(false)
  const [subjectType, setSubjectType] = useState<WorkspaceSubjectType>('account')
  const [subjectId, setSubjectId] = useState('')
  const [subjectLabel, setSubjectLabel] = useState('')
  const [resourceType, setResourceType] = useState<WorkspacePolicyResourceType>('workspace')
  const [resourceId, setResourceId] = useState('')
  const [resourceLabel, setResourceLabel] = useState('')
  const [roleId, setRoleId] = useState('')
  const [roleLabel, setRoleLabel] = useState('')
  const [fieldErrors, setFieldErrors] = useState<{
    subject?: string
    resource?: string
    role?: string
  }>({})
  const [memberQ, setMemberQ] = useState('')
  const [teamQ, setTeamQ] = useState('')
  const [roleQ, setRoleQ] = useState('')
  const [environmentQ, setEnvironmentQ] = useState('')
  const [connectionQ, setConnectionQ] = useState('')

  const { query, searchText, setSearchText, clearSearch, setPage, setPageSize, toggleSort } =
    useListPageState({
      page: 1,
      page_size: 10,
      sort: 'created_at',
      order: 'desc',
      q: '',
    })

  const org = useQuery({
    ...orgQueryOptions(orgSlug),
    enabled: isCreating && subjectType === 'org_members',
  })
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
  const policies = useQuery({
    ...orgWorkspacePoliciesQueryOptions(orgSlug, workspaceId, query),
    enabled: canReadPolicies,
  })
  const members = useQuery({
    ...orgMembersQueryOptions(orgSlug, { page_size: 20, q: memberQ }),
    enabled: isCreating && subjectType === 'account',
  })
  const teams = useQuery({
    ...orgTeamsQueryOptions(orgSlug, { page_size: 20, q: teamQ }),
    enabled: isCreating && subjectType === 'team',
  })
  const roles = useQuery({
    ...orgWorkspaceRolesQueryOptions(orgSlug, workspaceId, { page_size: 100, q: roleQ }),
    enabled: isCreating,
  })
  const environments = useQuery({
    ...orgEnvironmentsQueryOptions(orgSlug, workspaceId, { page_size: 20, q: environmentQ }),
    enabled: isCreating && resourceType === 'environment',
  })
  const connections = useQuery({
    ...orgWorkspaceConnectionsQueryOptions(orgSlug, workspaceId, { page_size: 20, q: connectionQ }),
    enabled: isCreating && resourceType === 'connection',
  })

  const items = policies.data?.items ?? []
  const page = policies.data?.page ?? Number(query.page ?? 1)
  const pageSize = policies.data?.page_size ?? Number(query.page_size ?? 10)
  const total = policies.data?.total ?? 0
  const pageCount = total > 0 ? Math.ceil(total / pageSize) : 1
  const colSpan = canModifyPolicies ? 5 : 4

  useEffect(() => {
    if (!effectivePermissions.error) return
    toast.error(errorMessage(effectivePermissions.error, 'Failed to load permissions'))
  }, [effectivePermissions.error])

  useEffect(() => {
    if (!canReadPolicies || !policies.error) return
    toast.error(errorMessage(policies.error, 'Failed to load workspace role assignments'))
  }, [canReadPolicies, policies.error])

  useEffect(() => {
    if (!isCreating || !org.error) return
    toast.error(errorMessage(org.error, 'Failed to load organization'))
  }, [isCreating, org.error])

  const createPolicy = useMutation({
    mutationFn: async () => {
      const body: Record<string, unknown> = {
        role_id: Number(roleId),
        subject_type: subjectType,
        subject_id: resolveSubjectId(),
        resource_type: resourceType,
      }
      if (resourceType !== 'workspace') {
        body.resource_id = Number(resourceId)
      }
      return createWorkspacePolicy(orgSlug, workspaceId, body)
    },
    onSuccess: async () => {
      setIsCreating(false)
      resetForm()
      toast.success('Role assigned')
      await queryClient.invalidateQueries({
        queryKey: queryKeys.orgWorkspacePoliciesScope(orgSlug, workspaceId),
      })
    },
    onError: (error) => {
      if (isApiError(error)) {
        setFieldErrors({
          subject: error.fieldErrors?.subject_id ?? error.fieldErrors?.subject_type,
          resource: error.fieldErrors?.resource_id ?? error.fieldErrors?.resource_type,
          role: error.fieldErrors?.role_id,
        })
        if (
          error.fieldErrors?.subject_id ||
          error.fieldErrors?.subject_type ||
          error.fieldErrors?.resource_id ||
          error.fieldErrors?.resource_type ||
          error.fieldErrors?.role_id
        ) {
          return
        }
      }
      toast.error(errorMessage(error, 'Failed to assign role'))
    },
  })

  const revokePolicy = useMutation({
    mutationFn: async (bindingId: number) => deleteWorkspacePolicy(orgSlug, workspaceId, bindingId),
    onSuccess: async (removal, bindingId) => {
      toastAccessChange('Role assignment revoked', removal)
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

  function resolveSubjectId() {
    if (subjectType === 'workspace_members') return Number(workspaceId)
    if (subjectType === 'org_members') return org.data?.id ?? 0
    return Number(subjectId)
  }

  function resetForm() {
    setSubjectType('account')
    setSubjectId('')
    setSubjectLabel('')
    setResourceType('workspace')
    setResourceId('')
    setResourceLabel('')
    setRoleId('')
    setRoleLabel('')
    setMemberQ('')
    setTeamQ('')
    setRoleQ('')
    setEnvironmentQ('')
    setConnectionQ('')
    setFieldErrors({})
  }

  function submitCreatePolicy(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const errors: typeof fieldErrors = {}
    if (subjectType === 'account' && !subjectId) errors.subject = 'Select a member.'
    if (subjectType === 'team' && !subjectId) errors.subject = 'Select a team.'
    if (subjectType === 'org_members' && !org.data?.id)
      errors.subject = 'Organization is still loading.'
    if (resourceType !== 'workspace' && !resourceId)
      errors.resource = `Select a ${resourceLabelFor(resourceType).toLowerCase()}.`
    if (!roleId) errors.role = 'Select a role.'
    if (Object.keys(errors).length > 0) {
      setFieldErrors(errors)
      return
    }
    setFieldErrors({})
    void createPolicy.mutateAsync().catch(() => {})
  }

  function updateSubjectType(nextSubjectType: WorkspaceSubjectType) {
    setSubjectType(nextSubjectType)
    setSubjectId('')
    setSubjectLabel('')
    setFieldErrors((current) => ({ ...current, subject: undefined }))
  }

  function updateResourceType(nextResourceType: WorkspacePolicyResourceType) {
    setResourceType(nextResourceType)
    setResourceId('')
    setResourceLabel('')
    setRoleId('')
    setRoleLabel('')
    setFieldErrors((current) => ({ ...current, resource: undefined, role: undefined }))
  }

  const memberItems = (members.data?.items ?? []).map((member: OrgMember) => ({
    value: String(member.account_id),
    label: member.name || member.email,
    sublabel: member.name ? member.email : undefined,
  }))
  const teamItems = (teams.data?.items ?? []).map((team: Team) => ({
    value: String(team.id),
    label: team.name,
    sublabel: `@${team.slug}`,
  }))
  const roleItems = (roles.data?.items ?? [])
    .filter((role: Role) => role.scope_type === resourceType)
    .map((role: Role) => ({
      value: String(role.id),
      label: role.name,
      sublabel: role.description || `${resourceLabelFor(role.scope_type)} role`,
    }))
  const environmentItems = (environments.data?.items ?? []).map((environment: Environment) => ({
    value: String(environment.id),
    label: environment.name,
    sublabel: 'Environment',
  }))
  const connectionItems = (connections.data?.items ?? []).map((connection: Connection) => ({
    value: String(connection.id),
    label: connection.name,
    sublabel: `${connection.driver} connection`,
  }))

  return (
    <div className="flex flex-col">
      <SectionTabNav
        tabs={[
          {
            label: 'Role assignments',
            to: '/orgs/$org_slug/workspaces/$workspace_id/policies',
            params: { org_slug: orgSlug, workspace_id: workspaceId },
            isActive: true,
          },
          {
            label: 'Roles',
            to: '/orgs/$org_slug/workspaces/$workspace_id/roles',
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
                Role assignments
              </h1>
              <p className="text-sm text-muted-foreground">
                {!policies.isLoading && total > 0
                  ? `${total} role assignment${total !== 1 ? 's' : ''} in this workspace`
                  : 'Assign workspace roles to members, teams, or all workspace members.'}
              </p>
            </div>

            {canModifyPolicies ? (
              <Dialog
                open={isCreating}
                onOpenChange={(open) => {
                  setIsCreating(open)
                  if (!open) resetForm()
                }}
              >
                <DialogTrigger render={<Button />}>
                  <Icon name="plus-sign" size={20} data-icon="inline-start" />
                  Assign role
                </DialogTrigger>
                <DialogContent className="sm:max-w-md">
                  <DialogHeader>
                    <DialogTitle>Assign role</DialogTitle>
                    <DialogDescription>
                      Assign a role for this workspace, or for one of its environments or
                      connections.
                    </DialogDescription>
                  </DialogHeader>
                  <form className="mt-6 flex flex-col gap-6" onSubmit={submitCreatePolicy}>
                    <div className="flex flex-col gap-2">
                      <Label htmlFor="subject-type">Assign to</Label>
                      <Select
                        value={subjectType}
                        onValueChange={(value) => {
                          if (isWorkspaceSubjectType(value)) updateSubjectType(value)
                        }}
                        disabled={createPolicy.isPending}
                      >
                        <SelectTrigger id="subject-type" className="w-full">
                          <SelectValue>{SUBJECT_TYPE_LABELS[subjectType]}</SelectValue>
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            <SelectItem value="account">Member</SelectItem>
                            <SelectItem value="team">Team</SelectItem>
                            <SelectItem value="org_members">All members</SelectItem>
                            <SelectItem value="workspace_members">All workspace members</SelectItem>
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </div>

                    {subjectType === 'account' ? (
                      <FormField label="Member" error={fieldErrors.subject}>
                        <SearchableCombobox
                          placeholder="Select a member..."
                          searchPlaceholder="Search members..."
                          value={subjectId ? { value: subjectId, label: subjectLabel } : null}
                          items={memberItems}
                          isLoading={members.isLoading}
                          disabled={createPolicy.isPending}
                          onValueChange={(item) => {
                            setSubjectId(item?.value ?? '')
                            setSubjectLabel(item?.label ?? '')
                            setFieldErrors((current) => ({ ...current, subject: undefined }))
                          }}
                          onSearchChange={setMemberQ}
                        />
                      </FormField>
                    ) : null}

                    {subjectType === 'team' ? (
                      <FormField label="Team" error={fieldErrors.subject}>
                        <SearchableCombobox
                          placeholder="Select a team..."
                          searchPlaceholder="Search teams..."
                          value={subjectId ? { value: subjectId, label: subjectLabel } : null}
                          items={teamItems}
                          isLoading={teams.isLoading}
                          disabled={createPolicy.isPending}
                          onValueChange={(item) => {
                            setSubjectId(item?.value ?? '')
                            setSubjectLabel(item?.label ?? '')
                            setFieldErrors((current) => ({ ...current, subject: undefined }))
                          }}
                          onSearchChange={setTeamQ}
                        />
                      </FormField>
                    ) : null}

                    {subjectType === 'org_members' || subjectType === 'workspace_members' ? (
                      <div className="rounded-md border border-border bg-muted/40 px-4 py-3">
                        <p className="text-sm text-muted-foreground">
                          The selected role will be granted to{' '}
                          <span className="font-medium text-foreground">
                            {subjectType === 'org_members'
                              ? 'all current and future members of this organization'
                              : 'all workspace members, including members added through a team'}
                          </span>
                          .
                        </p>
                      </div>
                    ) : null}

                    <div className="flex flex-col gap-2">
                      <Label htmlFor="resource-type">Resource type</Label>
                      <Select
                        value={resourceType}
                        onValueChange={(value) => {
                          if (isWorkspacePolicyResourceType(value)) updateResourceType(value)
                        }}
                        disabled={createPolicy.isPending}
                      >
                        <SelectTrigger id="resource-type" className="w-full">
                          <SelectValue>{resourceLabelFor(resourceType)}</SelectValue>
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            <SelectItem value="workspace">This workspace</SelectItem>
                            <SelectItem value="environment">Environment</SelectItem>
                            <SelectItem value="connection">Connection</SelectItem>
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </div>

                    {resourceType === 'environment' ? (
                      <FormField label="Environment" error={fieldErrors.resource}>
                        <SearchableCombobox
                          placeholder="Select an environment..."
                          searchPlaceholder="Search environments..."
                          emptyMessage="No environments available in this workspace."
                          value={resourceId ? { value: resourceId, label: resourceLabel } : null}
                          items={environmentItems}
                          isLoading={environments.isLoading}
                          disabled={createPolicy.isPending}
                          onValueChange={(item) => {
                            setResourceId(item?.value ?? '')
                            setResourceLabel(item?.label ?? '')
                            setFieldErrors((current) => ({ ...current, resource: undefined }))
                          }}
                          onSearchChange={setEnvironmentQ}
                        />
                      </FormField>
                    ) : null}

                    {resourceType === 'connection' ? (
                      <FormField label="Connection" error={fieldErrors.resource}>
                        <SearchableCombobox
                          placeholder="Select a connection..."
                          searchPlaceholder="Search connections..."
                          emptyMessage="No connections available in this workspace."
                          value={resourceId ? { value: resourceId, label: resourceLabel } : null}
                          items={connectionItems}
                          isLoading={connections.isLoading}
                          disabled={createPolicy.isPending}
                          onValueChange={(item) => {
                            setResourceId(item?.value ?? '')
                            setResourceLabel(item?.label ?? '')
                            setFieldErrors((current) => ({ ...current, resource: undefined }))
                          }}
                          onSearchChange={setConnectionQ}
                        />
                      </FormField>
                    ) : null}

                    <FormField label="Role" error={fieldErrors.role}>
                      <SearchableCombobox
                        placeholder="Select a role..."
                        searchPlaceholder="Search roles..."
                        emptyMessage={`No roles scoped to ${resourceLabelFor(resourceType).toLowerCase()} available in this workspace.`}
                        value={roleId ? { value: roleId, label: roleLabel } : null}
                        items={roleItems}
                        isLoading={roles.isLoading}
                        disabled={createPolicy.isPending}
                        onValueChange={(item) => {
                          setRoleId(item?.value ?? '')
                          setRoleLabel(item?.label ?? '')
                          setFieldErrors((current) => ({ ...current, role: undefined }))
                        }}
                        onSearchChange={setRoleQ}
                      />
                    </FormField>

                    <DialogFooter>
                      <DialogClose
                        render={
                          <Button type="button" variant="ghost" disabled={createPolicy.isPending} />
                        }
                      >
                        Cancel
                      </DialogClose>
                      <Button type="submit" disabled={createPolicy.isPending}>
                        {createPolicy.isPending ? 'Assigning...' : 'Assign'}
                      </Button>
                    </DialogFooter>
                  </form>
                </DialogContent>
              </Dialog>
            ) : null}
          </div>

          <SearchInput
            value={searchText}
            onValueChange={setSearchText}
            onClear={clearSearch}
            placeholder="Search role assignments"
          />
        </div>

        <Card>
          <CardContent>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>
                    <TableColumnHeader
                      label="Assigned to"
                      sort="subject_name"
                      currentSort={query.sort}
                      currentOrder={query.order}
                      onSortChange={toggleSort}
                    />
                  </TableHead>
                  <TableHead>
                    <TableColumnHeader
                      label="Resource"
                      sort="resource_name"
                      currentSort={query.sort}
                      currentOrder={query.order}
                      onSortChange={toggleSort}
                    />
                  </TableHead>
                  <TableHead>
                    <TableColumnHeader label="Role" />
                  </TableHead>
                  <TableHead>
                    <TableColumnHeader
                      label="Assigned on"
                      sort="created_at"
                      currentSort={query.sort}
                      currentOrder={query.order}
                      onSortChange={toggleSort}
                    />
                  </TableHead>
                  {canModifyPolicies ? (
                    <TableHead className="text-end">
                      <TableColumnHeader label="Actions" />
                    </TableHead>
                  ) : null}
                </TableRow>
              </TableHeader>
              <TableBody>
                {effectivePermissions.isLoading || policies.isLoading ? (
                  <PoliciesTableSkeleton canModify={canModifyPolicies} showResource />
                ) : null}
                {policies.isError ? (
                  <TableEmptyState
                    colSpan={colSpan}
                    icon="user-shield-01"
                    message="Failed to load role assignments."
                  />
                ) : null}
                {!effectivePermissions.isLoading && !canReadPolicies ? (
                  <TableEmptyState
                    colSpan={colSpan}
                    icon="user-shield-01"
                    message="You do not have permission to view workspace role assignments."
                  />
                ) : null}
                {!effectivePermissions.isLoading &&
                canReadPolicies &&
                !policies.isLoading &&
                !policies.isError &&
                items.length === 0 ? (
                  <TableEmptyState
                    colSpan={colSpan}
                    icon="user-shield-01"
                    message={
                      query.q
                        ? 'No role assignments matched your search.'
                        : 'No role assignments found.'
                    }
                  />
                ) : null}
                {!effectivePermissions.isLoading &&
                canReadPolicies &&
                !policies.isLoading &&
                !policies.isError
                  ? items.map((binding) => (
                      <PolicyRow
                        key={binding.binding_id}
                        binding={binding}
                        orgSlug={orgSlug}
                        workspaceId={workspaceId}
                        canModify={canModifyPolicies}
                        isRevoking={revokePolicy.isPending}
                        onRevoke={(id) => revokePolicy.mutate(id)}
                      />
                    ))
                  : null}
              </TableBody>
            </Table>
          </CardContent>
        </Card>

        {canReadPolicies && !policies.isLoading && !policies.isError && items.length > 0 ? (
          <PaginationFooter
            itemLabel="role assignments"
            page={page}
            pageCount={pageCount}
            pageSize={pageSize}
            total={total}
            isFetching={policies.isFetching}
            onPageChange={setPage}
            onPageSizeChange={setPageSize}
          />
        ) : null}
      </div>
    </div>
  )
}

function PolicyRow({
  binding,
  orgSlug,
  workspaceId,
  canModify,
  isRevoking,
  onRevoke,
}: {
  binding: PolicyBinding
  orgSlug: string
  workspaceId: string
  canModify: boolean
  isRevoking: boolean
  onRevoke: (bindingId: number) => void
}) {
  const navigate = useNavigate()

  function openBinding() {
    void navigate({
      to: '/orgs/$org_slug/workspaces/$workspace_id/policies/$binding_id',
      params: {
        org_slug: orgSlug,
        workspace_id: workspaceId,
        binding_id: String(binding.binding_id),
      },
    })
  }

  return (
    <TableRow
      className="cursor-pointer"
      tabIndex={0}
      role="link"
      onClick={(event) => {
        // React also reports clicks in the confirmation, which is outside the row in the page.
        if (event.currentTarget.contains(event.target as Node)) openBinding()
      }}
      onKeyDown={(event) => {
        if (event.target !== event.currentTarget) return
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault()
          openBinding()
        }
      }}
    >
      <TableCell>
        <PolicySubjectCell
          binding={binding}
          labels={{ org_members: 'All members', workspace_members: 'All workspace members' }}
        />
      </TableCell>
      <TableCell>
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="truncate font-medium text-foreground">
            {binding.resource_name || resourceLabelFor(binding.resource_type)}
          </span>
          <span className="text-xs text-muted-foreground">
            {resourceLabelFor(binding.resource_type)}
          </span>
        </div>
      </TableCell>
      <TableCell>
        <span
          className={cn(
            'inline-flex items-center rounded-md px-2 py-0.5 text-xs font-medium',
            entityColor(binding.role_name ?? ''),
          )}
        >
          {binding.role_name || '—'}
        </span>
      </TableCell>
      <TableCell className="text-muted-foreground">{formatDate(binding.created_at)}</TableCell>
      {canModify ? (
        <TableCell className="text-end">
          <AlertDialog>
            <AlertDialogTrigger
              render={
                <Button
                  variant="destructive"
                  size="sm"
                  disabled={isRevoking}
                  onClick={(e) => e.stopPropagation()}
                />
              }
            >
              Revoke
            </AlertDialogTrigger>
            <AlertDialogContent size="sm">
              <AlertDialogHeader>
                <AlertDialogTitle>Revoke role assignment?</AlertDialogTitle>
                <AlertDialogDescription>
                  This removes the{' '}
                  <span className="font-medium">{binding.role_name || 'role'}</span> role assignment
                  from <span className="font-medium">{subjectDisplayName(binding)}</span>.
                </AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel variant="ghost" disabled={isRevoking}>
                  Cancel
                </AlertDialogCancel>
                <AlertDialogAction
                  variant="destructive"
                  disabled={isRevoking}
                  onClick={() => onRevoke(binding.binding_id)}
                >
                  Revoke
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        </TableCell>
      ) : null}
    </TableRow>
  )
}

export function subjectDisplayName(binding: PolicyBinding): string {
  return policySubjectDisplayName(binding, {
    org_members: 'All members',
    workspace_members: 'All workspace members',
  })
}

export function resourceLabelFor(value: ResourceType) {
  switch (value) {
    case 'org':
      return 'Organization'
    case 'workspace':
      return 'This workspace'
    case 'environment':
      return 'Environment'
    case 'connection':
      return 'Connection'
  }
}

function isWorkspaceSubjectType(value: string | null): value is WorkspaceSubjectType {
  return (
    value === 'account' ||
    value === 'team' ||
    value === 'org_members' ||
    value === 'workspace_members'
  )
}

function isWorkspacePolicyResourceType(value: string | null): value is WorkspacePolicyResourceType {
  return value === 'workspace' || value === 'environment' || value === 'connection'
}
