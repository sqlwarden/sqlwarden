# API Support

This document lists every HTTP route SQLWarden registers and says who uses it. It also records which routes are publicly supported: none, for now.

**No route is publicly supported.** Any route can change until v1.0.0. A path under `/api/v1` is not a support promise. The maintainer decided this on 2026-12-22:

> for now, lets not promise on any route. we will do that later. until v1 everything can change.

The error envelope, status codes, and list envelope are defined in the [API contract](sqlwarden-architecture.md#api-contract). This document does not repeat them; it lists only the routes that differ.

## Decisions

| # | Decision | State |
|---|---|---|
| 1 | Public subset | **Decided 2026-12-22:** no public routes for now. A subset may be chosen later |
| 2 | Alias removals | **Approved 2026-12-22, removed by SQLW-265:** `GET /me` and the environment form of the 31 routes for one connection. The 3 environment-form collection routes stay. See [Aliases](#aliases) |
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
- `GET /engines` and `GET /engines/{engine_id}`: the payload carries editor capabilities.
- Query, cursor, transaction, session, schema, and completion routes: they depend on a database session named by `X-Warden-Session`, and their shapes follow the editor. Publishing them would promise a long-lived IDE session API.
- All writes, administration, and RBAC routes.

### Breaking changes

**Decided:** before v1.0.0, any route can change.

**Open proposal, not approved,** for v1.0.0 and later:

- A public route changes incompatibly only in a new major API version. Adding an optional response field, an optional parameter, or a new route is compatible. Clients must ignore unknown fields.
- Removing or renaming a field, changing a type, a success status, or an error `code`, and adding a required input are breaking.
- `error.code` is stable; `error.message` is not.
- Every class other than public can change in any release.

### Authentication

An authenticated `/api/v1` request uses `Authorization: Bearer <access token>`. This token is a JWT issued by sign-in, refresh, setup, or acceptance of an invitation that creates an account.

**Deferred, not approved:** the proposal for public routes is to support that and nothing else. It has no effect while no route is public.

- `/mcp` accepts personal access tokens (`access.CredentialAPIKey`) only for organizations that enable MCP. These tokens do not authenticate `/api/v1` requests. No production route accepts `CredentialOAuthToken` or `CredentialSCIMToken`.
- The `refresh_token` cookie is scoped to `/api/v1/auth` and belongs to the browser sign-in protocol. It is not an API credential.

A script that calls `/api/v1` must sign in and renew its access token.

## Classes

Each route has exactly one class.

| Class | Meaning |
|---|---|
| candidate | Listed for a later decision on public routes. No support promise |
| internal | Used by the web app for account, administration, and resource management. No support promise |
| ide | Used by the SQL editor: database sessions, schema, files, jobs, history. No support promise |
| protocol | Setup, sign-in, invitation flows and MCP. Not REST resources |
| alias | A second path to a handler that another route already serves |
| probe | Health probe that the deployment calls. Not REST |
| static | The embedded web app |

`TestRouteClassificationMatchesServer` checks these tables against the running server. See [Adding Or Changing A Route](#adding-or-changing-a-route).

## Adding Or Changing A Route

1. Update the route's row in this document, or add one, in the section with its base path. Give it exactly one class from the table above. Fill in the other columns from the handler and its tests. Remove the row when you remove the route.
2. Run the check for both builds:

   ```bash
   go test ./cmd/sqlwarden -run RouteClass
   go test -tags enterprise ./cmd/sqlwarden -run RouteClass
   ```

3. Regenerate the middleware and handler table, then review its diff:

   ```bash
   go test ./internal/web -run TestArchitectureRouteInventory -update-route-inventory
   ```

4. If the web app calls the route, run `cd frontend && bun run test src/lib/api/route-paths.test.ts`.

The first check builds the server and compares every route it registers with this document. It fails when:

- a registered route has no row (*unclassified*);
- a row names a route that the server does not register (*stale*). A path parameter must have the same name as in the code;
- two rows name the same route (*duplicate*);
- a row's class is not in the class table (*unknown class*);
- a route table cannot be read: no Class column, no "Base path:" line in its section, or a row with the wrong number of cells.

It does not check the other columns. Reviewers must check those.

**Enterprise module routes** need a section with the base path `/api/v1/ee/{module}`, where `{module}` is the module's name. The module must register a chi router, because the check cannot list the routes of any other handler. Only the enterprise build can find a stale enterprise row.

The frontend check compares the method and path of each API call in `frontend/src/lib/api` with `internal/web/testdata/route_inventory.golden`. It fails when a call matches no route, or when it cannot determine a call's method or path. It does not check request or response bodies.

CI runs the Go checks in the Go test job and the frontend check in the frontend job.

## Reading The Tables

- **Owner** is the service that authorizes the call.
- **SPA client function** is in `frontend/src/lib/api`. *No caller* means the function exists but no production code calls it. *None* means the repository has no consumer at all.
- **External consumers are unknown for every route.** The repository has no usage data or published client.
- **202 R** is `{"session_revocation":{"status":"pending"}}`.
- **unreadable** is the answer to a caller who may update the record but not read it. See [Single Resources And Actions](sqlwarden-architecture.md#single-resources-and-actions).
- **Recorded** lists the statuses that the `internal/web` tests produced in the handler or its path middleware. A success status listed under Success but not under Recorded comes from the handler code and has no HTTP test.
- **Test** names one test that reaches a success response, plus a characterization file when there is one. `handlers_orgs_characterization_test.go` and `handlers_auth_characterization_test.go` hold the shared runners, so they also stand for the characterization tables in other files.
- Paths omit the trailing slash. The golden file shows one on some routes; both forms match.

These statuses apply broadly and appear under Recorded only where a test covers them:

- 401 on every route that requires an account. 401 also answers any `/api/v1` request that carries an invalid `Authorization` header, including `protocol` routes.
- 404 on organization routes for non-members and for malformed path ids.
- 400 for malformed JSON, 422 for invalid input or list parameters, 500 for unexpected failures, and 503 `settings_unavailable` when runtime settings cannot be read.

## Operational And Mounted Surfaces

Base path: none (full paths).

| Method | Path | Class | Registered in | Consumer | Authentication | Response | Test |
|---|---|---|---|---|---|---|---|
| GET | `/livez` | probe | `internal/app/processkinds.go` | Helm liveness probe | None | 200 empty, or 503 text | `internal/app/build_test.go` `TestHealthRoutesOnAllProcess` |
| GET | `/readyz` | probe | `internal/app/processkinds.go` | Helm startup and readiness probes | None | 200 empty, or 503 text | `internal/app/build_test.go` `TestReadyzReportsStartState` |
| POST | `/mcp` | protocol | `internal/web/routes.go` | MCP client | Separate bearer chain | MCP response when enabled; 401 while disabled | `TestMCPDisabled` |
| GET | `/mcp` | protocol | `internal/web/routes.go` | MCP client | Separate bearer chain | 401 while disabled | `TestMCPDisabled` |
| DELETE | `/mcp` | protocol | `internal/web/routes.go` | MCP client | Separate bearer chain | 401 while disabled | `TestMCPDisabled` |
| HEAD | `/mcp` | protocol | `internal/web/routes.go` | MCP client | Separate bearer chain | 401 while disabled | `TestMCPDisabled` |
| OPTIONS | `/mcp` | protocol | `internal/web/routes.go` | MCP client | Separate bearer chain | 401 while disabled | `TestMCPDisabled` |
| PATCH | `/mcp` | protocol | `internal/web/routes.go` | MCP client | Separate bearer chain | 401 while disabled | `TestMCPDisabled` |
| PUT | `/mcp` | protocol | `internal/web/routes.go` | MCP client | Separate bearer chain | 401 while disabled | `TestMCPDisabled` |
| QUERY | `/mcp` | protocol | `internal/web/routes.go` | MCP client | Separate bearer chain | 401 while disabled | `TestMCPDisabled` |
| TRACE | `/mcp` | protocol | `internal/web/routes.go` | MCP client | Separate bearer chain | 401 while disabled | `TestMCPDisabled` |
| CONNECT | `/mcp` | protocol | `internal/web/routes.go` | MCP client | Separate bearer chain | 401 while disabled | `TestMCPDisabled` |
| GET | `/*` | static | `internal/web/routes.go` | Browsers | None | Static file, or `index.html` for an unknown path | None in `internal/web` |

- Health probes are an operational contract with the deployment, not REST, and use plain text.
- `/api/v1/ee/{module}/...` exists only when an enterprise module contributes a route, and requires a bearer token. No module does today: the only module, `audit`, contributes migrations and an audit decorator. The mount is therefore absent in both builds. Each module must document its own contract.
- `/mcp` authenticates before method selection. Only POST carries MCP messages. [MCP is off by default](configuration.md#mcp) for every organization. Browser sign-ins and cookies do not authenticate here.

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
| PATCH | `/account` | `updateAccountProfile` | internal | 200 Account | 200, 401, 422 | `handlers_auth_test.go` `TestUpdateAccount`; `handlers_auth_characterization_test.go` |
| PATCH | `/account/password` | `updateAccountPassword` | internal | 204 | 204, 401, 422 | `handlers_auth_test.go` `TestUpdateAccountPassword`; `handlers_auth_characterization_test.go` |
| GET | `/account/orgs` | `accountOrganizationsQueryOptions` | candidate | 200 Page of AccountOrganization | 200, 401 | `handlers_auth_test.go` `TestGetAccountOrgs`; `handlers_auth_characterization_test.go` |
| POST | `/account/tokens` | none | internal | 201 `{id, token}` once, `no-store` | 201, 400, 401, 403, 409, 422 | `TestTokenHTTP`; `TestTokenHTTPActiveLimit`; `TestMCPDisabled` |
| GET | `/account/tokens` | none | internal | 200 `{items}` own token history | 200, 401 | `TestTokenHTTP`; `TestMCPDisabled` |
| DELETE | `/account/tokens/{token_id}` | none | internal | 204 or 202 R | 202, 204, 401, 404 | `TestTokenHTTP`; `TestTokenCleanupPending`; `TestMCPDisabled` |
| GET | `/account/sessions` | none | internal | 200 Page of sign-in sessions | 200, 401 | `handlers_auth_test.go` `TestAccountSessionsListAndRevoke`; `handlers_auth_characterization_test.go` |
| DELETE | `/account/sessions` | none | internal | 204 | 204, 401 | `handlers_auth_characterization_test.go` `TestAuthRefreshAndLogoutCharacterization` |
| DELETE | `/account/sessions/{session_id}` | none | internal | 204 | 204, 401, 404 | `handlers_auth_characterization_test.go` `TestAuthAccountRoutesCharacterization` |
| GET | `/session` | `sessionQueryOptions` | internal | 200 `{account, organizations, is_instance_admin}` | 200, 401 | `handlers_auth_test.go` `TestGetSession`; `handlers_auth_characterization_test.go` |

### Engine catalog

Base path: `/api/v1/engines`. Owner: `catalog.Service`; vocabulary: `query.Service`. Authentication: Bearer.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `(base)` | none | internal | 200 `{items}` | 200, 401 | `handlers_engines_test.go` `TestListEngines`; `handlers_gap_characterization_test.go` |
| GET | `/{engine_id}` | `engineDetailQueryOptions` | internal | 200 EngineView | 200, 404 | `handlers_engines_test.go` `TestGetEngineIncludesExplainSpec` |
| GET | `/{engine_id}/completion-vocabulary` | `getSQLCompletionVocabulary` | ide | 200 `{dialect, version, suggestions}` | 200, 404 | `handlers_engines_test.go` `TestGetEngineCompletionVocabulary` |
| GET | `/{driver}/connection-fields` | `engineConnectionFieldsQueryOptions` | internal | 200 `{items}` | 200, 401, 404 | `handlers_connection_secrets_test.go` `TestEngineConnectionFields` |

### Instance administration

Base path: `/api/v1/instance`. Owner: `identity.Service`; settings: `settings.Service`; rotate: `keyrotation.Service`; capabilities and configuration: the handler. Authentication: Bearer; instance administrator, except `capabilities` (any account).

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `/capabilities` | `editionCapabilitiesQueryOptions` | internal | 200 `{edition, features}` | 200, 401 | `handlers_capabilities_test.go` `TestCapabilitiesAreAvailableToAuthenticatedRegularAccounts`; `handlers_orgs_characterization_test.go` |
| GET | `/configuration` | `instanceConfigurationQueryOptions` | internal | 200 InstanceConfiguration | 200, 403 | `handlers_runtime_settings_test.go` `TestInstanceBootstrapConfigurationIsSanitized`; `handlers_orgs_characterization_test.go` |
| GET | `/settings` | `instanceSettingsQueryOptions` | internal | 200 InstanceSettings | 200, 403 | `handlers_instance_test.go` `TestGetInstanceSettings`; `handlers_orgs_characterization_test.go` |
| PATCH | `/settings` | `updateInstanceSettings` | internal | 200 InstanceSettings | 200, 400, 403, 422 | `handlers_connections_test.go` `TestExecuteQueryAppliesConfiguredResultLimit`; `handlers_orgs_characterization_test.go` |
| GET | `/orgs` | `instanceOrganizationsQueryOptions` | internal | 200 Page of Organization | 200, 403 | `handlers_instance_test.go` `TestListOrganizations`; `handlers_orgs_characterization_test.go` |
| GET | `/accounts` | `instanceAccountsQueryOptions` | internal | 200 Page of Account | 200, 403 | `handlers_instance_test.go` `TestListInstanceAccounts`; `handlers_orgs_characterization_test.go` |
| POST | `/accounts` | `createInstanceAccount` | internal | 201 Account | 201, 403, 422 | `handlers_instance_test.go` `TestCreateInstanceAccount`; `handlers_orgs_characterization_test.go` |
| GET | `/accounts/{account_id}/sessions` | none | internal | 200 Page of sign-in sessions | 200, 403, 404 | `handlers_orgs_characterization_test.go` |
| DELETE | `/accounts/{account_id}/sessions` | none | internal | 204 | 204, 403, 404 | `handlers_orgs_characterization_test.go` |
| DELETE | `/accounts/{account_id}/sessions/{session_id}` | none | internal | 204 | 403, 404 | `handlers_orgs_characterization_test.go` |
| GET | `/admins` | `instanceAdminsQueryOptions` | internal | 200 Page of InstanceAdmin | 200, 403 | `handlers_instance_test.go` `TestAddInstanceAdmin`; `handlers_orgs_characterization_test.go` |
| POST | `/admins` | `addInstanceAdmin` | internal | 204 | 204, 403, 404, 422 | `handlers_instance_test.go` `TestAddInstanceAdmin`; `handlers_orgs_characterization_test.go` |
| DELETE | `/admins/{account_id}` | `removeInstanceAdmin` | internal | 204 | 204, 403, 404, 422 | `handlers_instance_characterization_test.go` `TestInstanceLastAdminRemovalCharacterization`; `handlers_orgs_characterization_test.go` |
| POST | `/encryption/rotate` | none | internal | 200 rotation report (counts) | 200, 403 | `keyrotation_test.go` `TestRotateEncryptionKeysEndpointReturnsReport`; `handlers_orgs_characterization_test.go` |

### Organizations and members

Base path: `/api/v1/orgs`. Owner: `orgs.Service`; member sessions and tokens: `identity.Service`; runtime settings, MCP settings and purges: `settings.Service`. Authentication: Bearer + org membership, except `POST /orgs` (instance administrator).

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| POST | `(base)` | `createInstanceOrganization` | internal | 201 Organization | 201, 403, 422 | `handlers_auth_test.go` `TestGetSession`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}` | `orgQueryOptions` | candidate | 200 Organization | 200, 401, 403, 404 | `handlers_auth_test.go` `TestOrgAccessSessionRevocationBlocksOnlyThatOrg`; `handlers_gap_characterization_test.go` |
| PATCH | `/{org_slug}` | `updateOrganization` | internal | 200 Organization | 200, 400, 401, 403, 404, 422 | `handlers_orgs_test.go` `TestUpdateOrganization`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}` | `deleteOrganization` | internal | 204 or 202 R | 202, 204, 401, 403, 404 | `handlers_orgs_test.go` `TestDeleteOrganization`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/mcp-settings` | none | internal | 200 `{enabled, read_only, native_execution, max_lifetime_days}` | 200, 401, 403, 404 | `TestTokenHTTP`; `TestMCPDisabled` |
| PATCH | `/{org_slug}/mcp-settings` | none | internal | Accepts partial `{enabled, read_only, native_execution, max_lifetime_days}`; 200 saved settings or 202 saved settings plus R | 200, 202, 400, 401, 403, 422 | `TestTokenHTTP`; `TestTokenCleanupPending`; `TestMCPDisabled` |
| GET | `/{org_slug}/tokens` | none | internal | 200 `{items}` organization token history | 200, 401, 403 | `TestTokenHTTP`; `TestMCPDisabled` |
| DELETE | `/{org_slug}/tokens/{token_id}` | none | internal | 204 or 202 R | 202, 204, 401, 403, 404 | `TestTokenHTTP`; `TestTokenCleanupPending`; `TestMCPDisabled` |
| GET | `/{org_slug}/runtime-settings` | `orgRuntimeSettingsQueryOptions` | internal | 200 `{overrides, effective, constraints}` | 200 | `handlers_runtime_settings_test.go` `TestOrganizationRuntimeSettingsInheritanceAndClear`; `handlers_orgs_characterization_test.go` |
| PATCH | `/{org_slug}/runtime-settings` | `updateOrgRuntimeSettings` | internal | 200 same, plus optional `query_history_rows_remain`, `query_favorites_rows_remain` | 200, 400, 403, 422 | `handlers_runtime_settings_test.go` `TestOrganizationRuntimeSettingsInheritanceAndClear`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}/query-history` | `clearOrgQueryHistory` | internal | 204 | 204, 403 | `handlers_runtime_settings_test.go` `TestPurgeOrganizationQueryHistory`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}/query-favorites` | `clearOrgQueryFavorites` | internal | 204 | 204, 403 | `handlers_runtime_settings_test.go` `TestPurgeOrganizationQueryFavorites`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/members` | `orgMembersQueryOptions` | internal | 200 Page of OrgMember | 200 | `handlers_orgs_test.go` `TestListOrgMembers`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/members/{account_id}` | `orgMemberQueryOptions` | internal | 200 OrgMember | 200, 404 | `handlers_orgs_test.go` `TestGetOrgMemberAndTeams`; `handlers_orgs_characterization_test.go` |
| PATCH | `/{org_slug}/members/{account_id}` | `updateOrgMemberRole` | internal | 200 or 202 OrgMember; unreadable: 204 or 202 R | 200, 202, 204, 403, 404, 422 | `handlers_orgs_test.go` `TestListOrgMembers_SupportsPaginationSearchFilterAndSort`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}/members/{account_id}` | `removeOrgMember` | internal | 204 or 202 R | 202, 204, 403, 422 | `handlers_orgs_test.go` `TestRemoveOrgMember`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/members/{account_id}/teams` | `orgMemberTeamsQueryOptions` | internal | 200 Page of Team | 200, 404 | `handlers_orgs_test.go` `TestGetOrgMemberAndTeams`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/members/{account_id}/sessions` | none | internal | 200 Page of organization access sessions | 200, 403, 404 | `handlers_gap_characterization_test.go` `TestOwnOrgAccessSessionRevocationCharacterization`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}/members/{account_id}/sessions/{session_id}` | none | internal | 204 | 204, 403, 404 | `handlers_gap_characterization_test.go` `TestOwnOrgAccessSessionRevocationCharacterization`; `handlers_orgs_characterization_test.go` |
| GET | `/{org_slug}/invitations` | `orgInvitationsQueryOptions` | internal | 200 Page of OrganizationInvitation | 200, 403 | `handlers_invitations_test.go` `TestOrganizationInvitationListResendAndRevoke`; `handlers_orgs_characterization_test.go` |
| POST | `/{org_slug}/invitations` | `inviteOrgUser` | internal | 201 `{invitation, invite_url?, delivery_status}` | 201, 400, 403, 404, 422 | `handlers_gap_characterization_test.go` `TestInvitationAcceptUnavailableCharacterization`; `handlers_orgs_characterization_test.go` |
| POST | `/{org_slug}/invitations/{invitation_id}/resend` | `resendOrgInvitation` | internal | 200 same as create | 200, 403, 404 | `handlers_invitations_test.go` `TestOrganizationInvitationListResendAndRevoke`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{org_slug}/invitations/{invitation_id}` | `revokeOrgInvitation` | internal | 204 | 204, 403, 404 | `handlers_gap_characterization_test.go` `TestInvitationAcceptUnavailableCharacterization`; `handlers_orgs_characterization_test.go` |

Removing a member, or changing a member's role, also answers 403 when it takes `org:delete` or `org:transfer_ownership` from someone else and the caller does not hold it. See [Taking Owner-Level Permissions](sqlwarden-architecture.md#taking-owner-level-permissions).

### Organization teams

Base path: `/api/v1/orgs/{org_slug}/teams`. Owner: `orgs.Service`. Authentication: Bearer + org membership.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `(base)` | `orgTeamsQueryOptions` | internal | 200 Page of Team | 200, 403 | `handlers_teams_test.go` `TestCreateAndListTeams`; `handlers_orgs_characterization_test.go` |
| POST | `(base)` | `createOrgTeam` | internal | 201 Team | 201, 400, 403, 422 | `handlers_orgs_test.go` `TestGetOrgMemberAndTeams`; `handlers_orgs_characterization_test.go` |
| GET | `/{team_slug}` | `orgTeamQueryOptions` | internal | 200 Team | 200, 403, 404 | `handlers_teams_test.go` `TestGetAndDeleteTeam`; `handlers_orgs_characterization_test.go` |
| PATCH | `/{team_slug}` | `updateOrgTeam` | internal | 200 Team; unreadable: 204 | 200, 204, 403, 404, 422 | `handlers_updates_test.go` `TestEveryRecordUpdateReturnsTheRecord`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{team_slug}` | `deleteOrgTeam` | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_teams_test.go` `TestGetAndDeleteTeam`; `handlers_orgs_characterization_test.go` |
| GET | `/{team_slug}/members` | `orgTeamMembersQueryOptions` | internal | 200 Page of TeamMember | 200, 403, 404 | `handlers_teams_test.go` `TestAddTeamMemberRejectsNonOrgMember`; `handlers_orgs_characterization_test.go` |
| POST | `/{team_slug}/members` | `addOrgTeamMember` | internal | 204 | 204, 403, 404, 422 | `handlers_orgs_test.go` `TestGetOrgMemberAndTeams`; `handlers_orgs_characterization_test.go` |
| DELETE | `/{team_slug}/members/{account_id}` | `removeOrgTeamMember` | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_teams_test.go` `TestTeamMemberManagement`; `handlers_orgs_characterization_test.go` |

Deleting a team, or removing someone else from it, also answers 403 when the team's roles grant `org:delete` or `org:transfer_ownership` and the caller does not hold it. See [Taking Owner-Level Permissions](sqlwarden-architecture.md#taking-owner-level-permissions).

Adding someone to a team answers 422 on `account_id` when a custom role gives the team one of these permissions. See [Owner-Level Permissions In Custom Roles](sqlwarden-architecture.md#owner-level-permissions-in-custom-roles).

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

Only the built-in Owner role can give `org:delete` or `org:transfer_ownership` to someone. For everyone, including owners:

- Creating or updating a custom role answers 422 on `permissions` when the role would gain one of them. The permission catalog marks them with `owner_only: true`.
- Assigning a custom role that has one from an earlier version answers 422 on `role_id`. Such a role has `is_assignable: false`; every other role has `true`. This field is also in workspace roles.

See [Owner-Level Permissions In Custom Roles](sqlwarden-architecture.md#owner-level-permissions-in-custom-roles).

### Workspaces and environments

Base path: `/api/v1/orgs/{org_slug}/workspaces`. Owner: `catalog.Service`. Authentication: Bearer + org membership.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `(base)` | `orgWorkspacesQueryOptions` | candidate | 200 Page of Workspace | 200 | `handlers_access_test.go` `TestListWorkspacesIncludesWorkspaceFromConnectionAccess`; `handlers_orgs_characterization_test.go` |
| POST | `(base)` | `createOrgWorkspace` | internal | 201 Workspace | 201, 400, 403, 422 | `handlers_access_test.go` `TestGrantConnectionPolicyWrongWorkspace`; `handlers_gap_characterization_test.go` |
| GET | `/{ws_id}` | `orgWorkspaceQueryOptions` | candidate | 200 Workspace | 200, 404 | `handlers_access_test.go` `TestGetWorkspaceAccessibleViaConnectionPermission`; `handlers_orgs_characterization_test.go` |
| PATCH | `/{ws_id}` | `updateOrgWorkspace` | internal | 200 Workspace | 200, 400, 403, 404, 422 | `handlers_access_test.go` `TestGrantMultiPermissionRole`; `handlers_gap_characterization_test.go` |
| DELETE | `/{ws_id}` | `deleteOrgWorkspace` | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_workspaces_test.go` `TestGetAndDeleteWorkspace`; `handlers_orgs_characterization_test.go` |
| GET | `/{ws_id}/environments` | `orgEnvironmentsQueryOptions` | candidate | 200 Page of Environment | 200, 404 | `handlers_access_test.go` `TestEnvScopedRoleFiltersEnvironmentList`; `handlers_orgs_characterization_test.go` |
| POST | `/{ws_id}/environments` | `createWorkspaceEnvironment` | internal | 201 Environment | 201, 403, 404, 422 | `handlers_access_test.go` `TestEnvScopedRoleFiltersEnvironmentList`; `handlers_orgs_characterization_test.go` |
| GET | `/{ws_id}/environments/{env_id}` | none | candidate | 200 Environment | 200, 404 | `handlers_access_test.go` `TestEnvironmentVisibilityFromConnectionPermissionDoesNotGrantWrite`; `handlers_orgs_characterization_test.go` |
| PATCH | `/{ws_id}/environments/{env_id}` | `updateWorkspaceEnvironment` | internal | 200 Environment | 200, 403, 404, 422 | `handlers_environments_test.go` `TestEnvironmentLifecycle`; `handlers_orgs_characterization_test.go` |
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
| GET | `/policies` | `orgWorkspacePoliciesQueryOptions` | internal | 200 Page of PolicyBinding | 200, 403, 404 | `handlers_access_test.go` `TestGrantConnectionRoleBinding`; `handlers_orgs_characterization_test.go` |
| POST | `/policies` | `createWorkspacePolicy` | internal | 204 | 204, 400, 403, 404, 422 | `handlers_access_test.go` `TestEnvScopedRoleFiltersEnvironmentList`; `handlers_exports_characterization_test.go` |
| GET | `/policies/{binding_id}` | `orgWorkspacePolicyQueryOptions` | internal | 200 PolicyBinding | 200, 403, 404 | `handlers_orgs_characterization_test.go` |
| DELETE | `/policies/{binding_id}` | `deleteWorkspacePolicy` | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_access_test.go` `TestRevokeWorkspaceRoleBindingRemovesAccess`; `handlers_orgs_characterization_test.go` |

### Workspace sessions, jobs, history and favorites

The browser session list and revoke routes include reusable agent sessions. Workspace members can list and end their own sessions. Listing other accounts' sessions requires `policy:read`; ending them requires `policy:modify`. A personal access token cannot use these routes. See `TestWorkspaceAgentSessions`.

Base path: `/api/v1/orgs/{org_slug}/workspaces/{ws_id}`. Owner: sessions, history, favorites: `query.Service`; jobs: `jobs.Service`. Authentication: Bearer + org membership.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `/sessions` | `workspaceSessionsQueryOptions` | ide | 200 `{items}` | 200, 403, 404 | `handlers_connections_test.go` `TestListDatabaseSessions_ClearedAfterDisconnect`; `handlers_query_characterization_test.go` |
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
| GET | `/private/search` | `orgWorkspacePrivateFileSearchQueryOptions` | ide | 200 `{query, items, files_scanned, truncated}` | 200, 403, 422 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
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
| GET | `/shared/search` | `orgWorkspaceSharedFileSearchQueryOptions` | ide | 200 `{query, items, files_scanned, truncated}` | 200, 403 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/shared/{file_id}` | none | ide | 200 WorkspaceFile | 200, 403, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| PATCH | `/shared/{file_id}` | `renameSharedWorkspaceFile` | ide | 200 WorkspaceFile | 200, 403, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| DELETE | `/shared/{file_id}` | none | ide | 204 | 204, 403, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| GET | `/shared/{file_id}/content` | none | ide | 200 file bytes + `ETag` | 200, 403, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |
| PUT | `/shared/{file_id}/content` | none | ide | 200 content record + `ETag` | 200, 403, 404 | `handlers_files_characterization_test.go` `TestWorkspaceFileRoutesCharacterization` |

### Connections

Base path: `/api/v1/orgs/{org_slug}/workspaces/{ws_id}/connections`. Owner: CRUD, test, reveal: `catalog.Service`; exports: `exports.Service`; the rest: `query.Service`. Authentication: Bearer + org membership; live operations also use `X-Warden-Session`.

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `(base)` | `orgWorkspaceConnectionsQueryOptions` | candidate | 200 Page of Connection | 200, 404 | `handlers_access_test.go` `TestListConnectionsExcludesConnectionsFromEnvironmentReadOnly`; `handlers_connections_characterization_test.go` |
| POST | `(base)` | `createConnection` | internal | 201 ConnectionDetail | 201, 403, 404 | `handlers_access_test.go` `TestEnvironmentVisibilityFromConnectionPermissionDoesNotGrantWrite`; `handlers_connections_characterization_test.go` |
| POST | `/test` | `testConnection` | internal | 200 `{ok, latency_ms, error?, scope_discovery?, scope_discovery_error?}` | 200, 403, 404 | `handlers_connections_characterization_test.go` `TestConnectionRoutesCharacterization` |
| GET | `/{conn_id}` | `connectionDetailQueryOptions` | internal | 200 ConnectionDetail | 200, 404 | `handlers_connection_secrets_test.go` `TestConnectionResponsesReportSecretStateWithoutValues`; `handlers_connections_characterization_test.go` |
| PATCH | `/{conn_id}` | `updateConnection` | internal | 200 or 202 ConnectionDetail; unreadable: 204 or 202 R; 409 `connection_active_sessions` or `connection_changed` | 200, 202, 204, 403, 404, 409, 422 | `handlers_connection_conflicts_test.go` `TestUpdateConnectionRefusesStaleVersion`; `handlers_connections_characterization_test.go` |
| DELETE | `/{conn_id}` | `deleteWorkspaceConnection` | internal | 204 or 202 R | 202, 204, 403, 404 | `handlers_connections_characterization_test.go` `TestConnectionRoutesCharacterization` |
| POST | `/{conn_id}/secrets/{name}/reveal` | `revealConnectionSecret` | internal | 200 `{value}` | 200, 403, 404, 409, 422 | `handlers_connection_secrets_test.go` `TestConnectionSecretsNeverLeak` |
| POST | `/{conn_id}/connect` | `connectToConnection` | ide | 200 `{session_id, reused}` | 200, 403, 404, 409, 422, 500 | `handlers_connections_characterization_test.go` `TestConnectionRoutesCharacterization`; `handlers_exports_characterization_test.go` |
| DELETE | `/{conn_id}/session` | `disconnectFromConnection` | ide | 204 | 204, 400, 404 | `handlers_connections_test.go` `TestDisconnectFromDatabase_CanReconnectAfterDisconnect`; `handlers_query_characterization_test.go` |
| POST | `/{conn_id}/session/cancel` | `cancelConnectionStatement` | ide | 204 | 204, 400 | `handlers_connections_test.go` `TestCancelDatabaseStatement_KeepsIdleSession` |
| POST | `/{conn_id}/query` | `runConnectionQuery` | ide | 200 ResultSet + `transaction`; cursor fields when paged | 200, 400, 403, 404, 410, 422, 499 | `handlers_connections_test.go` `TestCancelDatabaseStatement_KeepsIdleSession`; `handlers_query_characterization_test.go` |
| POST | `/{conn_id}/query-cursors` | none | ide | 200 cursor page | 200, 403, 404, 410, 422 | `handlers_connections_test.go` `TestQueryCursorCloseAndRouteIsolation`; `handlers_query_characterization_test.go` |
| POST | `/{conn_id}/query-cursors/{query_cursor_id}/fetch` | `fetchConnectionCursorPage` | ide | 200 cursor page | 200, 403, 404, 410, 499 | `handlers_connections_test.go` `TestExecuteQueryReturnsCursorForPagedDQL`; `handlers_query_characterization_test.go` |
| DELETE | `/{conn_id}/query-cursors/{query_cursor_id}` | `closeConnectionQueryCursor` | ide | 204 | 204, 404 | `handlers_connections_test.go` `TestQueryCursorCloseAndRouteIsolation`; `handlers_query_characterization_test.go` |
| GET | `/{conn_id}/transaction` | `getConnectionTransactionStatus` | ide | 200 TransactionStatus | 200, 403, 404, 410 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| POST | `/{conn_id}/transaction/mode` | `setConnectionTransactionMode` | ide | 200 TransactionStatus | 200, 400, 403, 404, 409, 410, 422 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization`; `handlers_schema_characterization_test.go` |
| POST | `/{conn_id}/transaction/commit` | `commitConnectionTransaction` | ide | 200 TransactionStatus | 200, 403, 404, 410, 499 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| POST | `/{conn_id}/transaction/rollback` | `rollbackConnectionTransaction` | ide | 200 TransactionStatus | 200, 403, 404, 409, 410, 499 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| GET | `/{conn_id}/history` | `orgConnectionQueryHistoryQueryOptions` (no caller) | ide | 200 Page of QueryHistoryEntry | 200, 403, 404 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| POST | `/{conn_id}/history` | `recordQueryHistoryEntry` | ide | 201 QueryHistoryEntry | 201, 403, 404, 422 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization`; `handlers_schema_characterization_test.go` |
| DELETE | `/{conn_id}/history` | `clearQueryHistoryForConnection` | ide | 204 | 204, 403, 404 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| DELETE | `/{conn_id}/history/{history_id}` | `deleteQueryHistoryEntry` | ide | 204 | 204, 403, 404 | `handlers_query_characterization_test.go` `TestQueryRoutesCharacterization` |
| POST | `/{conn_id}/completion` | `completeConnectionSQL` | ide | 200 completion result | 200, 400, 403, 404 | `handlers_completion_test.go` `TestCompleteConnectionSQLIgnoresSessionFromAnotherConnection`; `handlers_schema_characterization_test.go` |
| POST | `/{conn_id}/exports` | `createExport` | ide | 201 JobRecord | 201, 403, 404, 501 | `handlers_exports_characterization_test.go` `TestExportRoutesCharacterization` |
| POST | `/{conn_id}/exports/download` | `downloadExport` | ide | 200 `text/csv` stream | 200, 403, 404, 501 | `handlers_exports_characterization_test.go` `TestExportRoutesCharacterization` |
| GET | `/{conn_id}/schema/completion-index` | `getConnectionCompletionIndex` | ide | 200 completion index | 200, 403, 404 | `handlers_completion_index_test.go` `TestCompletionIndexIgnoresForeignSession`; `handlers_schema_characterization_test.go` |
| GET | `/{conn_id}/schema/tree` | `schemaTreeQueryOptions` | ide | 200 navigator grammar + `editor?`, `statements?` | 200, 403, 404, 501 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| GET | `/{conn_id}/schema/nodes` | `schemaNodesQueryOptions` | ide | 200 NavigatorListing | 200, 400, 403, 404, 409, 410 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| POST | `/{conn_id}/schema/refresh` | `refreshSchemaNodes` | ide | 200 `{items}` | 200, 403, 404, 409, 410 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| POST | `/{conn_id}/schema/objects` | `orgConnectionObjectQueryOptions`, `orgConnectionObjectsQueryOptions` | ide | 200 `{objects}` | 200, 403, 404, 409, 410 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| GET | `/{conn_id}/schema/object/definition` | `orgConnectionObjectDefinitionQueryOptions` | ide | 200 `{descriptor}` | 200, 403, 404, 409, 410 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| GET | `/{conn_id}/schema/relationships` | `orgConnectionRelationshipsQueryOptions` | ide | 200 `{graph}` | 200, 403, 404, 409, 410 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| POST | `/{conn_id}/schema/mutations` | `applyConnectionSchemaEdit` | ide | 200 `{applied, schema, transaction, listings?}` | 200, 400, 403, 404, 410, 422 | `handlers_schema_characterization_test.go` `TestSchemaRoutesCharacterization` |
| POST | `/{conn_id}/schema/statements` | `orgConnectionGenerateStatementQueryOptions` | ide | 200 `{sql}` | 200, 400, 403, 404, 410, 422 | `handlers_schema_characterization_test.go` `TestSchemaStatementGenerationAllowedCharacterization` |

### Environment connections

Base path: `/api/v1/orgs/{org_slug}/workspaces/{ws_id}/environments/{env_id}/connections`. Owner: `catalog.Service`. Authentication: Bearer + org membership.

These three routes use the same handlers as the workspace form above, but create and test authorize on the environment. See [Aliases](#aliases).

| Method | Path | SPA client function | Class | Success | Recorded | Test |
|---|---|---|---|---|---|---|
| GET | `(base)` | none | alias | 200 Page of Connection | 200, 404 | `handlers_access_test.go` `TestListConnectionsExcludesConnectionsFromEnvironmentReadOnly`; `handlers_connections_characterization_test.go` |
| POST | `(base)` | none | alias | 201 ConnectionDetail | 201, 400, 403, 404, 422 | `handlers_access_test.go` `TestEnvScopedCreateRoleUsesEnvironmentRoutes`; `handlers_connections_characterization_test.go` |
| POST | `/test` | none | alias | 200 `{ok, latency_ms, error?, scope_discovery?, scope_discovery_error?}` | 200, 403, 404, 422 | `handlers_access_test.go` `TestEnvScopedCreateRoleUsesEnvironmentRoutes`; `handlers_connections_characterization_test.go` |

## Aliases

The maintainer approved the removals marked below on 2026-12-22:

> yes please. delete duplicate urls given that web is not using it.

SQLW-265 removed them after moving their tests to the remaining routes.

| Alias | Same as | State |
|---|---|---|
| `GET /api/v1/me` | `GET /api/v1/account` | Removed |
| 31 environment-form routes for one connection | Workspace form | Removed |
| Environment-form `GET /connections` | Workspace form with `?environment_id=` | Stays: one difference, see below |
| Environment-form `POST /connections` and `POST /connections/test` | Workspace form | Stays: authorization differs |

**Routes for one connection.** The removed environment form added one check: the connection had to be in that environment, otherwise 404. The workspace form does not need the environment id. Permissions are the same in both forms: a role bound to an environment still grants access to the connections in it (`TestEnvScopedRoleGrantsConnectionListAndConnect`).

**Collection routes.** For create and test, the environment form authorizes `conn:create` on the environment and the workspace form authorizes it on the workspace (`authorizeCreate` in `internal/catalog/connections.go`). Environment-scoped roles can include `conn:create`. An account that holds it only on an environment can create a connection only through the environment form, so removing it would take that ability away. A test with `connection_id` through the environment form also requires the stored connection to be in that environment. `TestEnvScopedCreateRoleUsesEnvironmentRoutes` covers both. For the list, an environment outside the workspace returns 404 in the environment form and an empty page in the workspace form.

SQLW-23 proposes one route shape for connection runtime routes. The removal leaves the workspace form for the 31 routes under one connection. SQLW-23 itself is still open.

Not an alias: `POST .../query-cursors` overlaps with `POST .../query` when `use_cursor` is true. The web app uses only the second, but the response bodies differ.

## Differences From The API Contract

Accepted exceptions. The [API contract](sqlwarden-architecture.md#api-contract) describes the rules:

1. `POST .../schema/objects` returns `objects`, not `items`. It is an editor-specific body that answers a requested set of refs.
2. Job events page by cursor with `after_id` and `next_after_id`, not by `page`.

SQLW-263 and SQLW-291 removed the other differences. This adds no support promise.

## Contract Pilot

These are examples for tracing and tooling. Neither is publicly supported.

- **List operation:** `GET /api/v1/orgs/{org_slug}/workspaces`. It uses the standard page envelope, the web app calls it, and tests cover it.
- **Multi-status operation:** `DELETE /api/v1/orgs/{org_slug}/workspaces/{ws_id}`. It returns an empty 204, or 202 with a body when session revocation is pending. Tests record both, plus 403 and 404. Its class stays internal.

## Unknowns And Gaps

- **No consumer in the repository:** 33 routes, not counting `alias` routes, have no caller and no client function. `…` is the workspace path `/orgs/{org_slug}/workspaces/{ws_id}`:
  - `POST /auth/register`
  - `POST /auth/refresh`
  - `GET /account`
  - `GET /account/tokens`
  - `POST /account/tokens`
  - `DELETE /account/tokens/{token_id}`
  - `GET /account/sessions`
  - `DELETE /account/sessions`
  - `DELETE /account/sessions/{session_id}`
  - `GET /engines`
  - `GET /instance/accounts/{account_id}/sessions`
  - `DELETE /instance/accounts/{account_id}/sessions`
  - `DELETE /instance/accounts/{account_id}/sessions/{session_id}`
  - `POST /instance/encryption/rotate`
  - `GET /orgs/{org_slug}/mcp-settings`
  - `PATCH /orgs/{org_slug}/mcp-settings`
  - `GET /orgs/{org_slug}/tokens`
  - `DELETE /orgs/{org_slug}/tokens/{token_id}`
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
- **Success statuses without an HTTP test:** 202 for organization role update and workspace role update; 204 for `DELETE /instance/accounts/{account_id}/sessions/{session_id}`.
- `GET /*` has no test in `internal/web`.

## How This Was Checked

Revision `55c6969b`. SQLW-265 updated the route list and repeated step 4 for the connection routes after the alias removal. SQLW-291 updated the rows of the five changed `PATCH` routes from their tests.

1. `TestRouteClassificationMatchesServer` compares the methods, paths, and classes with the routes that each build registers, on every Go test run. The rest of this list was a manual check.
2. Middleware and handlers come from `internal/web/testdata/route_inventory.golden`, which `TestArchitectureRouteInventory` compares with the router.
3. Success bodies come from the handlers in `internal/web/handlers_*.go`.
4. Recorded statuses come from a scratch copy with a temporary middleware that logged the method, route pattern, status, and top-level body keys while the `internal/web` tests ran. The middleware is not part of the repository.
5. Consumers come from a search of `frontend/src`, `cmd`, `deploy`, `scripts`, and `.github`, excluding tests.
