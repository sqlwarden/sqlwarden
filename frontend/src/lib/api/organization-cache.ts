import type { QueryClient } from '@tanstack/react-query'
import { queryKeys } from '#/lib/api/query-keys'
import type { SessionResponse } from '#/lib/api/types'

/** Reloads the lists, counts and permissions that change when a member is removed or a team is deleted. */
export async function refreshOrganizationAccess(queryClient: QueryClient, slug: string) {
  const changed = [
    queryKeys.org(slug),
    queryKeys.orgMembersScope(slug),
    queryKeys.orgMemberTeamsScope(slug),
    queryKeys.orgTeamsScope(slug),
    queryKeys.orgTeamMembersScope(slug),
    queryKeys.orgPoliciesScope(slug),
    queryKeys.orgWorkspacesScope(slug),
    queryKeys.orgWorkspaceMembersScope(slug),
    queryKeys.orgWorkspaceEffectiveMembersScope(slug),
    queryKeys.orgWorkspaceTeamsScope(slug),
    queryKeys.orgWorkspacePoliciesScope(slug),
    queryKeys.orgEffectivePermissionsScope(slug),
    queryKeys.accountOrganizationsScope(),
    queryKeys.instanceOrganizationsScope(),
  ]
  await Promise.all(changed.map((queryKey) => queryClient.invalidateQueries({ queryKey })))
}

/**
 * Takes the organization out of the cached session, so that the start page
 * does not open it before the session is loaded again.
 */
export function dropOrganizationFromSession(queryClient: QueryClient, slug: string) {
  queryClient.setQueryData<SessionResponse>(
    queryKeys.session(),
    (session) =>
      session && {
        ...session,
        organizations: session.organizations.filter((organization) => organization.slug !== slug),
      },
  )
  queryClient.removeQueries({ queryKey: queryKeys.accountOrganizationsScope() })
}

/** Deletes everything cached about an organization. Its keys all have the slug in second place. */
export function forgetOrganization(queryClient: QueryClient, slug: string) {
  queryClient.removeQueries({ predicate: ({ queryKey }) => queryKey[1] === slug })
}
