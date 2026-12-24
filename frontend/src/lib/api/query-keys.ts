import type { ListQuery, ObjectRef, ResourceType, ScopePath } from '#/lib/api/types'

type Id = string | number

/**
 * Route params carry ids as strings while loaded resources carry numbers; keys
 * must hash identically for both so an invalidation from either side reaches
 * every cached copy.
 */
const id = (value: Id) => String(value)
const optionalId = (value: Id | null | undefined) => (value == null ? null : String(value))

/**
 * Canonical TanStack Query keys. Scope keys intentionally omit list filters so
 * mutations can invalidate every cached variant of a resource collection.
 */
export const queryKeys = {
  setupStatus: () => ['setup-status'] as const,
  engine: (engineID: string) => ['engine', engineID] as const,
  engineConnectionFields: (driver: string) => ['engine-connection-fields', driver] as const,
  connectionSchemaScope: (
    slug: string,
    workspaceId: string | number,
    connectionId: string | number,
  ) => ['connection-schema', slug, id(workspaceId), id(connectionId)] as const,
  connectionSchemaTree: (
    slug: string,
    workspaceId: string | number,
    connectionId: string | number,
  ) => [...queryKeys.connectionSchemaScope(slug, workspaceId, connectionId), 'tree'] as const,
  connectionSchemaNodesScope: (
    slug: string,
    workspaceId: string | number,
    connectionId: string | number,
  ) => [...queryKeys.connectionSchemaScope(slug, workspaceId, connectionId), 'nodes'] as const,
  connectionSchemaNodes: (
    slug: string,
    workspaceId: string | number,
    connectionId: string | number,
    path: ScopePath,
    folder: string,
  ) =>
    [
      ...queryKeys.connectionSchemaNodesScope(slug, workspaceId, connectionId),
      JSON.stringify(path),
      folder,
    ] as const,
  session: () => ['session'] as const,
  accountOrganizationsScope: () => ['account-organizations'] as const,
  accountOrganizations: (query?: ListQuery) =>
    [...queryKeys.accountOrganizationsScope(), query ?? {}] as const,
  instanceAccountsScope: () => ['instance-accounts'] as const,
  instanceAccounts: (query?: ListQuery) =>
    [...queryKeys.instanceAccountsScope(), query ?? {}] as const,
  instanceAdminsScope: () => ['instance-admins'] as const,
  instanceAdmins: (query?: ListQuery) => [...queryKeys.instanceAdminsScope(), query ?? {}] as const,
  instanceOrganizationsScope: () => ['instance-organizations'] as const,
  instanceOrganizations: (query?: ListQuery) =>
    [...queryKeys.instanceOrganizationsScope(), query ?? {}] as const,
  instanceSettings: () => ['instance-settings'] as const,
  instanceConfiguration: () => ['instance-configuration'] as const,
  editionCapabilities: () => ['edition-capabilities'] as const,
  orgEffectivePermissionsScope: (slug: string) => ['org-effective-permissions', slug] as const,
  orgEffectivePermissions: (
    slug: string,
    resourceType: ResourceType,
    resourceId?: string | number,
  ) =>
    [
      ...queryKeys.orgEffectivePermissionsScope(slug),
      resourceType,
      optionalId(resourceId),
    ] as const,
  orgPermissions: (slug: string) => ['org-permissions', slug] as const,
  org: (slug: string) => ['org', slug] as const,
  orgRuntimeSettings: (slug: string) => ['org-runtime-settings', slug] as const,
  orgMembersScope: (slug: string) => ['org-members', slug] as const,
  orgMembers: (slug: string, query?: ListQuery) =>
    [...queryKeys.orgMembersScope(slug), query ?? {}] as const,
  orgInvitationsScope: (slug: string) => ['org-invitations', slug] as const,
  orgInvitations: (slug: string, query?: ListQuery) =>
    [...queryKeys.orgInvitationsScope(slug), query ?? {}] as const,
  invitation: (token: string) => ['invitation', token] as const,
  orgMember: (slug: string, accountId: string | number) =>
    ['org-member', slug, id(accountId)] as const,
  orgMemberTeamsScope: (slug: string, accountId?: string | number) =>
    accountId === undefined
      ? (['org-member-teams', slug] as const)
      : (['org-member-teams', slug, id(accountId)] as const),
  orgMemberTeams: (slug: string, accountId: string | number, query?: ListQuery) =>
    [...queryKeys.orgMemberTeamsScope(slug, accountId), query ?? {}] as const,
  orgTeamsScope: (slug: string) => ['org-teams', slug] as const,
  orgTeams: (slug: string, query?: ListQuery) =>
    [...queryKeys.orgTeamsScope(slug), query ?? {}] as const,
  orgTeam: (slug: string, teamSlug: string) => ['org-team', slug, teamSlug] as const,
  orgTeamMembersScope: (slug: string, teamSlug?: string) =>
    teamSlug === undefined
      ? (['org-team-members', slug] as const)
      : (['org-team-members', slug, teamSlug] as const),
  orgTeamMembers: (slug: string, teamSlug: string, query?: ListQuery) =>
    [...queryKeys.orgTeamMembersScope(slug, teamSlug), query ?? {}] as const,
  orgRolesScope: (slug: string) => ['org-roles', slug] as const,
  orgRoles: (slug: string, query?: ListQuery) =>
    [...queryKeys.orgRolesScope(slug), query ?? {}] as const,
  orgRole: (slug: string, roleId: string | number) => ['org-role', slug, id(roleId)] as const,
  orgWorkspaceRolesScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-roles', slug, id(workspaceId)] as const,
  orgWorkspaceRoles: (slug: string, workspaceId: string | number, query?: ListQuery) =>
    [...queryKeys.orgWorkspaceRolesScope(slug, workspaceId), query ?? {}] as const,
  orgWorkspaceRole: (slug: string, workspaceId: string | number, roleId: string | number) =>
    ['org-workspace-role', slug, id(workspaceId), id(roleId)] as const,
  orgWorkspacesScope: (slug: string) => ['org-workspaces', slug] as const,
  orgWorkspaces: (slug: string, query?: ListQuery) =>
    [...queryKeys.orgWorkspacesScope(slug), query ?? {}] as const,
  orgWorkspace: (slug: string, workspaceId: string | number) =>
    ['org-workspace', slug, id(workspaceId)] as const,
  orgWorkspaceMembersScope: (slug: string, workspaceId?: string | number) =>
    workspaceId === undefined
      ? (['org-workspace-members', slug] as const)
      : (['org-workspace-members', slug, id(workspaceId)] as const),
  orgWorkspaceMembers: (slug: string, workspaceId: string | number, query?: ListQuery) =>
    [...queryKeys.orgWorkspaceMembersScope(slug, workspaceId), query ?? {}] as const,
  orgWorkspaceEffectiveMembersScope: (slug: string, workspaceId?: string | number) =>
    workspaceId === undefined
      ? (['org-workspace-effective-members', slug] as const)
      : (['org-workspace-effective-members', slug, id(workspaceId)] as const),
  orgWorkspaceEffectiveMembers: (slug: string, workspaceId: string | number, query?: ListQuery) =>
    [...queryKeys.orgWorkspaceEffectiveMembersScope(slug, workspaceId), query ?? {}] as const,
  orgWorkspaceTeamsScope: (slug: string, workspaceId?: string | number) =>
    workspaceId === undefined
      ? (['org-workspace-teams', slug] as const)
      : (['org-workspace-teams', slug, id(workspaceId)] as const),
  orgWorkspaceTeams: (slug: string, workspaceId: string | number, query?: ListQuery) =>
    [...queryKeys.orgWorkspaceTeamsScope(slug, workspaceId), query ?? {}] as const,
  orgPoliciesScope: (slug: string) => ['org-policies', slug] as const,
  orgPolicies: (slug: string, query?: ListQuery) =>
    [...queryKeys.orgPoliciesScope(slug), query ?? {}] as const,
  orgPolicy: (slug: string, bindingId: string | number) =>
    ['org-policy', slug, id(bindingId)] as const,
  orgWorkspacePoliciesScope: (slug: string, workspaceId?: string | number) =>
    workspaceId === undefined
      ? (['org-workspace-policies', slug] as const)
      : (['org-workspace-policies', slug, id(workspaceId)] as const),
  orgWorkspacePolicies: (slug: string, workspaceId: string | number, query?: ListQuery) =>
    [...queryKeys.orgWorkspacePoliciesScope(slug, workspaceId), query ?? {}] as const,
  orgWorkspacePolicy: (slug: string, workspaceId: string | number, bindingId: string | number) =>
    ['org-workspace-policy', slug, id(workspaceId), id(bindingId)] as const,
  orgWorkspacePrivateFilesScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-private-files', slug, id(workspaceId)] as const,
  orgWorkspacePrivateFiles: (
    slug: string,
    workspaceId: string | number,
    parentId?: string | number | null,
  ) =>
    [...queryKeys.orgWorkspacePrivateFilesScope(slug, workspaceId), optionalId(parentId)] as const,
  orgWorkspaceSharedFilesScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-shared-files', slug, id(workspaceId)] as const,
  orgWorkspaceSharedFiles: (
    slug: string,
    workspaceId: string | number,
    parentId?: string | number | null,
  ) =>
    [...queryKeys.orgWorkspaceSharedFilesScope(slug, workspaceId), optionalId(parentId)] as const,
  orgWorkspacePrivateFileBrowserScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-private-file-browser', slug, id(workspaceId)] as const,
  orgWorkspacePrivateFileBrowser: (
    slug: string,
    workspaceId: string | number,
    fileId?: string | number | null,
  ) =>
    [
      ...queryKeys.orgWorkspacePrivateFileBrowserScope(slug, workspaceId),
      optionalId(fileId),
    ] as const,
  orgWorkspaceSharedFileBrowserScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-shared-file-browser', slug, id(workspaceId)] as const,
  orgWorkspaceSharedFileBrowser: (
    slug: string,
    workspaceId: string | number,
    fileId?: string | number | null,
  ) =>
    [
      ...queryKeys.orgWorkspaceSharedFileBrowserScope(slug, workspaceId),
      optionalId(fileId),
    ] as const,
  orgWorkspacePrivateRecentFilesScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-private-recent-files', slug, id(workspaceId)] as const,
  orgWorkspacePrivateRecentFiles: (slug: string, workspaceId: string | number, limit?: number) =>
    [...queryKeys.orgWorkspacePrivateRecentFilesScope(slug, workspaceId), limit ?? null] as const,
  orgWorkspaceSharedRecentFilesScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-shared-recent-files', slug, id(workspaceId)] as const,
  orgWorkspaceSharedRecentFiles: (slug: string, workspaceId: string | number, limit?: number) =>
    [...queryKeys.orgWorkspaceSharedRecentFilesScope(slug, workspaceId), limit ?? null] as const,
  orgWorkspacePrivateFileSearchScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-private-file-search', slug, id(workspaceId)] as const,
  orgWorkspacePrivateFileSearch: (slug: string, workspaceId: string | number, query: string) =>
    [...queryKeys.orgWorkspacePrivateFileSearchScope(slug, workspaceId), query] as const,
  orgWorkspaceSharedFileSearchScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-shared-file-search', slug, id(workspaceId)] as const,
  orgWorkspaceSharedFileSearch: (slug: string, workspaceId: string | number, query: string) =>
    [...queryKeys.orgWorkspaceSharedFileSearchScope(slug, workspaceId), query] as const,
  fileContent: (slug: string, workspaceId: string | number, fileId: string | number | undefined) =>
    ['file-content', slug, id(workspaceId), optionalId(fileId)] as const,
  orgEnvironmentsScope: (slug: string, workspaceId?: string | number) =>
    workspaceId === undefined
      ? (['org-environments', slug] as const)
      : (['org-environments', slug, id(workspaceId)] as const),
  orgEnvironments: (slug: string, workspaceId: string | number, query?: ListQuery) =>
    [...queryKeys.orgEnvironmentsScope(slug, workspaceId), query ?? {}] as const,
  orgWorkspaceConnectionsScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-connections', slug, id(workspaceId)] as const,
  orgWorkspaceConnections: (slug: string, workspaceId: string | number, query?: ListQuery) =>
    [...queryKeys.orgWorkspaceConnectionsScope(slug, workspaceId), query ?? {}] as const,
  orgWorkspaceJobsScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-jobs', slug, id(workspaceId)] as const,
  orgWorkspaceJobs: (slug: string, workspaceId: string | number, query?: ListQuery) =>
    [...queryKeys.orgWorkspaceJobsScope(slug, workspaceId), query ?? {}] as const,
  workspaceSessions: (slug: string, workspaceId: string | number) =>
    ['org-workspace-sessions', slug, id(workspaceId)] as const,
  exportJobLog: (slug: string, workspaceId: string | number, jobId: string) =>
    ['export-job-log', slug, id(workspaceId), jobId] as const,
  exportJobLatestEvent: (slug: string, workspaceId: string | number, jobId: string) =>
    ['export-job-latest-event', slug, id(workspaceId), jobId] as const,
  connectionDetail: (slug: string, workspaceId: string | number, connectionId: string | number) =>
    ['connection-detail', slug, id(workspaceId), id(connectionId)] as const,
  connectionPreviewCount: (
    slug: string,
    workspaceId: string | number,
    connectionId: string | number,
    ref: ObjectRef,
  ) =>
    [
      'connection-preview-count',
      slug,
      id(workspaceId),
      id(connectionId),
      JSON.stringify(ref.scope),
      ref.kind,
      ref.name,
    ] as const,
  orgConnectionQueryHistoryScope: (
    slug: string,
    workspaceId: string | number,
    connectionId: string | number,
  ) => ['org-connection-query-history', slug, id(workspaceId), id(connectionId)] as const,
  orgConnectionQueryHistory: (
    slug: string,
    workspaceId: string | number,
    connectionId: string | number,
    query?: ListQuery,
  ) =>
    [
      ...queryKeys.orgConnectionQueryHistoryScope(slug, workspaceId, connectionId),
      query ?? {},
    ] as const,
  orgWorkspaceQueryFavoritesScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-query-favorites', slug, id(workspaceId)] as const,
  orgWorkspaceQueryFavorites: (slug: string, workspaceId: string | number, search?: string) =>
    [...queryKeys.orgWorkspaceQueryFavoritesScope(slug, workspaceId), search ?? ''] as const,
  orgWorkspaceQueryHistoryScope: (slug: string, workspaceId: string | number) =>
    ['org-workspace-query-history', slug, id(workspaceId)] as const,
  orgWorkspaceQueryHistory: (
    slug: string,
    workspaceId: string | number,
    connectionId: string | number | undefined,
    search?: string,
  ) =>
    [
      ...queryKeys.orgWorkspaceQueryHistoryScope(slug, workspaceId),
      connectionId === undefined ? 'all' : id(connectionId),
      search ?? '',
    ] as const,
  localQueryHistoryScope: (workspaceId: string | number) =>
    ['local-query-history', id(workspaceId)] as const,
  localQueryHistory: (
    workspaceId: string | number,
    connectionId: number | undefined,
    search?: string,
  ) =>
    [
      ...queryKeys.localQueryHistoryScope(workspaceId),
      connectionId === undefined ? 'all' : id(connectionId),
      search ?? '',
    ] as const,
}
