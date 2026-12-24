import { useState } from 'react'
import type { PermissionDefinition } from '#/lib/api/types'
import {
  missingRequiredPermissions,
  permissionDescription,
  permissionDisplayName,
  type Permission,
} from '#/lib/permissions'
import { Checkbox } from '#/components/ui/checkbox'
import { Label } from '#/components/ui/label'
import { ScrollArea } from '#/components/ui/scroll-area'
import { SearchInput } from '#/components/SearchInput'
import { cn } from '#/lib/utils'

export function groupPermissionDetails(permissions: readonly PermissionDefinition[]) {
  const groups = new Map<string, PermissionDefinition[]>()
  for (const item of permissions) groups.set(item.group, [...(groups.get(item.group) ?? []), item])
  return Array.from(groups.entries()).map(([name, items]) => ({ name, permissions: items }))
}

interface PermissionPickerProps {
  description: string
  idPrefix: string
  selectedPermissions: Set<Permission>
  /** What the role already has. It may keep an `owner_only` permission, but not gain one. */
  savedPermissions?: readonly Permission[]
  permissionDetails: readonly PermissionDefinition[]
  permissionDefinitions: ReadonlyMap<string, PermissionDefinition>
  disabled: boolean
  error?: string
  onPermissionChecked: (value: Permission, checked: boolean) => void
}

export function PermissionPicker({
  description,
  idPrefix,
  selectedPermissions,
  savedPermissions = [],
  permissionDetails,
  permissionDefinitions,
  disabled,
  error,
  onPermissionChecked,
}: PermissionPickerProps) {
  const [search, setSearch] = useState('')
  const groupedPermissions = groupPermissionDetails(permissionDetails)
  const query = search.toLowerCase()
  const missingRequirements = missingRequiredPermissions(
    Array.from(selectedPermissions),
    permissionDefinitions,
  )
  const filteredGroups = search
    ? groupedPermissions
        .map((group) => ({
          ...group,
          permissions: group.permissions.filter(
            (item) =>
              item.label.toLowerCase().includes(query) ||
              item.description.toLowerCase().includes(query) ||
              item.key.toLowerCase().includes(query),
          ),
        }))
        .filter((group) => group.permissions.length > 0)
    : groupedPermissions

  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-end justify-between gap-4">
        <div className="flex flex-col gap-1">
          <Label>Permissions</Label>
          <p className="text-sm text-muted-foreground">{description}</p>
        </div>
        {selectedPermissions.size > 0 ? (
          <span className="shrink-0 text-xs text-muted-foreground">
            {selectedPermissions.size} of {permissionDetails.length} selected
          </span>
        ) : null}
      </div>
      <div className="rounded-md border border-border">
        <div className="border-b border-border p-2">
          <SearchInput
            value={search}
            onValueChange={setSearch}
            onClear={() => setSearch('')}
            placeholder="Filter permissions…"
            size="sm"
            variant="muted"
            className="w-full"
          />
        </div>
        <ScrollArea className="h-60">
          <div className="flex flex-col gap-5 p-4">
            {filteredGroups.length === 0 ? (
              <p className="py-6 text-center text-sm text-muted-foreground">
                No permissions match your search.
              </p>
            ) : null}
            {filteredGroups.map((group) => (
              <div key={group.name} className="flex flex-col gap-3">
                <p className="text-[10px] font-semibold tracking-widest text-muted-foreground uppercase">
                  {group.name}
                </p>
                <div className="flex flex-col gap-3">
                  {group.permissions.map((item) => {
                    const id = `${idPrefix}-${item.key.replace(/[^a-z0-9]+/g, '-')}`
                    const itemDescription = permissionDescription(item.key, permissionDefinitions)
                    const isSaved = savedPermissions.includes(item.key)
                    const isLocked = item.owner_only === true && !isSaved
                    return (
                      <label
                        key={item.key}
                        htmlFor={id}
                        className={cn(
                          'flex items-start gap-2.5',
                          isLocked ? 'cursor-not-allowed' : 'cursor-pointer',
                        )}
                      >
                        <Checkbox
                          id={id}
                          className="mt-0.5"
                          checked={selectedPermissions.has(item.key)}
                          disabled={disabled || isLocked}
                          onCheckedChange={(checked) =>
                            onPermissionChecked(item.key, checked === true)
                          }
                        />
                        <span className="flex flex-col gap-0.5">
                          <span
                            className={cn(
                              'text-sm font-medium',
                              isLocked ? 'text-muted-foreground' : 'text-foreground',
                            )}
                          >
                            {permissionDisplayName(item.key, permissionDefinitions)}
                          </span>
                          {itemDescription ? (
                            <span className="text-xs text-muted-foreground">{itemDescription}</span>
                          ) : null}
                          {item.owner_only ? (
                            <span
                              className={cn(
                                'text-xs',
                                isLocked ? 'text-muted-foreground' : 'text-warning',
                              )}
                            >
                              {isLocked
                                ? 'Only the built-in Owner role can include this permission.'
                                : 'This role can keep this permission. After you remove it and save, you cannot add it again.'}
                            </span>
                          ) : null}
                        </span>
                      </label>
                    )
                  })}
                </div>
              </div>
            ))}
          </div>
        </ScrollArea>
      </div>
      {Array.from(missingRequirements, ([key, required]) => (
        <p key={key} className="text-sm text-warning">
          {permissionDisplayName(key, permissionDefinitions)} needs{' '}
          {required.map((item) => permissionDisplayName(item, permissionDefinitions)).join(', ')} to
          be usable on its own.
        </p>
      ))}
      {error ? <p className="text-sm text-destructive">{error}</p> : null}
    </div>
  )
}
