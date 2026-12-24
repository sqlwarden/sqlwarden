import { keepPreviousData, queryOptions } from '@tanstack/react-query'
import { api } from '#/lib/api/client'
import { sendRecordUpdate, sendRemoval } from '#/lib/api/access-change'
import type {
  EffectivePermissions,
  ListQuery,
  Organization,
  OrganizationInvitation,
  OrganizationInvitationMutationResponse,
  OrganizationRuntimeSettings,
  OrganizationRuntimeSettingsPatch,
  OrgMember,
  Paginated,
  PermissionsCatalog,
  PolicyBinding,
  ResourceType,
  Role,
  Team,
  TeamMember,
} from '#/lib/api/types'
import { queryKeys } from '#/lib/api/query-keys'

export function orgPermissionsQueryOptions(slug: string) {
  return queryOptions({
    queryKey: queryKeys.orgPermissions(slug),
    queryFn: () => api.get<PermissionsCatalog>(`/api/v1/orgs/${slug}/permissions`),
    staleTime: 300_000,
  })
}

export function orgQueryOptions(slug: string) {
  return queryOptions({
    queryKey: queryKeys.org(slug),
    queryFn: () => api.get<Organization>(`/api/v1/orgs/${slug}`),
    staleTime: 60_000,
  })
}

export function orgRuntimeSettingsQueryOptions(slug: string) {
  return queryOptions({
    queryKey: queryKeys.orgRuntimeSettings(slug),
    queryFn: () => api.get<OrganizationRuntimeSettings>(`/api/v1/orgs/${slug}/runtime-settings`),
    staleTime: 60_000,
  })
}

export function orgEffectivePermissionsQueryOptions(
  slug: string,
  resourceType: ResourceType,
  resourceId?: string | number,
) {
  return queryOptions({
    queryKey: queryKeys.orgEffectivePermissions(slug, resourceType, resourceId),
    queryFn: () =>
      api.get<EffectivePermissions>(`/api/v1/orgs/${slug}/permissions/effective`, {
        query: {
          resource_type: resourceType,
          resource_id: resourceId,
        },
      }),
    staleTime: 60_000,
  })
}

export function orgMembersQueryOptions(slug: string, query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.orgMembers(slug, query),
    queryFn: () => api.get<Paginated<OrgMember>>(`/api/v1/orgs/${slug}/members`, { query }),
    placeholderData: keepPreviousData,
  })
}

export function orgInvitationsQueryOptions(slug: string, query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.orgInvitations(slug, query),
    queryFn: () =>
      api.get<Paginated<OrganizationInvitation>>(`/api/v1/orgs/${slug}/invitations`, { query }),
    placeholderData: keepPreviousData,
  })
}

export function orgMemberQueryOptions(slug: string, accountId: string | number) {
  return queryOptions({
    queryKey: queryKeys.orgMember(slug, accountId),
    queryFn: () => api.get<OrgMember>(`/api/v1/orgs/${slug}/members/${accountId}`),
    staleTime: 60_000,
  })
}

export function orgMemberTeamsQueryOptions(
  slug: string,
  accountId: string | number,
  query?: ListQuery,
) {
  return queryOptions({
    queryKey: queryKeys.orgMemberTeams(slug, accountId, query),
    queryFn: () =>
      api.get<Paginated<Team>>(`/api/v1/orgs/${slug}/members/${accountId}/teams`, { query }),
    placeholderData: keepPreviousData,
  })
}

export function orgTeamsQueryOptions(slug: string, query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.orgTeams(slug, query),
    queryFn: () => api.get<Paginated<Team>>(`/api/v1/orgs/${slug}/teams`, { query }),
    placeholderData: keepPreviousData,
  })
}

export function orgTeamQueryOptions(slug: string, teamSlug: string) {
  return queryOptions({
    queryKey: queryKeys.orgTeam(slug, teamSlug),
    queryFn: () => api.get<Team>(`/api/v1/orgs/${slug}/teams/${teamSlug}`),
    staleTime: 60_000,
  })
}

export function orgTeamMembersQueryOptions(slug: string, teamSlug: string, query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.orgTeamMembers(slug, teamSlug, query),
    queryFn: () =>
      api.get<Paginated<TeamMember>>(`/api/v1/orgs/${slug}/teams/${teamSlug}/members`, { query }),
    placeholderData: keepPreviousData,
  })
}

export function orgRolesQueryOptions(slug: string, query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.orgRoles(slug, query),
    queryFn: () => api.get<Paginated<Role>>(`/api/v1/orgs/${slug}/roles`, { query }),
    placeholderData: keepPreviousData,
  })
}

export function orgRoleQueryOptions(slug: string, roleId: string | number) {
  return queryOptions({
    queryKey: queryKeys.orgRole(slug, roleId),
    queryFn: () => api.get<Role>(`/api/v1/orgs/${slug}/roles/${roleId}`),
    staleTime: 60_000,
  })
}

export function orgWorkspaceRolesQueryOptions(
  slug: string,
  workspaceId: string | number,
  query?: ListQuery,
) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspaceRoles(slug, workspaceId, query),
    queryFn: () =>
      api.get<Paginated<Role>>(`/api/v1/orgs/${slug}/workspaces/${workspaceId}/roles`, { query }),
    placeholderData: keepPreviousData,
  })
}

export function orgWorkspaceRoleQueryOptions(
  slug: string,
  workspaceId: string | number,
  roleId: string | number,
) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspaceRole(slug, workspaceId, roleId),
    queryFn: () => api.get<Role>(`/api/v1/orgs/${slug}/workspaces/${workspaceId}/roles/${roleId}`),
    staleTime: 60_000,
  })
}

export function orgPolicyQueryOptions(slug: string, bindingId: string | number) {
  return queryOptions({
    queryKey: queryKeys.orgPolicy(slug, bindingId),
    queryFn: () => api.get<PolicyBinding>(`/api/v1/orgs/${slug}/policies/${bindingId}`),
    staleTime: 60_000,
  })
}

export function orgPoliciesQueryOptions(slug: string, query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.orgPolicies(slug, query),
    queryFn: () => api.get<Paginated<PolicyBinding>>(`/api/v1/orgs/${slug}/policies`, { query }),
    placeholderData: keepPreviousData,
  })
}

export function updateOrganization(
  slug: string,
  body: {
    name: string
    schema_snapshots_enabled: boolean
    allow_connection_secret_reveal: boolean
  },
) {
  return api.patch<Organization>(`/api/v1/orgs/${slug}`, body)
}

export function deleteOrganization(slug: string) {
  return sendRemoval((options) => api.delete(`/api/v1/orgs/${slug}`, options))
}

export function updateOrgRuntimeSettings(slug: string, patch: OrganizationRuntimeSettingsPatch) {
  return api.patch<OrganizationRuntimeSettings>(`/api/v1/orgs/${slug}/runtime-settings`, patch)
}

export function clearOrgQueryHistory(slug: string) {
  return api.delete(`/api/v1/orgs/${slug}/query-history`)
}

export function clearOrgQueryFavorites(slug: string) {
  return api.delete(`/api/v1/orgs/${slug}/query-favorites`)
}

export function createOrgTeam(slug: string, body: { name: string; slug: string }) {
  return api.post<Team>(`/api/v1/orgs/${slug}/teams`, body)
}

export function updateOrgTeam(slug: string, teamSlug: string, body: { name: string }) {
  return api.patch<Team | undefined>(`/api/v1/orgs/${slug}/teams/${teamSlug}`, body)
}

export function deleteOrgTeam(slug: string, teamSlug: string) {
  return sendRemoval((options) => api.delete(`/api/v1/orgs/${slug}/teams/${teamSlug}`, options))
}

export function addOrgTeamMember(slug: string, teamSlug: string, accountId: number) {
  return api.post<void>(`/api/v1/orgs/${slug}/teams/${teamSlug}/members`, {
    account_id: accountId,
  })
}

export function removeOrgTeamMember(slug: string, teamSlug: string, accountId: string | number) {
  return sendRemoval((options) =>
    api.delete(`/api/v1/orgs/${slug}/teams/${teamSlug}/members/${accountId}`, options),
  )
}

export function updateOrgMemberRole(slug: string, accountId: string | number, role: string) {
  return sendRecordUpdate((options) =>
    api.patch<OrgMember | undefined>(
      `/api/v1/orgs/${slug}/members/${accountId}`,
      { role },
      options,
    ),
  )
}

export function removeOrgMember(slug: string, accountId: string | number) {
  return sendRemoval((options) => api.delete(`/api/v1/orgs/${slug}/members/${accountId}`, options))
}

export function inviteOrgUser(slug: string, email: string) {
  return api.post<OrganizationInvitationMutationResponse>(`/api/v1/orgs/${slug}/invitations`, {
    email,
  })
}

export function resendOrgInvitation(slug: string, invitationId: string) {
  return api.post<OrganizationInvitationMutationResponse>(
    `/api/v1/orgs/${slug}/invitations/${invitationId}/resend`,
  )
}

export function revokeOrgInvitation(slug: string, invitationId: string) {
  return api.delete<void>(`/api/v1/orgs/${slug}/invitations/${invitationId}`)
}

export function createOrgRole(
  slug: string,
  body: { name: string; description: string; scope_type: string; permissions: string[] },
) {
  return api.post<Role>(`/api/v1/orgs/${slug}/roles`, body)
}

export function updateOrgRole(
  slug: string,
  roleId: string | number,
  body: { name: string; description: string; permissions: string[] },
) {
  return sendRecordUpdate((options) =>
    api.patch<Role>(`/api/v1/orgs/${slug}/roles/${roleId}`, body, options),
  )
}

export function deleteOrgRole(slug: string, roleId: string | number) {
  return api.delete<void>(`/api/v1/orgs/${slug}/roles/${roleId}`)
}

export function createOrgPolicy(slug: string, body: Record<string, unknown>) {
  return api.post<void>(`/api/v1/orgs/${slug}/policies`, body)
}

export function deleteOrgPolicy(slug: string, bindingId: string | number) {
  return sendRemoval((options) => api.delete(`/api/v1/orgs/${slug}/policies/${bindingId}`, options))
}
