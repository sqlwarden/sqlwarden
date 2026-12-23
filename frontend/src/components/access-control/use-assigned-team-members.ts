import { useQuery } from '@tanstack/react-query'
import { orgTeamMembersQueryOptions, orgTeamsQueryOptions } from '#/lib/api/query'
import type { PolicyBinding } from '#/lib/api/types'

/**
 * Loads the members of the team that a role is assigned to. An assignment
 * names its team by id and name, but the members are read by slug, so the team
 * is looked up first.
 */
export function useAssignedTeamMembers(orgSlug: string, binding: PolicyBinding | undefined) {
  const teams = useQuery({
    ...orgTeamsQueryOptions(orgSlug, { q: binding?.subject_name, page_size: 100 }),
    enabled: binding?.subject_type === 'team',
  })
  const team = teams.data?.items.find((item) => item.id === binding?.subject_id)
  const members = useQuery({
    ...orgTeamMembersQueryOptions(orgSlug, team?.slug ?? '', { page_size: 100 }),
    enabled: !!team,
  })
  const isTeamMissing = !!teams.data && !teams.isFetching && !team

  return {
    data: members.data,
    isLoading: teams.isLoading || members.isLoading,
    isError: teams.isError || isTeamMissing || members.isError,
  }
}
