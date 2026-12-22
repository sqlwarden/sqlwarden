# API Support

This document lists every HTTP route SQLWarden registers and says who uses it. It also records which routes are publicly supported: none, for now.

**No route is publicly supported.** Any route can change until v1.0.0. A path under `/api/v1` is not a support promise. The maintainer decided this on 2026-12-22:

> for now, lets not promise on any route. we will do that later. until v1 everything can change.

The error envelope, status codes, and list envelope are defined in the [API contract](sqlwarden-architecture.md#api-contract). This document does not repeat them; it lists only the routes that differ.

## Decisions

| # | Decision | State |
|---|---|---|
| 1 | Public subset | **Decided 2026-12-22:** no public routes for now. A subset may be chosen later |
| 2 | Alias removals | **Approved 2026-12-22, not yet removed:** `GET /me` and the environment form of the 31 per-connection routes, after their tests move. The 3 environment-form collection routes stay. See [Aliases](#aliases) |
| 3 | Breaking changes | **Decided 2026-12-22 for the period before v1.0.0:** any route can change. **Open** for v1.0.0 and later |
| 4 | Authentication for public routes | **Deferred** until a public subset is chosen. Not approved |

### Candidates for a later decision

No route in this section is approved or planned as public. The list is input for the later decision.

These operations let a client find what an account can reach. All are `GET` and none opens a target database.

| Operation | Response |
|---|---|
| `/api/v1/account` | Account |
| `/api/v1/account/orgs` | Page of AccountOrganization |
| `/api/v1/orgs/{org_slug}` | Organization |
| `/api/v1/orgs/{org_slug}/workspaces` | Page of Workspace |
| `/api/v1/orgs/{org_slug}/workspaces/{ws_id}` | Workspace |
| `/api/v1/orgs/{org_slug}/workspaces/{ws_id}/environments` | Page of Environment |
| `/api/v1/orgs/{org_slug}/workspaces/{ws_id}/environments/{env_id}` | Environment |
| `/api/v1/orgs/{org_slug}/workspaces/{ws_id}/connections` | Page of Connection |

Not listed as candidates:

- Connection detail: it returns connection parameters, TLS and SSH configuration, and secret state. The list does not.
- `GET /engines` and `GET /engines/{engine_id}`: the list uses `engines` instead of `items`, and the payload carries editor capabilities. Normalize it first.
- Query, cursor, transaction, session, schema, and completion routes: they depend on a live session named by `X-Warden-Session`, and their shapes follow the editor. Publishing them would promise a long-lived IDE session API.
- All writes, administration, and RBAC routes.

### Breaking changes

**Decided:** before v1.0.0, any route can change.

**Open proposal, not approved,** for v1.0.0 and later:

- A public route changes incompatibly only in a new major API version. Adding an optional response field, an optional parameter, or a new route is compatible. Clients must ignore unknown fields.
- Removing or renaming a field, changing a type, a success status, or an error `code`, and adding a required input are breaking.
- `error.code` is stable; `error.message` is not.
- Every class other than public can change in any release.

### Authentication

Today a request authenticates only with `Authorization: Bearer <access token>`. The token is a JWT issued by sign-in, refresh, setup, or acceptance of an invitation that creates an account.

**Deferred, not approved:** the proposal for public routes is to support that and nothing else. It has no effect while no route is public.

- `access.CredentialAPIKey`, `CredentialOAuthToken`, and `CredentialSCIMToken` are declared kinds. No authenticator in this repository accepts them.
- The `refresh_token` cookie is scoped to `/api/v1/auth` and belongs to the browser sign-in protocol. It is not an API credential.
- The proposal also keeps future OAuth and MCP tokens from giving general REST access: an MCP token would be rejected on `/api/v1` unless a later decision says otherwise.

Consequence: a script must sign in with a password and renew its token. There is no credential meant for automation yet.

## Classes

Each route has exactly one class.

| Class | Meaning | Routes |
|---|---|---|
| candidate | Listed for a later decision on public routes. No support promise | 8 |
| internal | Used by the web app for account, administration, and resource management. No support promise | 89 |
| ide | Used by the SQL editor: live sessions, schema, files, jobs, history. No support promise | 60 |
| protocol | Setup, sign-in, and invitation flows. Not REST resources | 8 |
| alias | A second path to a handler that another route already serves | 35 |
| static | `GET /*`, the embedded web app | 1 |

That is the 201 rows of `internal/web/testdata/route_inventory.golden`. Three more surfaces sit outside that file: `/livez`, `/readyz`, and the `/api/v1/ee` mount.

## Reading The Tables

- **Owner** is the service that authorizes the call.
- **SPA client function** is in `frontend/src/lib/api`. *No caller* means the function exists but no production code calls it. *None* means the repository has no consumer at all.
- **External consumers are unknown for every route.** The repository has no usage data or published client.
- **202 R** is `{"session_revocation":{"status":"pending"}}`.
- **Recorded** lists the statuses that the `internal/web` tests produced in the handler or its path middleware. A success status listed under Success but not under Recorded comes from the handler code and has no HTTP test.
- **Test** names one test that reaches a success response, plus a characterization file when there is one. `handlers_orgs_characterization_test.go` and `handlers_auth_characterization_test.go` hold the shared runners, so they also stand for the characterization tables in other files.
- Paths omit the trailing slash. The golden file shows one on some routes; both forms match.

These statuses apply broadly and appear under Recorded only where a test covers them:

- 401 on every route that requires an account. 401 also answers any `/api/v1` request that carries an invalid `Authorization` header, including `protocol` routes.
- 404 on organization routes for non-members and for malformed path ids.
- 400 for malformed JSON, 422 for invalid input or list parameters, 500 for unexpected failures, and 503 `settings_unavailable` when runtime settings cannot be read.

## Operational And Mounted Surfaces

| Method | Path | Registered | Consumer | Authentication | Response | Test |
|---|---|---|---|---|---|---|
| GET | `/livez` | Yes, `internal/app/processkinds.go` | Helm liveness probe | None | 200 empty, or 503 text | `internal/app/build_test.go` `TestHealthRoutesOnAllProcess` |
| GET | `/readyz` | Yes, `internal/app/processkinds.go` | Helm startup and readiness probes | None | 200 empty, or 503 text | `internal/app/build_test.go` `TestReadyzReportsStartState` |
| any | `/api/v1/ee/{module}/...` | Only when an enterprise module contributes a route | None | Bearer | Defined by the module | Registration only: `internal/edition/edition_test.go`. No test of the mount |
| GET | `/*` | Yes, `internal/web/routes.go` | Browsers | None | Static file, or `index.html` for an unknown path | None in `internal/web` |
| any | `/mcp` | **No. Planned only** | None | Not decided | None | None |

- Health probes are an operational contract with the deployment, not REST, and use plain text.
- No enterprise module registers a route today: the only module, `audit`, contributes migrations and an audit decorator. The mount is therefore absent in both builds. Each module must document its own contract.
- `/mcp` is a proposed protocol endpoint, separate from REST. Until it exists, `GET /mcp` returns the web app's `index.html` with status 200, so a client cannot use that status to detect MCP support. The same applies to any unknown `GET` path outside `/api/v1`.

## Route Inventory

### Setup and sign-in protocol

Base path: none (full paths). Owner: `identity.Service`. Authentication: None. Refresh and logout read the `refresh_token` cookie.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| POST | `/api/setup` | `completeSetup` | protocol | 201 `{account, access_token, organization}` | 201, 409, 422 | `handlers_auth_test.go` `TestAccountSessionsListAndRevoke`; `handlers_auth_characterization_test.go` |
| GET | `/api/setup/status` | `setupStatusQueryOptions` | protocol | 200 `{configured, setup_requires_input, invitations_enabled, profile}` | 200 | `handlers_instance_characterization_test.go` `TestSetupRoutesCharacterization` |
| POST | `/api/v1/auth/register` | none | protocol | 201 Account | 201, 400, 403, 422 | `handlers_auth_test.go` `TestAccountSessionsListAndRevoke`; `handlers_auth_characterization_test.go` |
| POST | `/api/v1/auth/login` | `loginWithPassword` | protocol | 200 `{access_token}` + cookie | 200, 401, 404, 422 | `handlers_auth_test.go` `TestAccountSessionsListAndRevoke`; `handlers_auth_characterization_test.go` |
| POST | `/api/v1/auth/refresh` | none | protocol | 200 `{access_token}` + rotated cookie | 200, 401 | `handlers_auth_test.go` `TestRefreshValid`; `handlers_auth_characterization_test.go` |
| POST | `/api/v1/auth/logout` | `logoutSession` | protocol | 204, clears cookie | 204 | `handlers_auth_characterization_test.go` `TestAuthRefreshAndLogoutCharacterization` |

### Invitation token protocol

Base path: `/api/v1/invitations/{token}`. Owner: `orgs.Service`, `identity.Service`. Authentication: Optional bearer token; the path token is the credential.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `(base)` | `invitationQueryOptions` | protocol | 200 InvitationDetails | 200, 404 | `handlers_invitations_test.go` `TestOrganizationInvitationDeliveryDisabledAndExpiration`; `handlers_orgs_characterization_test.go` |
| POST | `/accept` | `acceptInvitation` | protocol | 201 `{organization, access_token}` + cookie for a new account; 200 `{organization}` for an existing one | 200, 201, 401, 403, 404, 409, 410, 422 | `handlers_invitations_test.go` `TestOrganizationInvitationCreatesAccountAndSession`; `handlers_gap_characterization_test.go` |

### Current account

Base path: `/api/v1`. Owner: `identity.Service`. Authentication: Bearer.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `/account` | none | candidate | 200 Account | 200, 401 | `handlers_auth_test.go` `TestGetAccount`; `handlers_auth_characterization_test.go` |
| GET | `/me` | none | alias | 200 Account | 200, 401 | `handlers_gap_characterization_test.go` `TestAccountAndEngineRoutesCharacterization` |
| PATCH | `/account` | `updateAccountProfile` | internal | 200 Account | 200, 401, 422 | `handlers_auth_test.go` `TestUpdateAccount`; `handlers_auth_characterization_test.go` |
| PATCH | `/account/password` | `updateAccountPassword` | internal | 204 | 204, 401, 422 | `handlers_auth_test.go` `TestUpdateAccountPassword`; `handlers_auth_characterization_test.go` |
| GET | `/account/orgs` | `accountOrganizationsQueryOptions` | candidate | 200 Page of AccountOrganization | 200, 401 | `handlers_auth_test.go` `TestGetAccountOrgs`; `handlers_auth_characterization_test.go` |
| GET | `/account/sessions` | none | internal | 200 Page of auth sessions | 200, 401 | `handlers_auth_test.go` `TestAccountSessionsListAndRevoke`; `handlers_auth_characterization_test.go` |
| DELETE | `/account/sessions` | none | internal | 204 | 204, 401 | `handlers_auth_characterization_test.go` `TestAuthRefreshAndLogoutCharacterization` |
| DELETE | `/account/sessions/{session_id}` | none | internal | 204 | 204, 401, 404 | `handlers_auth_characterization_test.go` `TestAuthAccountRoutesCharacterization` |
| GET | `/session` | `sessionQueryOptions` | internal | 200 `{account, organizations, is_instance_admin, feature_flags}` | 200, 401 | `handlers_auth_test.go` `TestGetSession`; `handlers_auth_characterization_test.go` |

### Engine catalog

Base path: `/api/v1/engines`. Owner: `catalog.Service`; vocabulary: `query.Service`. Authentication: Bearer.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `(base)` | none | internal | 200 `{engines}` | 200, 401 | `handlers_engines_test.go` `TestListEngines`; `handlers_gap_characterization_test.go` |
| GET | `/{engine_id}` | `engineDetailQueryOptions` | internal | 200 EngineView | 200, 404 | `handlers_engines_test.go` `TestGetEngineIncludesExplainSpec` |
| GET | `/{engine_id}/completion-vocabulary` | `getSQLCompletionVocabulary` | ide | 200 `{dialect, version, suggestions}` | 200, 404 | `handlers_engines_test.go` `TestGetEngineCompletionVocabulary` |
| GET | `/{driver}/connection-fields` | `engineConnectionFieldsQueryOptions` | internal | 200 `{fields}` | 200, 401, 404 | `handlers_connection_secrets_test.go` `TestEngineConnectionFields` |

### Instance administration

Base path: `/api/v1/instance`. Owner: `identity.Service`; settings: `settings.Service`; rotate: `keyrotation.Service`; capabilities and configuration: the handler. Authentication: Bearer; instance admin, except `capabilities` (any account).

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `/capabilities` | `editionCapabilitiesQueryOptions` | internal | 200 `{edition, features}` | 200, 401 | `handlers_capabilities_test.go` `TestCapabilitiesAreAvailableToAuthenticatedRegularAccounts`; `handlers_orgs_characterization_test.go` |
| GET | `/configuration` | `instanceConfigurationQueryOptions` | internal | 200 InstanceConfiguration | 200, 403 | `handlers_runtime_settings_test.go` `TestInstanceBootstrapConfigurationIsSanitized`; `handlers_orgs_characterization_test.go` |
| GET | `/settings` | `instanceSettingsQueryOptions` | internal | 200 InstanceSettings | 200, 403 | `handlers_instance_test.go` `TestGetInstanceSettings`; `handlers_orgs_characterization_test.go` |
| PATCH | `/settings` | `updateInstanceSettings` | internal | 200 InstanceSettings | 200, 400, 403, 422 | `handlers_connections_test.go` `TestExecuteQueryAppliesConfiguredResultLimit`; `handlers_orgs_characterization_test.go` |
| GET | `/orgs` | `instanceOrganizationsQueryOptions` | internal | 200 Page of Organization | 200, 403 | `handlers_instance_test.go` `TestListOrganizations`; `handlers_orgs_characterization_test.go` |
| GET | `/accounts` | `instanceAccountsQueryOptions` | internal | 200 Page of Account | 200, 403 | `handlers_instance_test.go` `TestListInstanceAccounts`; `handlers_orgs_characterization_test.go` |
| POST | `/accounts` | `createInstanceAccount` | internal | 201 Account | 201, 403, 422 | `handlers_instance_test.go` `TestCreateInstanceAccount`; `handlers_orgs_characterization_test.go` |
| GET | `/accounts/{account_id}/sessions` | none | internal | 200 Page of auth sessions | 200, 403, 404 | `handlers_orgs_characterization_test.go` |
| DELETE | `/accounts/{account_id}/sessions` | none | internal | 204 | 204, 403, 404 | `handlers_orgs_characterization_test.go` |
| DELETE | `/accounts/{account_id}/sessions/{session_id}` | none | internal | 204 | 403, 404 | `handlers_orgs_characterization_test.go` |
| GET | `/admins` | `instanceAdminsQueryOptions` | internal | 200 Page of InstanceAdmin | 200, 403 | `handlers_instance_test.go` `TestAddInstanceAdmin`; `handlers_orgs_characterization_test.go` |
| POST | `/admins` | `addInstanceAdmin` | internal | 204 | 204, 403, 404, 422 | `handlers_instance_test.go` `TestAddInstanceAdmin`; `handlers_orgs_characterization_test.go` |
| DELETE | `/admins/{account_id}` | `removeInstanceAdmin` | internal | 204 | 204, 403, 404, 422 | `handlers_instance_characterization_test.go` `TestInstanceLastAdminRemovalCharacterization`; `handlers_orgs_characterization_test.go` |
| POST | `/encryption/rotate` | none | internal | 200 rotation report (counts) | 200, 403 | `keyrotation_test.go` `TestRotateEncryptionKeysEndpointReturnsReport`; `handlers_orgs_characterization_test.go` |

### Organizations and members

Base path: `/api/v1/orgs`. Owner: `orgs.Service`; member sessions: `identity.Service`; runtime settings and purges: `settings.Service`. Authentication: Bearer + org membership, except `POST /orgs` (instance admin).

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| POST | `(base)` | `createInstanceOrganization` | internal | 201 Organization | 201, 403, 422 | `handlers_auth_test.go` `TestGetSession`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}` | `orgQueryOptions` | candidate | 200 Organization | 200, 401, 403, 404 | `handlers_auth_test.go` `TestOrgAccessSessionRevocationBlocksOnlyThatOrg`; `handlers_gap_characterization_test.go` |
| PATCH | `/{org_slug}` | `updateOrganization` | internal | 200 Organization | 200, 400, 401, 403, 404, 422 | `handlers_orgs_test.go` `TestUpdateOrganization`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}` | `deleteOrganization` | internal | 204 or 202 R | 202, 204, 401, 403, 404 | `handlers_orgs_test.go` `TestDeleteOrganization`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/runtime-settings` | `orgRuntimeSettingsQueryOptions` | internal | 200 `{overrides, effective, constraints}` | 200 | `handlers_runtime_settings_test.go` `TestOrganizationRuntimeSettingsInheritanceAndClear`; `handlers_orgs_characterization_test.go` |
| PATCH | `/{org_slug}/runtime-settings` | `updateOrgRuntimeSettings` | internal | 200 same, plus optional `query_history_rows_remain`, `query_favorites_rows_remain` | 200, 400, 403, 422 | `handlers_runtime_settings_test.go` `TestOrganizationRuntimeSettingsInheritanceAndClear`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}/query-history` | `clearOrgQueryHistory` | internal | 204 | 204, 403 | `handlers_runtime_settings_test.go` `TestPurgeOrganizationQueryHistory`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}/query-favorites` | `clearOrgQueryFavorites` | internal | 204 | 204, 403 | `handlers_runtime_settings_test.go` `TestPurgeOrganizationQueryFavorites`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/members` | `orgMembersQueryOptions` | internal | 200 Page of OrgMember | 200 | `handlers_orgs_test.go` `TestListOrgMembers`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/members/{account_id}` | `orgMemberQueryOptions` | internal | 200 OrgMember | 200, 404 | `handlers_orgs_test.go` `TestGetOrgMemberAndTeams`; `handlers_orgs_characterization_test.go` |
| PATCH | `/{org_slug}/members/{account_id}` | `updateOrgMemberRole` | internal | 204 or 202 R | 204, 403, 404, 422 | `handlers_orgs_test.go` `TestListOrgMembers_SupportsPaginationSearchFilterAndSort`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}/members/{account_id}` | none | internal | 204 or 202 R | 202, 204, 403, 422 | `handlers_orgs_test.go` `TestRemoveOrgMember`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/members/{account_id}/teams` | `orgMemberTeamsQueryOptions` | internal | 200 Page of Team | 200, 404 | `handlers_orgs_test.go` `TestGetOrgMemberAndTeams`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/members/{account_id}/sessions` | none | internal | 200 Page of org access sessions | 200, 403, 404 | `handlers_gap_characterization_test.go` `TestOwnOrgAccessSessionRevocationCharacterization`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}/members/{account_id}/sessions/{session_id}` | none | internal | 204 | 204, 403, 404 | `handlers_gap_characterization_test.go` `TestOwnOrgAccessSessionRevocationCharacterization`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/invitations` | `orgInvitationsQueryOptions` | internal | 200 Page of OrganizationInvitation | 200, 403 | `handlers_invitations_test.go` `TestOrganizationInvitationListResendAndRevoke`; `handlers_orgs_characterization_test.go` |
| POST | `/{org_slug}/invitations` | `inviteOrgUser` | internal | 201 `{invitation, invite_url?, delivery_status}` | 201, 400, 403, 404, 422 | `handlers_gap_characterization_test.go` `TestInvitationAcceptUnavailableCharacterization`; `handlers_orgs_characterization_test.go` |
| POST | `/{org_slug}/invitations/{invitation_id}/resend` | `resendOrgInvitation` | internal | 200 same as create | 200, 403, 404 | `handlers_invitations_test.go` `TestOrganizationInvitationListResendAndRevoke`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}/invitations/{invitation_id}` | `revokeOrgInvitation` | internal | 204 | 204, 403, 404 | `handlers_gap_characterization_test.go` `TestInvitationAcceptUnavailableCharacterization`; `handlers_orgs_characterization_test.go` |

### Organization teams

Base path: `/api/v1/orgs/{org_slug}/teams`. Owner: `orgs.Service`. Authentication: Bearer + org membership.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `(base)` | `orgTeamsQueryOptions` | internal | 200 Page of Team | 200, 403 | `handlers_teams_test.go` `TestCreateAndListTeams`; `handlers_orgs_characterization_test.go` |
| POST | `(base)` | `createOrgTeam` | internal | 201 Team | 201, 400, 403, 422 | `handlers_orgs_test.go` `TestGetOrgMemberAndTeams`; `handlers_orgs_characterization_test.go` |
| GET | `/{team_slug}` | `orgTeamQueryOptions` | internal | 200 Team | 200, 403, 404 | `handlers_teams_test.go` `TestGetAndDeleteTeam`; `handlers_orgs_characterization_test.go` |
| PATCH | `/{team_slug}` | `updateOrgTeam` | internal | 204 | 204, 403, 404, 422 | `handlers_orgs_characterization_test.go` |
| DELETE | `/{team_slug}` | none | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_teams_test.go` `TestGetAndDeleteTeam`; `handlers_orgs_characterization_test.go` |
| GET | `/{team_slug}/members` | `orgTeamMembersQueryOptions` | internal | 200 Page of TeamMember | 200, 403, 404 | `handlers_teams_test.go` `TestAddTeamMemberRejectsNonOrgMember`; `handlers_orgs_characterization_test.go` |
| POST | `/{team_slug}/members` | `addOrgTeamMember` | internal | 204 | 204, 403, 404, 422 | `handlers_orgs_test.go` `TestGetOrgMemberAndTeams`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{team_slug}/members/{account_id}` | `removeOrgTeamMember` | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_teams_test.go` `TestTeamMemberManagement`; `handlers_orgs_characterization_test.go` |

### Organization RBAC

Base path: `/api/v1/orgs/{org_slug}`. Owner: `rbac.Service`. Authentication: Bearer + org membership.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `/permissions` | `orgPermissionsQueryOptions` | internal | 200 permission catalog (6 keys) | 200 | `handlers_policy_test.go` `TestListPermissions`; `handlers_orgs_characterization_test.go` |
| GET | `/permissions/effective` | `orgEffectivePermissionsQueryOptions` | internal | 200 `{resource_type, resource_id, permissions}` | 200, 404, 422 | `handlers_effective_permissions_test.go` `TestEffectivePermissionsConnectionFiltersToConnectionPermissionsOnly`; `handlers_orgs_characterization_test.go` |
| GET | `/roles` | `orgRolesQueryOptions` | internal | 200 Page of Role | 200, 403, 422 | `handlers_access_test.go` `TestOrgConnectionRoleGrantsDiscoveryAcrossMultipleBranches`; `handlers_orgs_characterization_test.go` |
| POST | `/roles` | `createOrgRole` | internal | 201 Role | 201, 403, 422 | `handlers_access_test.go` `TestOrgConnectionRoleGrantsDiscoveryAcrossMultipleBranches`; `handlers_orgs_characterization_test.go` |
| GET | `/roles/{role_id}` | `orgRoleQueryOptions` | internal | 200 Role | 200, 403, 404 | `handlers_policy_test.go` `TestRoleLifecycle`; `handlers_orgs_characterization_test.go` |
| PATCH | `/roles/{role_id}` | `updateOrgRole` | internal | 200 or 202 Role | 200, 403, 404, 422 | `handlers_policy_test.go` `TestUpdateRole`; `handlers_orgs_characterization_test.go` |
| DELETE | `/roles/{role_id}` | `deleteOrgRole` | internal | 204 | 204, 403, 404, 409 | `handlers_policy_test.go` `TestRoleLifecycle`; `handlers_orgs_characterization_test.go` |
| GET | `/policies` | `orgPoliciesQueryOptions` | internal | 200 Page of PolicyBinding | 200, 403 | `handlers_policy_test.go` `TestGetOrgPolicy`; `handlers_orgs_characterization_test.go` |
| POST | `/policies` | `createOrgPolicy` | internal | 204 | 204, 400, 403, 404, 422 | `handlers_access_test.go` `TestGetConnectionAccessibleViaOrgPermission`; `handlers_orgs_characterization_test.go` |
| GET | `/policies/{binding_id}` | `orgPolicyQueryOptions` | internal | 200 PolicyBinding | 200, 403, 404 | `handlers_policy_test.go` `TestGetOrgPolicy`; `handlers_orgs_characterization_test.go` |
| DELETE | `/policies/{binding_id}` | `deleteOrgPolicy` | internal | 204 or 202 R | 202, 204, 403, 404, 422 | `handlers_policy_characterization_test.go` `TestOrgProtectedPolicyRevokeCharacterization`; `handlers_orgs_characterization_test.go` |

### Workspaces and environments

Base path: `/api/v1/orgs/{org_slug}/workspaces`. Owner: `catalog.Service`. Authentication: Bearer + org membership.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `(base)` | `orgWorkspacesQueryOptions` | candidate | 200 Page of Workspace | 200 | `handlers_access_test.go` `TestListWorkspacesIncludesWorkspaceFromConnectionAccess`; `handlers_orgs_characterization_test.go` |
| POST | `(base)` | `createOrgWorkspace` | internal | 201 Workspace | 201, 400, 403, 422 | `handlers_access_test.go` `TestGrantConnectionPolicyWrongWorkspace`; `handlers_gap_characterization_test.go` |
| GET | `/{ws_id}` | `orgWorkspaceQueryOptions` | candidate | 200 Workspace | 200, 404 | `handlers_access_test.go` `TestGetWorkspaceAccessibleViaConnectionPermission`; `handlers_orgs_characterization_test.go` |
| PATCH | `/{ws_id}` | `updateOrgWorkspace` | internal | 204 | 204, 400, 403, 404, 422 | `handlers_access_test.go` `TestGrantMultiPermissionRole`; `handlers_gap_characterization_test.go` |
| DELETE | `/{ws_id}` | `deleteOrgWorkspace` | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_workspaces_test.go` `TestGetAndDeleteWorkspace`; `handlers_orgs_characterization_test.go` |
| GET | `/{ws_id}/environments` | `orgEnvironmentsQueryOptions` | candidate | 200 Page of Environment | 200, 404 | `handlers_access_test.go` `TestEnvScopedRoleFiltersEnvironmentList`; `handlers_orgs_characterization_test.go` |
| POST | `/{ws_id}/environments` | `createWorkspaceEnvironment` | internal | 201 Environment | 201, 403, 404, 422 | `handlers_access_test.go` `TestEnvScopedRoleFiltersEnvironmentList`; `handlers_orgs_characterization_test.go` |
| GET | `/{ws_id}/environments/{env_id}` | none | candidate | 200 Environment | 200, 404 | `handlers_access_test.go` `TestEnvironmentVisibilityFromConnectionPermissionDoesNotGrantWrite`; `handlers_orgs_characterization_test.go` |
| PATCH | `/{ws_id}/environments/{env_id}` | `updateWorkspaceEnvironment` | internal | 204 | 204, 403, 404, 422 | `handlers_environments_test.go` `TestEnvironmentLifecycle`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{ws_id}/environments/{env_id}` | `deleteWorkspaceEnvironment` | internal | 204 | 204, 403, 404 | `handlers_environments_test.go` `TestEnvironmentLifecycle`; `handlers_orgs_characterization_test.go` |

### Workspace membership and RBAC

Base path: `/api/v1/orgs/{org_slug}/workspaces/{ws_id}`. Owner: users and teams: `catalog.Service`; the rest: `rbac.Service`. Authentication: Bearer + org membership.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `/users` | `orgWorkspaceMembersQueryOptions` | internal | 200 Page of WorkspaceMember | 200, 403, 404 | `handlers_workspace_memberships_test.go` `TestRemovingOrgMemberClearsWorkspaceAndTeamDerivedMembership`; `handlers_orgs_characterization_test.go` |
| GET | `/users/effective` | `orgWorkspaceEffectiveMembersQueryOptions` | internal | 200 Page of WorkspaceEffectiveMember | 200, 403, 404 | `handlers_workspace_memberships_test.go` `TestWorkspaceEffectiveMembersAPI_ReturnsDirectAndTeamInheritedSources`; `handlers_orgs_characterization_test.go` |
| POST | `/users` | `addWorkspaceUser` | internal | 204 | 204, 403, 404, 422 | `handlers_workspace_memberships_test.go` `TestRemovingOrgMemberClearsWorkspaceAndTeamDerivedMembership`; `handlers_orgs_characterization_test.go` |
| DELETE | `/users/{account_id}` | `removeWorkspaceUser` | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_workspace_memberships_test.go` `TestWorkspaceMembersAPI_AddListRemoveAndVisibility`; `handlers_orgs_characterization_test.go` |
| GET | `/teams` | `orgWorkspaceTeamsQueryOptions` | internal | 200 Page of WorkspaceTeam | 200, 403, 404 | `handlers_workspace_memberships_test.go` `TestWorkspaceTeamsAPI_AddListRemoveAndDerivedVisibility`; `handlers_orgs_characterization_test.go` |
| POST | `/teams` | `addWorkspaceTeam` | internal | 204 | 204, 403, 404, 422 | `handlers_workspace_memberships_test.go` `TestRemovingOrgMemberClearsWorkspaceAndTeamDerivedMembership`; `handlers_orgs_characterization_test.go` |
| DELETE | `/teams/{team_id}` | `removeWorkspaceTeam` | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_workspace_memberships_test.go` `TestWorkspaceTeamsAPI_AddListRemoveAndDerivedVisibility`; `handlers_orgs_characterization_test.go` |
| GET | `/permissions` | none | internal | 200 `{permissions, permission_details}` | 200, 404 | `handlers_workspace_policy_test.go` `TestListWorkspacePermissions`; `handlers_orgs_characterization_test.go` |
| GET | `/roles` | `orgWorkspaceRolesQueryOptions` | internal | 200 Page of Role | 200, 403, 404 | `handlers_access_test.go` `TestRevokeWorkspaceRoleBinding`; `handlers_orgs_characterization_test.go` |
| POST | `/roles` | `createWorkspaceRole` | internal | 201 Role | 201, 400, 403, 404, 422 | `handlers_policy_test.go` `TestListRoles_SupportsScopeFilter`; `handlers_orgs_characterization_test.go` |
| GET | `/roles/{role_id}` | `orgWorkspaceRoleQueryOptions` | internal | 200 Role | 200, 403, 404 | `handlers_workspace_policy_test.go` `TestGetWorkspaceRole`; `handlers_orgs_characterization_test.go` |
| PATCH | `/roles/{role_id}` | `updateWorkspaceRole` | internal | 200 or 202 Role | 200, 403, 404, 422 | `handlers_workspace_policy_test.go` `TestUpdateWorkspaceRole`; `handlers_orgs_characterization_test.go` |
| DELETE | `/roles/{role_id}` | `deleteWorkspaceRole` | internal | 204 | 204, 403, 404, 409 | `handlers_workspace_policy_test.go` `TestDeleteWorkspaceRole`; `handlers_orgs_characterization_test.go` |
| GET | `/policies` | `orgWorkspacePoliciesQueryOptions` | internal | 200 Page of PolicyBinding | 200, 403, 404 | `handlers_access_test.go` `TestGrantConnectionPolicyBinding`; `handlers_orgs_characterization_test.go` |
| POST | `/policies` | `createWorkspacePolicy` | internal | 204 | 204, 400, 403, 404, 422 | `handlers_access_test.go` `TestEnvScopedRoleFiltersEnvironmentList`; `handlers_exports_characterization_test.go` |
| GET | `/policies/{binding_id}` | `orgWorkspacePolicyQueryOptions` | internal | 200 PolicyBinding | 200, 403, 404 | `handlers_orgs_characterization_test.go` |
| DELETE | `/policies/{binding_id}` | `deleteWorkspacePolicy` | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_access_test.go` `TestRevokeWorkspacePermissionBinding`; `handlers_orgs_characterization_test.go` |

### Workspace sessions, jobs, history and favorites

Base path: `/api/v1/orgs/{org_slug}/workspaces/{ws_id}`. Owner: sessions, history, favorites: `query.Service`; jobs: `jobs.Service`. Authentication: Bearer + org membership.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `/sessions` | `workspaceSessionsQueryOptions` | ide | 200 `{items}` | 200, 403, 404 | `handlers_connections_test.go` `TestListActiveSessions_ClearedAfterDisconnect`; `handlers_query_characterization_test.go` |
| DELETE | `/sessions/{session_id}` | none | ide | 204 | 204, 403, 404 | `handlers_connections_test.go` `TestRevokeWorkspaceDatabaseSession_AdminCanRevokeWorkspaceSession`; `handlers_query_characterization_test.go` |
| GET | `/jobs` | `orgWorkspaceJobsQueryOptions` | ide | 200 Page of JobRecord | 200, 403, 422 | `handlers_jobs_characterization_test.go` `TestJobRoutesCharacterization` |
| GET | `/jobs/{job_id}` | none | ide | 200 JobRecord | 200, 403, 404 | `handlers_jobs_characterization_test.go` `TestJobRoutesCharacterization` |
| GET | `/jobs/{job_id}/events` | `getJobEvents` | ide | 200 `{items, next_after_id?}` | 200, 403, 404, 422 | `handlers_jobs_characterization_test.go` `TestJobRoutesCharacterization` |
| POST | `/jobs/{job_id}/cancel` | `cancelExportJob` | ide | 200 JobRecord | 200, 403, 404 | `handlers_jobs_characterization_test.go` `TestJobRoutesCharacterization` |
| GET | `/history` | `orgWorkspaceQueryHistoryInfiniteQueryOptions` | ide | 200 Page of QueryHistoryEntry | 200, 403, 404 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| GET | `/query-favorites` | `orgWorkspaceQueryFavoritesQueryOptions` | ide | 200 `{items}` | 200, 403, 404 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| POST | `/query-favorites` | `createQueryFavorite` | ide | 201 QueryFavorite | 201, 403, 404, 422 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization`; `handlers_schema_characterization_test.go` |
| PATCH | `/query-favorites/{favorite_id}` | `updateQueryFavorite` | ide | 200 QueryFavorite | 200, 403, 404 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| DELETE | `/query-favorites/{favorite_id}` | `deleteQueryFavorite` | ide | 204 | 204, 403, 404 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |

### Workspace files

Base path: `/api/v1/orgs/{org_slug}/workspaces/{ws_id}/files`. Owner: `files.Service`. Authentication: Bearer + org membership.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `/private` | `orgWorkspacePrivateFilesQueryOptions` (no caller) | ide | 200 `{items}` | 200, 403 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| POST | `/private` | `createPrivateWorkspaceFile` | ide | 201 WorkspaceFile | 201, 403 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/private/browser` | `orgWorkspacePrivateFileBrowserQueryOptions` | ide | 200 `{file, path, children}` | 200, 403 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/private/recent` | `orgWorkspacePrivateRecentFilesQueryOptions` (no caller) | ide | 200 `{items}` | 200, 403, 422 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/private/search` | `orgWorkspacePrivateFileSearchQueryOptions` | ide | 200 `{query, results, files_scanned, truncated}` | 200, 403, 422 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/private/{file_id}` | none | ide | 200 WorkspaceFile | 200, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| PATCH | `/private/{file_id}` | `renamePrivateWorkspaceFile` | ide | 200 WorkspaceFile | 200, 404, 409, 422 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| DELETE | `/private/{file_id}` | `deletePrivateWorkspaceFile` | ide | 204 | 204, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| POST | `/private/{file_id}/duplicate` | `duplicatePrivateWorkspaceFile` | ide | 201 WorkspaceFile | 201, 404, 422 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/private/{file_id}/content` | `getPrivateWorkspaceFileContent`, `downloadPrivateWorkspaceFile` | ide | 200 file bytes + `ETag` | 200, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| PUT | `/private/{file_id}/content` | `updatePrivateWorkspaceFileContent` | ide | 200 content record + `ETag` | 200, 404, 409 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/shared` | `orgWorkspaceSharedFilesQueryOptions` (no caller) | ide | 200 `{items}` | 200, 403 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| POST | `/shared` | none | ide | 201 WorkspaceFile | 201, 400, 403 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization`; `handlers_orgs_characterization_test.go` |
| GET | `/shared/browser` | `orgWorkspaceSharedFileBrowserQueryOptions` | ide | 200 `{file, path, children}` | 200, 403 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/shared/recent` | `orgWorkspaceSharedRecentFilesQueryOptions` (no caller) | ide | 200 `{items}` | 200, 403 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/shared/search` | `orgWorkspaceSharedFileSearchQueryOptions` | ide | 200 `{query, results, files_scanned, truncated}` | 200, 403 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/shared/{file_id}` | none | ide | 200 WorkspaceFile | 200, 403, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| PATCH | `/shared/{file_id}` | `renameSharedWorkspaceFile` | ide | 200 WorkspaceFile | 200, 403, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| DELETE | `/shared/{file_id}` | none | ide | 204 | 204, 403, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/shared/{file_id}/content` | none | ide | 200 file bytes + `ETag` | 200, 403, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| PUT | `/shared/{file_id}/content` | none | ide | 200 content record + `ETag` | 200, 403, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |

### Connections

Base path: `/api/v1/orgs/{org_slug}/workspaces/{ws_id}/connections`. Owner: CRUD, test, reveal: `catalog.Service`; exports: `exportjob.Service`; the rest: `query.Service`. Authentication: Bearer + org membership; live operations also use `X-Warden-Session`.

Each row stands for two routes with the same handler. The class shown is for the workspace form. The environment form, `/api/v1/orgs/{org_slug}/workspaces/{ws_id}/environments/{env_id}/connections` plus the same suffix, is class `alias`. Its 31 `/{conn_id}` routes are approved for removal; its 3 collection routes stay. It has no consumer: its only client function, `orgConnectionsQueryOptions`, has no caller.

| Method | Path | SPA client function | Class | Success | Recorded, workspace form | Recorded, environment form | Test |
|---|---|---|---|---|---|---|---|
| GET | `(base)` | `orgWorkspaceConnectionsQueryOptions` | candidate | 200 Page of Connection | 200, 404 | 200, 404 | `handlers_access_test.go` `TestListConnectionsExcludesConnectionsFromEnvironmentReadOnly`; `handlers_connections_characterization_test.go` |
| POST | `(base)` | `createConnection` | internal | 201 ConnectionDetail | 201, 403, 404 | 201, 400, 403, 404, 422 | `handlers_access_test.go` `TestEnvironmentVisibilityFromConnectionPermissionDoesNotGrantWrite`; `handlers_connections_characterization_test.go` |
| POST | `/test` | `testConnection` | internal | 200 `{ok, latency_ms, error?, scope_discovery?, scope_discovery_error?}` | 200, 403, 404 | 200, 403, 404, 422 | `handlers_connections_characterization_test.go` `TestConnectionRoutesCharacterization` |
| GET | `/{conn_id}` | `connectionDetailQueryOptions` | internal | 200 ConnectionDetail | 200, 404 | 200, 404 | `handlers_connection_secrets_test.go` `TestConnectionResponsesReportSecretStateWithoutValues`; `handlers_connections_characterization_test.go` |
| PATCH | `/{conn_id}` | `updateConnection` | internal | 204 or 202 R | 204, 403, 404 | 202, 204, 403, 404, 409, 422 | `handlers_connection_secrets_test.go` `TestConnectionResponsesReportSecretStateWithoutValues`; `handlers_connections_characterization_test.go` |
| DELETE | `/{conn_id}` | `deleteWorkspaceConnection` | internal | 204 or 202 R | 204, 403, 404 | 202, 204, 403, 404 | `handlers_connections_characterization_test.go` `TestConnectionRoutesCharacterization` |
| POST | `/{conn_id}/secrets/{name}/reveal` | `revealConnectionSecret` | internal | 200 `{value}` | 200 | 200, 403, 404, 409, 422 | `handlers_connection_secrets_test.go` `TestConnectionSecretsNeverLeak` |
| POST | `/{conn_id}/connect` | `connectToConnection` | ide | 200 `{session_id, reused}` | 200, 403, 404 | 200, 403, 404, 409, 422, 500 | `handlers_connections_characterization_test.go` `TestConnectionRoutesCharacterization`; `handlers_exports_characterization_test.go` |
| DELETE | `/{conn_id}/session` | `disconnectFromConnection` | ide | 204 | 204 | 204, 400, 404 | `handlers_connections_test.go` `TestDisconnectFromDatabase_CanReconnectAfterDisconnect`; `handlers_query_characterization_test.go` |
| POST | `/{conn_id}/session/cancel` | `cancelConnectionStatement` | ide | 204 | none | 204, 400 | `handlers_connections_test.go` `TestCancelDatabaseStatement_KeepsIdleSession` |
| POST | `/{conn_id}/query` | `runConnectionQuery` | ide | 200 ResultSet + `transaction`; cursor fields when paged | 200 | 200, 400, 403, 404, 410, 422, 499 | `handlers_connections_test.go` `TestCancelDatabaseStatement_KeepsIdleSession`; `handlers_query_characterization_test.go` |
| POST | `/{conn_id}/query-cursors` | none | ide | 200 cursor page | none | 200, 403, 404, 410, 422 | `handlers_connections_test.go` `TestQueryCursorCloseAndRouteIsolation`; `handlers_query_characterization_test.go` |
| POST | `/{conn_id}/query-cursors/{query_cursor_id}/fetch` | `fetchConnectionCursorPage` | ide | 200 cursor page | 200 | 200, 403, 404, 410, 499 | `handlers_connections_test.go` `TestExecuteQueryReturnsCursorForPagedDQL`; `handlers_query_characterization_test.go` |
| DELETE | `/{conn_id}/query-cursors/{query_cursor_id}` | `closeConnectionQueryCursor` | ide | 204 | none | 204, 404 | `handlers_connections_test.go` `TestQueryCursorCloseAndRouteIsolation`; `handlers_query_characterization_test.go` |
| GET | `/{conn_id}/transaction` | `getConnectionTransactionStatus` | ide | 200 TransactionStatus | none | 200, 403, 404, 410 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| POST | `/{conn_id}/transaction/mode` | `setConnectionTransactionMode` | ide | 200 TransactionStatus | none | 200, 400, 403, 404, 409, 410, 422 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization`; `handlers_schema_characterization_test.go` |
| POST | `/{conn_id}/transaction/commit` | `commitConnectionTransaction` | ide | 200 TransactionStatus | none | 200, 403, 404, 410 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| POST | `/{conn_id}/transaction/rollback` | `rollbackConnectionTransaction` | ide | 200 TransactionStatus | none | 200, 403, 404, 409, 410 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| GET | `/{conn_id}/history` | `orgConnectionQueryHistoryQueryOptions` (no caller) | ide | 200 Page of QueryHistoryEntry | none | 200, 403, 404 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| POST | `/{conn_id}/history` | `recordQueryHistoryEntry` | ide | 201 QueryHistoryEntry | none | 201, 403, 404, 422 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization`; `handlers_schema_characterization_test.go` |
| DELETE | `/{conn_id}/history` | `clearQueryHistoryForConnection` | ide | 204 | none | 204, 403, 404 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| DELETE | `/{conn_id}/history/{history_id}` | `deleteQueryHistoryEntry` | ide | 204 | none | 204, 403, 404 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| POST | `/{conn_id}/completion` | `completeConnectionSQL` | ide | 200 completion result | none | 200, 400, 403, 404 | `handlers_completion_test.go` `TestCompleteConnectionSQLIgnoresSessionFromAnotherConnection`; `handlers_schema_characterization_test.go` |
| POST | `/{conn_id}/exports` | `createExport` | ide | 201 JobRecord | none | 201, 403, 404, 501 | `handlers_exports_characterization_test.go` `TestExportRoutesCharacterization` |
| POST | `/{conn_id}/exports/download` | `downloadExport` | ide | 200 `text/csv` stream | none | 200, 403, 404, 501 | `handlers_exports_characterization_test.go` `TestExportRoutesCharacterization` |
| GET | `/{conn_id}/schema/completion-index` | `getConnectionCompletionIndex` | ide | 200 completion index | none | 200, 403, 404 | `handlers_completion_index_test.go` `TestCompletionIndexIgnoresForeignSession`; `handlers_schema_characterization_test.go` |
| GET | `/{conn_id}/schema/tree` | `schemaTreeQueryOptions` | ide | 200 navigator grammar + `editor?`, `statements?` | none | 200, 403, 404, 501 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| GET | `/{conn_id}/schema/nodes` | `schemaNodesQueryOptions` | ide | 200 NavigatorListing | none | 200, 400, 403, 404, 409, 410 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| POST | `/{conn_id}/schema/refresh` | `refreshSchemaNodes` | ide | 200 `{items}` | none | 200, 403, 404, 409, 410 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| POST | `/{conn_id}/schema/objects` | `orgConnectionObjectQueryOptions`, `orgConnectionObjectsQueryOptions` | ide | 200 `{objects}` | none | 200, 403, 404, 409, 410 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| GET | `/{conn_id}/schema/object/definition` | `orgConnectionObjectDefinitionQueryOptions` | ide | 200 `{descriptor}` | none | 200, 403, 404, 409, 410 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| GET | `/{conn_id}/schema/relationships` | `orgConnectionRelationshipsQueryOptions` | ide | 200 `{graph}` | none | 200, 403, 404, 409, 410 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| POST | `/{conn_id}/schema/mutations` | `applyConnectionSchemaEdit` | ide | 200 `{applied, schema, transaction, listings?}` | none | 200, 400, 403, 404, 410, 422 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| POST | `/{conn_id}/schema/statements` | `orgConnectionGenerateStatementQueryOptions` | ide | 200 `{sql}` | none | 200, 400, 403, 404, 410, 422 | `handlers_schema_characterization_test.go` `TestSchemaStatementGenerationAllowedCharacterization` |

## Aliases

The maintainer approved the removals marked below on 2026-12-22:

> yes please. delete duplicate urls given that web is not using it.

SQLW-265 does the removal, and its prerequisites still apply. The routes stay registered until then. Move the tests to the remaining routes first.

| Alias | Same as | Decision |
|---|---|---|
| `GET /api/v1/me` | `GET /api/v1/account` | Approved: remove after its tests move |
| 31 environment-form per-connection routes | Workspace form | Approved: remove after their tests move |
| Environment-form `GET /connections` | Workspace form with `?environment_id=` | Stays: one difference, see below |
| Environment-form `POST /connections` and `POST /connections/test` | Workspace form | Stays: authorization differs |

**`/me` and `/account`.** Both call `getAccount` behind the same middleware. `/me` was the root of the personal-space routes, which are gone. The web app reads `GET /session` instead and calls neither `GET`; it uses only `PATCH /account`. Keep `/account`, because its `PATCH`, password, organization, and session routes live there. The change that removes `/me` must also update `upgrading.md` and `sqlwarden-architecture.md`, which say it remains, and move the tests that use it as a convenient authenticated URL to `/account`.

**Per-connection routes.** The environment form adds one check: the connection must be in that environment, otherwise 404 (`internal/access/require.go`). The workspace form does not need the environment id.

**Collection routes.** For create and test, the environment form authorizes `conn:create` on the environment and the workspace form authorizes it on the workspace (`authorizeCreate` in `internal/catalog/connections.go`). Environment-scoped roles can include `conn:create`. An account that holds it only on an environment can create a connection only through the environment form. Removing it would take that ability away. For the list, an environment outside the workspace returns 404 in the environment form and an empty page in the workspace form.

**Tests.** The Go tests send 793 requests to the environment form, covering all 34 routes, and 47 to the workspace form, covering 11. The web app uses only the workspace form. Move the tests before removing the 31 environment-form routes, or the routes in use lose their coverage.

SQLW-23 proposes one route shape for connection runtime routes. The approved removal leaves the workspace form for the 31 per-connection routes. SQLW-23 itself is still open.

Not an alias: `POST .../query-cursors` overlaps with `POST .../query` when `use_cursor` is true. The web app uses only the second, but the response bodies differ.

## Differences From The API Contract

Inputs for the normalization ticket, SQLW-263:

1. These lists do not use `items`: `GET /engines` (`engines`), `GET /engines/{driver}/connection-fields` (`fields`), file search (`results`), and `POST .../schema/objects` (`objects`).
2. Job events page by cursor with `after_id` and `next_after_id`, not by `page`.
3. Success for updates varies: `PATCH` returns 204 for team, workspace, environment, connection, and member role, but the resource for account, organization, role, file, and favorite.
4. `POST` policy returns 204 for both organization and workspace. The client types the organization call as returning `PolicyBinding`. Nothing reads the value.
5. The error envelope can carry `error.reason` (credential rejections). The contract does not list it, and the web app does not read it.
6. Statuses without a named code produce `http_<status>`, for example `http_410`, `http_499`, and `http_501`. Decide on names before promising that codes are stable.
7. `GET /session` returns `feature_flags`, which is always empty and missing from the client type.
8. The client still accepts error bodies without the envelope (`parseAPIErrorPayload`). No current JSON handler sends them.
9. The architecture document calls edition capabilities an unauthenticated endpoint. The route requires an account.

## Contract Pilot

These are examples for tracing and tooling. Neither is publicly supported.

- **List operation:** `GET /api/v1/orgs/{org_slug}/workspaces`. It uses the standard page envelope, the web app calls it, and tests cover it.
- **Multi-status operation:** `DELETE /api/v1/orgs/{org_slug}/workspaces/{ws_id}`. It returns an empty 204, or 202 with a body when session revocation is pending. Tests record both, plus 403 and 404. Its class stays internal.

## Unknowns And Gaps

- **No consumer in the repository:** 26 routes, not counting `alias` routes, have no caller and no client function. `…` is the workspace path `/orgs/{org_slug}/workspaces/{ws_id}`:
  - `POST /auth/register`
  - `POST /auth/refresh`
  - `GET /account`
  - `GET /account/sessions`
  - `DELETE /account/sessions`
  - `DELETE /account/sessions/{session_id}`
  - `GET /engines`
  - `GET /instance/accounts/{account_id}/sessions`
  - `DELETE /instance/accounts/{account_id}/sessions`
  - `DELETE /instance/accounts/{account_id}/sessions/{session_id}`
  - `POST /instance/encryption/rotate`
  - `DELETE /orgs/{org_slug}/members/{account_id}`
  - `GET /orgs/{org_slug}/members/{account_id}/sessions`
  - `DELETE /orgs/{org_slug}/members/{account_id}/sessions/{session_id}`
  - `DELETE /orgs/{org_slug}/teams/{team_slug}`
  - `GET …/environments/{env_id}`
  - `GET …/permissions`
  - `DELETE …/sessions/{session_id}`
  - `GET …/jobs/{job_id}`
  - `GET …/files/private/{file_id}`
  - `POST …/files/shared`
  - `GET …/files/shared/{file_id}`
  - `DELETE …/files/shared/{file_id}`
  - `GET …/files/shared/{file_id}/content`
  - `PUT …/files/shared/{file_id}/content`
  - `POST …/connections/{conn_id}/query-cursors`
- **Client function without a caller:** 5 routes, marked *no caller* in the tables.
- **`POST /auth/refresh` has no caller in the web app.** It is part of the sign-in protocol, so do not treat it as unused. Whether the web app should renew tokens is a separate question.
- **23 workspace-form connection routes have no HTTP test.** They show `none` in the connection table.
- **Success statuses without an HTTP test on either form:** 202 for organization member role update, organization role update, and workspace role update; 204 for `DELETE /instance/accounts/{account_id}/sessions/{session_id}`.
- `GET /*` has no test in `internal/web`.

## How This Was Checked

Revision `55c6969b`.

1. Routes come from `internal/web/testdata/route_inventory.golden`, which `TestArchitectureRouteInventory` compares with the running router. `/livez`, `/readyz`, and the edition mount come from `internal/app` and `internal/edition`.
2. Every golden row was matched to exactly one table entry by script, with none missing, extra, or duplicated.
3. Success bodies come from the handlers in `internal/web/handlers_*.go`.
4. Recorded statuses come from a scratch copy with a temporary middleware that logged the method, route pattern, status, and top-level body keys while the `internal/web` tests ran. The middleware is not part of the repository.
5. Consumers come from a search of `frontend/src`, `cmd`, `deploy`, `scripts`, and `.github`, excluding tests.

When a route changes, update its row here together with the golden file.
