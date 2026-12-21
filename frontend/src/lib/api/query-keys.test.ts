import { QueryClient } from '@tanstack/react-query'
import { describe, expect, it } from 'vitest'
import { queryKeys } from './query-keys'

describe('queryKeys', () => {
  it('uses collection scopes as prefixes for filtered lists', () => {
    const scope = queryKeys.orgWorkspaceMembersScope('acme', 7)
    const list = queryKeys.orgWorkspaceMembers('acme', 7, { page: 2, q: 'sam' })

    expect(list.slice(0, scope.length)).toEqual(scope)
    expect(list.at(-1)).toEqual({ page: 2, q: 'sam' })
  })

  it('keeps file content addressing consistent across load and eviction', () => {
    expect(queryKeys.fileContent('acme', 7, 42)).toEqual(['file-content', 'acme', '7', '42'])
  })

  it('separates workspace-scoped collections', () => {
    expect(queryKeys.orgWorkspaceConnectionsScope('acme', 7)).not.toEqual(
      queryKeys.orgWorkspaceConnectionsScope('acme', 8),
    )
    expect(queryKeys.orgWorkspacePoliciesScope('acme', 7)).not.toEqual(
      queryKeys.orgWorkspaceRolesScope('acme', 7),
    )
  })

  it('builds identical keys from route-param strings and numeric ids', () => {
    expect(queryKeys.orgWorkspaceConnections('acme', '7', { page: 1 })).toEqual(
      queryKeys.orgWorkspaceConnections('acme', 7, { page: 1 }),
    )
    expect(queryKeys.connectionDetail('acme', '7', '9')).toEqual(
      queryKeys.connectionDetail('acme', 7, 9),
    )
    expect(queryKeys.orgConnections('acme', '7', '2')).toEqual(
      queryKeys.orgConnections('acme', 7, 2),
    )
    expect(queryKeys.orgWorkspaceRole('acme', '7', '4')).toEqual(
      queryKeys.orgWorkspaceRole('acme', 7, 4),
    )
    expect(queryKeys.orgMember('acme', '5')).toEqual(queryKeys.orgMember('acme', 5))
    expect(queryKeys.orgPolicy('acme', '5')).toEqual(queryKeys.orgPolicy('acme', 5))
    expect(queryKeys.orgEffectivePermissions('acme', 'workspace', '7')).toEqual(
      queryKeys.orgEffectivePermissions('acme', 'workspace', 7),
    )
    expect(queryKeys.orgWorkspaceQueryHistory('acme', '7', '9')).toEqual(
      queryKeys.orgWorkspaceQueryHistory('acme', 7, 9),
    )
  })

  it('invalidates a numeric-id cache entry from a route-param scope and back', async () => {
    const client = new QueryClient()
    client.setQueryData(queryKeys.orgWorkspaceConnections('acme', 7, { page: 1 }), { items: [] })
    client.setQueryData(queryKeys.orgEnvironments('acme', '7'), { items: [] })

    await client.invalidateQueries({
      queryKey: queryKeys.orgWorkspaceConnectionsScope('acme', '7'),
    })
    await client.invalidateQueries({ queryKey: queryKeys.orgEnvironmentsScope('acme', 7) })

    expect(
      client.getQueryState(queryKeys.orgWorkspaceConnections('acme', 7, { page: 1 }))
        ?.isInvalidated,
    ).toBe(true)
    expect(client.getQueryState(queryKeys.orgEnvironments('acme', '7'))?.isInvalidated).toBe(true)
  })
})
