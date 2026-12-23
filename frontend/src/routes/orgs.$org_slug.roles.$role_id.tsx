import { errorMessage, isApiError } from '#/lib/api/errors'
import { usePageTitle, usePageTitleScope } from '#/lib/page-title'
import { formatDate } from '#/lib/format'
import { useEffect, useState, type FormEvent } from 'react'
import { queryKeys } from '#/lib/api/query-keys'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, createFileRoute, useNavigate } from '@tanstack/react-router'
import { Icon } from '#/lib/icons'
import { toast } from 'sonner'
import { toastAccessChange } from '#/lib/toast-access-change'
import {
  orgEffectivePermissionsQueryOptions,
  orgPermissionsQueryOptions,
  orgRoleQueryOptions,
  deleteOrgRole,
  updateOrgRole,
} from '#/lib/api/query'
import type { PermissionDefinition } from '#/lib/api/types'
import {
  hasPermission,
  permission,
  permissionDefinitionMap,
  permissionDescription,
  permissionDisplayName,
  type Permission,
} from '#/lib/permissions'
import { InfoBlock } from '#/components/InfoBlock'
import {
  groupPermissions,
  PermissionGroupsSkeleton,
} from '#/components/access-control/PermissionGroups'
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
import { Alert, AlertDescription, AlertTitle } from '#/components/ui/alert'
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
import { Input } from '#/components/ui/input'
import { Label } from '#/components/ui/label'
import { RoutePending } from '#/components/RoutePending'
import { Skeleton } from '#/components/ui/skeleton'
import { Textarea } from '#/components/ui/textarea'
import { PermissionPicker } from '#/components/access-control/PermissionPicker'
import { cn } from '#/lib/utils'
import { roleScopeLabel } from '#/components/access-control/roleScope'
import { entityColor } from '#/lib/entity-colors'

export const Route = createFileRoute('/orgs/$org_slug/roles/$role_id')({
  component: OrganizationRoleContextPage,
  pendingComponent: RoutePending,
})

function OrganizationRoleContextPage() {
  const { org_slug: orgSlug, role_id: roleId } = Route.useParams()
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const effectivePermissions = useQuery(orgEffectivePermissionsQueryOptions(orgSlug, 'org'))
  const canReadRole = hasPermission(effectivePermissions.data?.permissions, permission.policyRead)
  const canDeleteRole = hasPermission(
    effectivePermissions.data?.permissions,
    permission.policyModify,
  )
  const permissionsCatalog = useQuery(orgPermissionsQueryOptions(orgSlug))
  const permissionDefinitions = permissionDefinitionMap(permissionsCatalog.data?.permission_details)
  const orgScopePermissions = permissionsCatalog.data?.scope_details.org ?? []
  const role = useQuery({
    ...orgRoleQueryOptions(orgSlug, roleId),
    enabled: canReadRole,
  })
  const displayName = role.data ? role.data.name : `Role #${roleId}`
  const { organizationName } = usePageTitleScope()
  usePageTitle(displayName, organizationName)

  const [isEditing, setIsEditing] = useState(false)
  const [editName, setEditName] = useState('')
  const [editDescription, setEditDescription] = useState('')
  const [editPermissions, setEditPermissions] = useState<Set<Permission>>(new Set())
  const [fieldErrors, setFieldErrors] = useState<{
    name?: string
    description?: string
    permissions?: string
  }>({})

  useEffect(() => {
    if (!role.error) {
      return
    }

    toast.error(errorMessage(role.error, 'Failed to load role'))
  }, [role.error])

  useEffect(() => {
    if (!effectivePermissions.error) {
      return
    }

    toast.error(errorMessage(effectivePermissions.error, 'Failed to load role permissions'))
  }, [effectivePermissions.error])

  useEffect(() => {
    if (!permissionsCatalog.error) {
      return
    }

    toast.error(errorMessage(permissionsCatalog.error, 'Failed to load permission catalog'))
  }, [permissionsCatalog.error])

  const deleteRole = useMutation({
    mutationFn: async () => deleteOrgRole(orgSlug, roleId),
    onSuccess: async () => {
      toast.success('Role deleted')
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.orgRolesScope(orgSlug) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.orgRole(orgSlug, roleId) }),
      ])
      void navigate({ to: '/orgs/$org_slug/roles', params: { org_slug: orgSlug } })
    },
    onError: (error) => {
      toast.error(errorMessage(error, 'Failed to delete role'))
    },
  })

  const updateRole = useMutation({
    mutationFn: async () =>
      updateOrgRole(orgSlug, roleId, {
        name: editName.trim(),
        description: editDescription.trim(),
        permissions: Array.from(editPermissions),
      }),
    onSuccess: async (update) => {
      setIsEditing(false)
      toastAccessChange('Role updated', update)
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.orgRolesScope(orgSlug) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.orgRole(orgSlug, roleId) }),
      ])
    },
    onError: (error) => {
      if (isApiError(error)) {
        setFieldErrors({
          name: error.fieldErrors?.name,
          description: error.fieldErrors?.description,
          permissions: error.fieldErrors?.permissions,
        })
        if (
          error.fieldErrors?.name ||
          error.fieldErrors?.description ||
          error.fieldErrors?.permissions
        ) {
          return
        }
      }

      toast.error(errorMessage(error, 'Failed to update role'))
    },
  })

  function openEditRole() {
    if (!role.data) {
      return
    }
    setEditName(role.data.name)
    setEditDescription(role.data.description ?? '')
    setEditPermissions(new Set((role.data.permissions ?? []) as Permission[]))
    setFieldErrors({})
    setIsEditing(true)
  }

  function submitEditRole(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()

    const errors: typeof fieldErrors = {}
    if (!editName.trim()) {
      errors.name = 'Name is required.'
    }
    if (editPermissions.size === 0) {
      errors.permissions = 'Select at least one permission.'
    }
    if (Object.keys(errors).length > 0) {
      setFieldErrors(errors)
      return
    }

    setFieldErrors({})
    void updateRole.mutateAsync().catch(() => {})
  }

  function setEditPermissionChecked(value: Permission, checked: boolean) {
    setEditPermissions((current) => {
      const next = new Set(current)
      if (checked) {
        next.add(value)
      } else {
        next.delete(value)
      }
      return next
    })
    setFieldErrors((current) => ({ ...current, permissions: undefined }))
  }

  return (
    <div className="flex flex-col gap-8">
      <div className="flex flex-col gap-4">
        <Breadcrumb>
          <BreadcrumbList>
            <BreadcrumbItem>
              <BreadcrumbLink
                render={<Link to="/orgs/$org_slug/roles" params={{ org_slug: orgSlug }} />}
              >
                Roles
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
            {role.data ? (
              <div
                className={cn(
                  'flex size-10 shrink-0 items-center justify-center rounded-md',
                  entityColor(role.data.name),
                )}
              >
                <Icon name="user-shield-01" size={18} />
              </div>
            ) : (
              <Skeleton className="size-10 shrink-0 rounded-md" />
            )}
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <h1 className="font-heading text-2xl font-semibold tracking-tight text-balance">
                  {displayName}
                </h1>
                {role.data ? (
                  <>
                    <Badge variant={role.data.is_builtin ? 'secondary' : 'outline'}>
                      {role.data.is_builtin ? 'Built-in' : 'Custom'}
                    </Badge>
                    <Badge variant="outline">{roleScopeLabel(role.data.scope_type)}</Badge>
                  </>
                ) : null}
              </div>
              {role.data?.description ? (
                <p className="mt-0.5 text-sm text-muted-foreground">{role.data.description}</p>
              ) : null}
            </div>
          </div>

          {role.data && canDeleteRole && !role.data.is_builtin ? (
            <div className="flex shrink-0 items-center gap-2">
              <Dialog
                open={isEditing}
                onOpenChange={(open) => {
                  setIsEditing(open)
                  if (open) {
                    openEditRole()
                  }
                }}
              >
                <DialogTrigger render={<Button variant="outline" />}>Edit</DialogTrigger>
                <DialogContent className="sm:max-w-2xl">
                  <DialogHeader>
                    <DialogTitle>Edit role</DialogTitle>
                    <DialogDescription>
                      Update the name, description, and permissions granted by this role.
                    </DialogDescription>
                  </DialogHeader>
                  <form className="mt-6 flex flex-col gap-6" onSubmit={submitEditRole}>
                    <div className="flex flex-col gap-2">
                      <Label htmlFor="edit-role-name">Name</Label>
                      <Input
                        id="edit-role-name"
                        value={editName}
                        onChange={(event) => {
                          setEditName(event.target.value)
                          setFieldErrors((current) => ({ ...current, name: undefined }))
                        }}
                        placeholder="database-reader"
                        aria-invalid={fieldErrors.name ? true : undefined}
                        disabled={updateRole.isPending}
                      />
                      {fieldErrors.name ? (
                        <p className="text-sm text-destructive">{fieldErrors.name}</p>
                      ) : null}
                    </div>

                    <div className="flex flex-col gap-2">
                      <Label htmlFor="edit-role-description">
                        Description{' '}
                        <span className="font-normal text-muted-foreground">(optional)</span>
                      </Label>
                      <Textarea
                        id="edit-role-description"
                        value={editDescription}
                        onChange={(event) => {
                          setEditDescription(event.target.value)
                          setFieldErrors((current) => ({ ...current, description: undefined }))
                        }}
                        placeholder="Describe when this role should be used"
                        aria-invalid={fieldErrors.description ? true : undefined}
                        disabled={updateRole.isPending}
                      />
                      {fieldErrors.description ? (
                        <p className="text-sm text-destructive">{fieldErrors.description}</p>
                      ) : null}
                    </div>

                    <PermissionPicker
                      description="Select the permissions this role should grant."
                      idPrefix="edit-permission"
                      selectedPermissions={editPermissions}
                      savedPermissions={role.data.permissions}
                      permissionDetails={orgScopePermissions}
                      permissionDefinitions={permissionDefinitions}
                      disabled={updateRole.isPending}
                      error={fieldErrors.permissions}
                      onPermissionChecked={setEditPermissionChecked}
                    />

                    <DialogFooter>
                      <DialogClose
                        render={
                          <Button type="button" variant="ghost" disabled={updateRole.isPending} />
                        }
                      >
                        Cancel
                      </DialogClose>
                      <Button type="submit" disabled={updateRole.isPending}>
                        {updateRole.isPending ? 'Saving...' : 'Save'}
                      </Button>
                    </DialogFooter>
                  </form>
                </DialogContent>
              </Dialog>

              <AlertDialog>
                <AlertDialogTrigger
                  render={<Button variant="destructive" disabled={deleteRole.isPending} />}
                >
                  Delete
                </AlertDialogTrigger>
                <AlertDialogContent size="sm">
                  <AlertDialogHeader>
                    <AlertDialogTitle>Delete role?</AlertDialogTitle>
                    <AlertDialogDescription>
                      This permanently deletes {role.data.name}. A role that is still assigned
                      cannot be deleted. Revoke its role assignments first.
                    </AlertDialogDescription>
                  </AlertDialogHeader>
                  <AlertDialogFooter>
                    <AlertDialogCancel variant="ghost" disabled={deleteRole.isPending}>
                      Cancel
                    </AlertDialogCancel>
                    <AlertDialogAction
                      variant="destructive"
                      disabled={deleteRole.isPending}
                      onClick={() => deleteRole.mutate()}
                    >
                      Delete
                    </AlertDialogAction>
                  </AlertDialogFooter>
                </AlertDialogContent>
              </AlertDialog>
            </div>
          ) : null}
        </div>
      </div>

      {role.data && !role.data.is_assignable ? (
        <OwnerOnlyRoleWarning
          orgSlug={orgSlug}
          permissions={(role.data.permissions ?? [])
            .filter((item) => permissionDefinitions.get(item)?.owner_only)
            .map((item) => permissionDisplayName(item, permissionDefinitions))}
        />
      ) : null}

      <Card>
        {role.isError ? (
          <CardContent>
            <ContextMessage message="Failed to load role." />
          </CardContent>
        ) : null}
        {!effectivePermissions.isLoading && !canReadRole ? (
          <CardContent>
            <ContextMessage message="You do not have permission to view this role." />
          </CardContent>
        ) : null}
        {effectivePermissions.isLoading || role.isLoading ? (
          <div className="grid gap-5 px-6 py-5 sm:grid-cols-3">
            {Array.from({ length: 3 }).map((_, i) => (
              <div key={i} className="flex flex-col gap-1.5 border-l-2 border-border pl-3">
                <Skeleton className="h-2.5 w-16" />
                <Skeleton className="h-4 w-24" />
              </div>
            ))}
          </div>
        ) : null}
        {role.data ? (
          <div className="grid gap-5 px-6 py-5 sm:grid-cols-3">
            <InfoBlock label="Role ID" value={String(role.data.id)} />
            <InfoBlock label="Created" value={formatDate(role.data.created_at)} />
            <InfoBlock label="Updated" value={formatDate(role.data.updated_at)} />
          </div>
        ) : null}
      </Card>

      <Card>
        <CardHeader className="border-b border-border">
          <CardTitle>Permissions</CardTitle>
        </CardHeader>
        <CardContent>
          {effectivePermissions.isLoading || role.isLoading ? <PermissionGroupsSkeleton /> : null}
          {role.data ? (
            <PermissionGroups
              permissions={(role.data.permissions ?? []) as Permission[]}
              permissionDefinitions={permissionDefinitions}
            />
          ) : null}
        </CardContent>
      </Card>
    </div>
  )
}

function OwnerOnlyRoleWarning({
  orgSlug,
  permissions,
}: {
  orgSlug: string
  permissions: string[]
}) {
  return (
    <Alert role="note" className="border-warning/40">
      <AlertTitle className="text-warning">
        This role includes permissions that only the built-in Owner role can have
      </AlertTitle>
      <AlertDescription className="flex flex-col gap-1.5">
        {permissions.length > 0 ? <p>Included here: {permissions.join(', ')}.</p> : null}
        <p>
          The role keeps working for everyone who has it, but it cannot be assigned to anyone else,
          and nobody can be added to a team that has it.
        </p>
        <p>
          To clean it up, make everyone who needs these permissions an owner. Then edit this role
          and remove the permissions, or revoke its{' '}
          <Link
            to="/orgs/$org_slug/policies"
            params={{ org_slug: orgSlug }}
            className="underline underline-offset-2 hover:text-foreground"
          >
            role assignments
          </Link>{' '}
          and delete it. Only someone who has these permissions can do this.
        </p>
      </AlertDescription>
    </Alert>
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
