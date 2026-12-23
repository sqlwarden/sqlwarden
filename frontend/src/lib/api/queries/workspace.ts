import { keepPreviousData, queryOptions } from '@tanstack/react-query'
import { api } from '#/lib/api/client'
import { sendRecordUpdate, sendRemoval } from '#/lib/api/access-change'
import type {
  Connection,
  ConnectionDetail,
  ConnectionFieldSpec,
  ConnectionSecretName,
  ConnectionTestResult,
  Environment,
  JobRecord,
  ListQuery,
  Paginated,
  PolicyBinding,
  Role,
  Workspace,
  WorkspaceEffectiveMember,
  WorkspaceMember,
  WorkspaceTeam,
} from '#/lib/api/types'
import { queryKeys } from '#/lib/api/query-keys'

export function orgWorkspacesQueryOptions(slug: string, query?: ListQuery) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspaces(slug, query),
    queryFn: () => api.get<Paginated<Workspace>>(`/api/v1/orgs/${slug}/workspaces`, { query }),
    placeholderData: keepPreviousData,
  })
}

export function orgWorkspaceQueryOptions(slug: string, workspaceId: string | number) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspace(slug, workspaceId),
    queryFn: () => api.get<Workspace>(`/api/v1/orgs/${slug}/workspaces/${workspaceId}`),
    staleTime: 60_000,
  })
}

export function orgWorkspaceMembersQueryOptions(
  slug: string,
  workspaceId: string | number,
  query?: ListQuery,
) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspaceMembers(slug, workspaceId, query),
    queryFn: () =>
      api.get<Paginated<WorkspaceMember>>(`/api/v1/orgs/${slug}/workspaces/${workspaceId}/users`, {
        query,
      }),
    placeholderData: keepPreviousData,
  })
}

export function orgWorkspaceEffectiveMembersQueryOptions(
  slug: string,
  workspaceId: string | number,
  query?: ListQuery,
) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspaceEffectiveMembers(slug, workspaceId, query),
    queryFn: () =>
      api.get<Paginated<WorkspaceEffectiveMember>>(
        `/api/v1/orgs/${slug}/workspaces/${workspaceId}/users/effective`,
        { query },
      ),
    placeholderData: keepPreviousData,
  })
}

export function orgWorkspaceTeamsQueryOptions(
  slug: string,
  workspaceId: string | number,
  query?: ListQuery,
) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspaceTeams(slug, workspaceId, query),
    queryFn: () =>
      api.get<Paginated<WorkspaceTeam>>(`/api/v1/orgs/${slug}/workspaces/${workspaceId}/teams`, {
        query,
      }),
    placeholderData: keepPreviousData,
  })
}

export function orgWorkspacePoliciesQueryOptions(
  slug: string,
  workspaceId: string | number,
  query?: ListQuery,
) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspacePolicies(slug, workspaceId, query),
    queryFn: () =>
      api.get<Paginated<PolicyBinding>>(`/api/v1/orgs/${slug}/workspaces/${workspaceId}/policies`, {
        query,
      }),
    placeholderData: keepPreviousData,
  })
}

export function orgWorkspacePolicyQueryOptions(
  slug: string,
  workspaceId: string | number,
  bindingId: string | number,
) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspacePolicy(slug, workspaceId, bindingId),
    queryFn: () =>
      api.get<PolicyBinding>(
        `/api/v1/orgs/${slug}/workspaces/${workspaceId}/policies/${bindingId}`,
      ),
    staleTime: 60_000,
  })
}

export function orgEnvironmentsQueryOptions(
  slug: string,
  workspaceId: string | number,
  query?: ListQuery,
) {
  return queryOptions({
    queryKey: queryKeys.orgEnvironments(slug, workspaceId, query),
    queryFn: () =>
      api.get<Paginated<Environment>>(
        `/api/v1/orgs/${slug}/workspaces/${workspaceId}/environments`,
        { query },
      ),
    placeholderData: keepPreviousData,
  })
}

export function orgWorkspaceConnectionsQueryOptions(
  slug: string,
  workspaceId: string | number,
  query?: ListQuery,
) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspaceConnections(slug, workspaceId, query),
    queryFn: () =>
      api.get<Paginated<Connection>>(`/api/v1/orgs/${slug}/workspaces/${workspaceId}/connections`, {
        query,
      }),
    placeholderData: keepPreviousData,
  })
}

const allWorkspaceConnectionsQuery = {
  page_size: 100,
  sort: 'name',
  order: 'asc',
} satisfies ListQuery

/** The canonical complete connection list used throughout the editor. */
export function allOrgWorkspaceConnectionsQueryOptions(slug: string, workspaceId: string | number) {
  return orgWorkspaceConnectionsQueryOptions(slug, workspaceId, allWorkspaceConnectionsQuery)
}

export function connectionDetailQueryOptions(
  slug: string,
  workspaceId: string | number,
  connectionId: string | number,
) {
  return queryOptions({
    queryKey: queryKeys.connectionDetail(slug, workspaceId, connectionId),
    queryFn: () =>
      api.get<ConnectionDetail>(
        `/api/v1/orgs/${slug}/workspaces/${workspaceId}/connections/${connectionId}`,
      ),
    staleTime: 0,
    gcTime: 0,
  })
}

export function engineConnectionFieldsQueryOptions(driver: string) {
  return queryOptions({
    queryKey: queryKeys.engineConnectionFields(driver),
    queryFn: async () =>
      (
        await api.get<{ items: ConnectionFieldSpec[] }>(
          `/api/v1/engines/${driver}/connection-fields`,
        )
      ).items,
    staleTime: Infinity,
  })
}

/** Requests one stored secret's value. The response is `Cache-Control: no-store`;
 *  callers keep the value in transient component state only. */
export async function revealConnectionSecret(
  slug: string,
  workspaceId: string | number,
  connectionId: string | number,
  name: ConnectionSecretName,
): Promise<string> {
  const { value } = await api.post<{ value: string }>(
    `/api/v1/orgs/${slug}/workspaces/${workspaceId}/connections/${connectionId}/secrets/${name}/reveal`,
  )
  return value
}

function connectionsBase(slug: string, workspaceId: string | number) {
  return `/api/v1/orgs/${slug}/workspaces/${workspaceId}/connections`
}

/** Probes a connection definition. Resolves with the result for any failure
 *  that reaches the target; a failure before that (SSH tunnel, driver init)
 *  rejects with an `ApiError` carrying the backend message. */
export function testConnection(
  slug: string,
  workspaceId: string | number,
  body: Record<string, unknown>,
) {
  return api.post<ConnectionTestResult>(`${connectionsBase(slug, workspaceId)}/test`, body)
}

export function createConnection(
  slug: string,
  workspaceId: string | number,
  body: Record<string, unknown>,
) {
  return api.post(connectionsBase(slug, workspaceId), body)
}

/** Saves a connection. `expected_version` is the version of the detail the edit
 *  started from; the backend refuses the save when the connection changed since. */
export function updateConnection(
  slug: string,
  workspaceId: string | number,
  connectionId: string | number,
  body: Record<string, unknown> & { expected_version: string },
) {
  return sendRecordUpdate((options) =>
    api.patch<ConnectionDetail | undefined>(
      `${connectionsBase(slug, workspaceId)}/${connectionId}`,
      body,
      options,
    ),
  )
}

export function orgWorkspaceJobsQueryOptions(
  slug: string,
  workspaceId: string | number,
  query?: ListQuery,
) {
  return queryOptions({
    queryKey: queryKeys.orgWorkspaceJobs(slug, workspaceId, query),
    queryFn: () =>
      api.get<Paginated<JobRecord>>(`/api/v1/orgs/${slug}/workspaces/${workspaceId}/jobs`, {
        query,
      }),
    placeholderData: keepPreviousData,
  })
}

function workspaceBase(slug: string, workspaceId: string | number) {
  return `/api/v1/orgs/${slug}/workspaces/${workspaceId}`
}

export function createOrgWorkspace(slug: string, body: { name: string; description: string }) {
  return api.post<Workspace>(`/api/v1/orgs/${slug}/workspaces`, body)
}

export function updateOrgWorkspace(
  slug: string,
  workspaceId: string | number,
  body: { name: string; description: string },
) {
  return api.patch<Workspace | undefined>(workspaceBase(slug, workspaceId), body)
}

export function deleteOrgWorkspace(slug: string, workspaceId: string | number) {
  return sendRemoval((options) => api.delete(workspaceBase(slug, workspaceId), options))
}

export function addWorkspaceUser(slug: string, workspaceId: string | number, accountId: number) {
  return api.post<void>(`${workspaceBase(slug, workspaceId)}/users`, { account_id: accountId })
}

export function removeWorkspaceUser(
  slug: string,
  workspaceId: string | number,
  accountId: string | number,
) {
  return sendRemoval((options) =>
    api.delete(`${workspaceBase(slug, workspaceId)}/users/${accountId}`, options),
  )
}

export function addWorkspaceTeam(slug: string, workspaceId: string | number, teamId: number) {
  return api.post<void>(`${workspaceBase(slug, workspaceId)}/teams`, { team_id: teamId })
}

export function removeWorkspaceTeam(
  slug: string,
  workspaceId: string | number,
  teamId: string | number,
) {
  return sendRemoval((options) =>
    api.delete(`${workspaceBase(slug, workspaceId)}/teams/${teamId}`, options),
  )
}

export function createWorkspaceRole(
  slug: string,
  workspaceId: string | number,
  body: { name: string; description: string; scope_type: string; permissions: string[] },
) {
  return api.post<Role>(`${workspaceBase(slug, workspaceId)}/roles`, body)
}

export function updateWorkspaceRole(
  slug: string,
  workspaceId: string | number,
  roleId: string | number,
  body: { name: string; description: string; permissions: string[] },
) {
  return sendRecordUpdate((options) =>
    api.patch<Role>(`${workspaceBase(slug, workspaceId)}/roles/${roleId}`, body, options),
  )
}

export function deleteWorkspaceRole(
  slug: string,
  workspaceId: string | number,
  roleId: string | number,
) {
  return api.delete<void>(`${workspaceBase(slug, workspaceId)}/roles/${roleId}`)
}

export function createWorkspacePolicy(
  slug: string,
  workspaceId: string | number,
  body: Record<string, unknown>,
) {
  return api.post<void>(`${workspaceBase(slug, workspaceId)}/policies`, body)
}

export function deleteWorkspacePolicy(
  slug: string,
  workspaceId: string | number,
  bindingId: string | number,
) {
  return sendRemoval((options) =>
    api.delete(`${workspaceBase(slug, workspaceId)}/policies/${bindingId}`, options),
  )
}

export function deleteWorkspaceConnection(
  slug: string,
  workspaceId: string | number,
  connectionId: string | number,
) {
  return sendRemoval((options) =>
    api.delete(`${connectionsBase(slug, workspaceId)}/${connectionId}`, options),
  )
}

export function createWorkspaceEnvironment(
  slug: string,
  workspaceId: string | number,
  body: { name: string; description: string },
) {
  return api.post<Environment>(`${workspaceBase(slug, workspaceId)}/environments`, body)
}

export function updateWorkspaceEnvironment(
  slug: string,
  workspaceId: string | number,
  environmentId: string | number,
  body: { name: string; description: string },
) {
  return api.patch<Environment | undefined>(
    `${workspaceBase(slug, workspaceId)}/environments/${environmentId}`,
    body,
  )
}

export function deleteWorkspaceEnvironment(
  slug: string,
  workspaceId: string | number,
  environmentId: string | number,
) {
  return api.delete<void>(`${workspaceBase(slug, workspaceId)}/environments/${environmentId}`)
}

export function connectToConnection(
  slug: string,
  workspaceId: string | number,
  connectionId: string | number,
  options?: { signal?: AbortSignal },
) {
  return api.post<{ session_id: string; reused: boolean }>(
    `${connectionsBase(slug, workspaceId)}/${connectionId}/connect`,
    undefined,
    options,
  )
}

export function disconnectFromConnection(
  slug: string,
  workspaceId: string | number,
  connectionId: string | number,
  sessionId: string,
) {
  return api.delete(`${connectionsBase(slug, workspaceId)}/${connectionId}/session`, {
    headers: { 'X-Warden-Session': sessionId },
  })
}

export function workspaceSessionsQueryOptions(slug: string, workspaceId: string | number) {
  return queryOptions({
    queryKey: queryKeys.workspaceSessions(slug, workspaceId),
    queryFn: () =>
      api.get<{ items: { connection_id: number; account_id: number; session_id: string }[] }>(
        `${workspaceBase(slug, workspaceId)}/sessions`,
      ),
    staleTime: 0,
    refetchOnWindowFocus: true,
    refetchInterval: 60_000,
  })
}
