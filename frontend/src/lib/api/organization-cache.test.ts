import { QueryClient } from '@tanstack/react-query'
import { describe, expect, it } from 'vitest'
import { forgetOrganization, refreshOrganizationAccess } from './organization-cache'
import { queryKeys } from './query-keys'

function clientWith(...keys: (readonly unknown[])[]) {
  const queryClient = new QueryClient()
  for (const key of keys) queryClient.setQueryData(key, {})
  return queryClient
}

describe('organization cache', () => {
  it('reloads the lists of every team and workspace, and of no other organization', async () => {
    const changed = [
      queryKeys.orgMembers('acme', { page: 1 }),
      queryKeys.orgTeamMembers('acme', 'data', { page: 1 }),
      queryKeys.orgMemberTeams('acme', 7, { page: 1 }),
      queryKeys.orgWorkspaceMembers('acme', 3, { page: 1 }),
      queryKeys.orgWorkspaceEffectiveMembers('acme', 4, { page: 1 }),
      queryKeys.orgWorkspaceTeams('acme', 3, { page: 1 }),
      queryKeys.orgWorkspacePolicies('acme', 4, { page: 1 }),
      queryKeys.orgEffectivePermissions('acme', 'workspace', 3),
    ]
    const other = queryKeys.orgMembers('globex', { page: 1 })
    const queryClient = clientWith(...changed, other)

    await refreshOrganizationAccess(queryClient, 'acme')

    const isStale = (key: readonly unknown[]) => queryClient.getQueryState(key)?.isInvalidated
    expect(changed.filter((key) => !isStale(key))).toEqual([])
    expect(isStale(other)).toBe(false)
  })

  it('forgets one organization and keeps the others', () => {
    const kept = [queryKeys.session(), queryKeys.org('globex')]
    const queryClient = clientWith(
      queryKeys.org('acme'),
      queryKeys.orgWorkspace('acme', 3),
      queryKeys.connectionDetail('acme', 3, 7),
      ...kept,
    )

    forgetOrganization(queryClient, 'acme')

    expect(
      queryClient
        .getQueryCache()
        .getAll()
        .map((query) => query.queryKey),
    ).toEqual(kept)
  })
})
