import { permissionGroups, permissions } from './permissions'

/** The real permission keys. Long lists shrink to a count, with the keys on hover. */
export function PermissionKeys({ keys, limit = 4 }: { keys: string[]; limit?: number }) {
  if (keys.length > limit) return <span title={keys.join('\n')}>{keys.length} permissions</span>
  return <span className="font-mono text-[11px]">{keys.join('  ')}</span>
}

/** Every permission a role has, by group, with nothing left out. */
export function PermissionList({ keys }: { keys: string[] }) {
  const unknown = keys.filter((key) => !permissions.some((p) => p.key === key))
  const groups = [
    ...permissionGroups.map((group) => ({
      group,
      items: permissions.filter((p) => p.group === group && keys.includes(p.key)),
    })),
    {
      group: 'Other',
      items: unknown.map((key) => ({ key, label: 'No description yet', help: '' })),
    },
  ].filter(({ items }) => items.length > 0)
  return (
    <div className="grid gap-4">
      {groups.map(({ group, items }) => (
        <div key={group}>
          <h4 className="mb-1 text-xs text-muted-foreground">{group}</h4>
          <ul className="grid gap-1.5 text-sm">
            {items.map((p) => (
              <li key={p.key} className="flex items-baseline justify-between gap-3" title={p.help}>
                {p.label}
                <span className="font-mono text-[11px] text-muted-foreground">{p.key}</span>
              </li>
            ))}
          </ul>
        </div>
      ))}
    </div>
  )
}
