# Regression Test Inventory (SQLW-259)

Revision `55c6969b`, measured 2026-12-22. The tables below are the proposal as measured on that revision; the measurement itself changed no files. The maintainer delegated implementation decisions on 2026-12-22, and the orchestrating agent selected the batches. Finished work is listed under [Results](#results).

## Findings

1. **Most slow Go suites are slow because of setup, not because of duplicate assertions.** `files`, `services`, `jobs`, `audit` and `app` run the full SQLite migration chain for each fixture (about 1 s each). `internal/database` copies a migrated template instead.
2. **The 16 `*_characterization_test.go` files in `internal/web` never call `t.Parallel()` and build a new fixture for each case.** Their leaf cases add up to 65 s, one after another, in a package that takes 107 s.
3. **One pair is an exact duplicate:** `TestSQLStoreContract` and `TestCoreWriterContract` have identical bodies.
4. **Legacy DSN conversion is live code.** It runs at every `serve` start and in `rotate-keys`. Its `internal/credentials` tests take less than 0.02 s together. Keep them.
5. **A test with "legacy" in its name covers current behavior.** See row C2.
6. **Migration 47 has no test with existing rows on PostgreSQL.** Its SQLite test does not seed five of the tables it deletes from.

## Measurements

Machine: 16 CPUs, 7.8 GB RAM, no swap, Go 1.26.12, Bun 1.3.10, Docker 29.10.1. Four other agents shared it. All runs below except the first two held the shared lock, and timing started after the lock was acquired. Light work by other agents was still possible.

| Run | Wall | Load before | Result |
|---|---|---|---|
| Compile all Go tests, `go test -run '^$' ./...` | 34.2 s | 2.19 | pass; **may be affected by contention** |
| Full Go, first run | 150.6 s | 11.46 | 6,204 pass; **contended** (overlapped SQLW-258 and an OOM kill), do not use as baseline |
| **Full Go, under lock** | **119.8 s** | 2.11 | 6,204 pass, 0 fail, 0 skip |
| Enterprise: `go test -tags enterprise -count=1 ./ee/... ./cmd/... ./internal/architecture ./internal/edition` | 4.5 s | 8.22 | 70 pass, 0 skip; one run |

Test counts include subtests.

| Repeated group | Runs (s) | Median | Load before each run | Pass per run |
|---|---|---|---|---|
| Migration and credentials: `database credentials app keyrotation engines/neon engines/supabase` | 31.2, 33.4, 29.8 | **31.2 s** | 4.07, 3.18, 3.41 | 729 |
| `internal/web` | 106.8, 104.8, 110.9 | **106.8 s** | 2.91, 3.10, 3.25 | 2,060 |
| Services: `files services jobs audit execution catalog rbac orgs query exportjob` | 54.4, 47.6, 45.5 | **47.6 s** | 2.32, 2.09, 2.76 | 1,176 |
| Full Vitest, `bun run test` | 27.0, 27.5, 26.5 | **27.0 s** | 1.53, 3.55, 9.33 | 1,714 in 212 files |

Go commands were `go test -count=1 -json <packages>`, default tags, no `-race`. CI uses `-race`, so CI times differ.

**Median package times in those groups:** web 105.6, services 46.7, files 43.6, jobs 38.2, database 30.4, app 21.4, execution 20.7, audit 17.2 s. Packages run in parallel, so these do not add up to wall time.

**Slowest Vitest files (summed test time, median):** `-instance-settings-routes` 10.4, `DatabasePanel` 6.0, `HistoryPanel` 5.8, `-organization-runtime-settings` 5.8, `-auth-routes` 4.7, `ConnectionDialog` 4.4 s.

**Setup:** module download 0.06 s, `go build ./...` 3.0 s, `bun install --frozen-lockfile` 1.2 s, all with warm caches. Container images were already present, so image pulls were not measured. Container start is inside the package times.

**Engines:** PostgreSQL, MySQL, MariaDB, TiDB, CockroachDB, YugabyteDB and SQL Server containers were available. Oracle integration tests need `-tags integration` and **were not run**.

SQLW-146 has no comments or measurements to reuse. These are the first.

## Old Inputs Compared With Data Integrity

| Path | Reachable from | Class |
|---|---|---|
| Migrations 41, 46, 47 on existing rows | `MigrateUp` on any older database | **Integrity: keep** |
| `Rotator.ConvertLegacy`, `splitLegacy`, `NormalizeLegacyDSN` | `internal/app/build.go` on `serve`; `rotate-keys` | **Integrity: keep** |
| `needs_reentry` and 409 `connection_needs_reentry` | Any row that could not be converted | **Integrity: keep** |
| IDE store v0 to v1 `migrate` | Browser state in IndexedDB | **Integrity for the user's tabs: unknown, keep** |
| Personal-space routes, `POST /orgs/{slug}/members`, `schema_lazy_threshold` | Nothing; already removed | Obsolete: only absence tests remain |
| Workspaces with owner type `user` in legacy-row listing | Nothing creates them | Obsolete fixture |
| Error bodies without the envelope | No current handler (SQLW-258) | Obsolete input; decision open |

## Review Table: T2A, Obsolete Behavior And Migrations

Times are medians. "0" means below 10 ms.

| # | Test | Behavior and unique assertions | Caller or migration | Replacement | Decision |
|---|---|---|---|---|---|
| A1 | `internal/database/migration_connection_structured_secrets_test.go` `TestMigration46SQLite…` (1.21 s) | Table rebuild keeps dependents; `conn:reveal_secret` only for builtin Owner and Administrator; no foreign key violations; down migration | Migration 46, SQLite | None | **keep** |
| A2 | `…_structured_secrets_postgres_test.go` `TestMigration46Postgres…` (0.43 s) | Same permission seeding with separate SQL; binding survives | Migration 46, PostgreSQL | None. A1 runs different SQL | **keep** |
| A3 | `migration_remove_personal_spaces_test.go` `TestMigration47SQLite…` (1.22 s) | Deletes only personal-space rows in 17 tables; org rows survive | Migration 47, SQLite | None | **keep**; see Gaps |
| A4 | `migrations_schema_sync_test.go` `TestMigrateUpFromVersion40…` (0.95 s) | `schema_sync` jobs deleted, other jobs kept, column dropped | Migrations 41 and later | Same assertions, starting from `migrateSQLiteToVersion(40)` | **rewrite**: it fakes version 40 with hand-written DDL that later schema changes can break |
| A5 | `db_test.go` `TestMigrateUpAddsQueryCursorPageSizeAfterVersion29` (1.78 s) | Existing settings row gets the default page size | Migration 30 | Same assertion, starting from `migrateSQLiteToVersion(29)` | **rewrite**, same reason |
| A6 | `db_test.go` `TestMigrateUp` (1.46 s) | Empty to latest on both stores | All migrations | None | **keep** |
| A7 | `internal/credentials/rotation_test.go`, all 11 tests (0) | Per-engine split, TLS mode lift, idempotence, guarded skip, concurrent change, store failure, previous key | `ConvertLegacy`, `Rotator.Run` | None | **keep** |
| A8 | `internal/credentials/legacy_v095_corpus_test.go` (0) | Only record of the strings the v0.9.5 form could store | `splitLegacy` through `ParseDSN` | Engine `connection_spec_test.go` files cover other forms | **keep** |
| A9 | `legacy_split_test.go`; `neon` and `supabase` `legacy_dsn_test.go` (0) | Database defaults to the user name; unsafe path refused | `NormalizeLegacyDSN` per driver | Partial overlap for neon only | **keep** |
| A10 | `internal/app/startup_test.go`, 5 tests (0 to 1.15 s) | Startup never blocks; warns by id; no DSN in logs; outdated schema refused | `Build` | None | **keep** |
| A11 | `connection_secrets_test.go` `TestSplitLegacyConnectionIsAtomic`, `TestCredentialsRotatorWithDatabaseStore`, `TestEmptyLegacyColumnsAreNotLegacy` | Real rollback and guard on both stores | `ConvertLegacy` | A7 uses a fake store | **keep** |
| A12 | `connection_secrets_test.go` `TestListLegacyConnectionIDsIncludesPersonalSpaces` (0.12 s) | Lists every legacy id | `ListLegacyConnectionIDs` | Same test with two org workspaces | **rewrite**: drop the owner type `user` fixture |
| A13 | `DB.CountLegacyConnections` and its uses in `TestConnectionStructuredFieldsAndLegacyCount`, `TestEmptyLegacyColumnsAreNotLegacy`, `TestUpdateConnectionLeavesLegacyColumnsUntouched` | Counts legacy rows | **No production caller** | `len(ListLegacyConnectionIDs)` in the same tests | **rewrite** the calls, then remove the helper. Keep the tests |
| A14 | `internal/web/handlers_me_removal_test.go` `TestPersonalSpaceRoutesAreGone` (0.68 s) | `/me/workspaces` gives 404 | Removed routes | `TestArchitectureRouteInventory` golden has no such route | **retire** |
| A15 | `handlers_orgs_test.go` `TestAddOrgMemberLegacyRouteIsNotAvailable` (0.73 s) | `POST /members` gives 405 | Removed route | Same golden: only `GET` on that path | **retire** |
| A16 | `handlers_instance_test.go` `TestInstanceSettingsOmitSchemaLazyThreshold` (0.66 s) | Field absent; an unknown field does not cause a 500 | Removed setting | A4 for the column. Move the unknown-field check to `TestUpdateInstanceSettingsValidatesFields` | **merge** |
| A17 | `internal/rbac/workspace_test.go` "personal workspace" case; `TestLoadConnectionCredentialsScoping` "nil org workspace" case | Workspaces not owned by the org are refused | Access checks | None | **keep**: isolation check |
| A18 | `handlers_connections_test.go` `TestConnectionNeedingReentryIsFlaggedRefusedAndRecoveredByEdit`; `internal/catalog` `TestUpdateWithParamsClearsLegacyColumns…` | 409 code and recovery over HTTP; name-only edit keeps legacy columns | Live | Each has unique assertions | **keep** |

### Wire aliases (from SQLW-258)

The maintainer approved these route removals on SQLW-258. SQLW-265 does them after the tests move.

| # | Test | Decision |
|---|---|---|
| W1 | `TestMeStillServedAfterPersonalSpaceRemoval` (0.67 s) | **retire** together with `GET /me` |
| W2 | `/me` used as a convenient URL: `TestAccountAndEngineRoutesCharacterization`, `TestMissingOrMalformedCredentialsCharacterization`, `middleware_v1_test.go`, `internal/app/profile_e2e_test.go` | **rewrite** to `/account`. Never delete |
| W3 | Environment-form tests of the 31 per-connection routes | **rewrite** to the workspace form. 23 of the 34 workspace-form connection routes have no direct HTTP test today |
| W4 | Environment-form tests of the 3 collection routes | **keep**: authorization differs |
| W5 | Start-cursor (`POST …/query-cursors`) tests | **unknown**, keep |
| W6 | `frontend/src/lib/api/client.test.ts` "supports legacy field errors and string errors" | **retire** with the reader in `parseAPIErrorPayload`, **only if approved**; route approval does not cover it. Keep "uses the fallback for an unknown payload" |

## Review Table: T2B, Supported Go

| # | Test | Behavior and unique assertions | Replacement | Decision |
|---|---|---|---|---|
| B1 | `internal/audit/store_test.go` `TestSQLStoreContract` (7.39 s) and `core_test.go` `TestCoreWriterContract` (8.28 s) | Same body: `CoreWriter` over `SQLStore` through `audittest.Run`. No unique assertion | Either one | **retire one**; keep `TestCoreWriterContract` |
| B2 | Fixtures: `files` `newServiceFixture`, `services` `newTestDeps`, `jobs` `newTestStore`, `audit` `newAuditDB` | Setup only. 125 top-level tests in these packages | Copy a migrated SQLite template, as `internal/database` `newTestDB` does | **rewrite** setup; keep every test. `app` tests exercise `Build` itself, so leave them |
| B3 | `runAccessCharacterization` and the 16 characterization files (65 s of cases) | Route, status and error code matrix | Same cases, run in parallel | **rewrite** the runner. Do not share a fixture between cases that write. PostgreSQL allows 200 connections, so check the limit |
| B4 | `handlers_policy_test.go`: `TestUpdateBuiltinRoleForbidden`, `TestUpdateRoleNotFoundReturns404`, `TestDeleteBuiltinRoleForbidden`, `TestDeleteRoleNotFoundReturns404` (0.71 to 0.74 s each) | Status only | `TestOrgRoleRoutesCharacterization`: update role and delete role, "builtin role" and "unknown role". Also checks the error code | **retire** |
| B5 | `handlers_workspace_policy_test.go`: `TestGetWorkspaceRoleNotFound`, `TestUpdateBuiltinWorkspaceRoleForbidden`, `TestDeleteBuiltinWorkspaceRoleForbidden` (0.67 to 0.73 s) | Status only | `TestWorkspaceRoleRoutesCharacterization`, matching cases | **retire** |
| B6 | Same file: `TestGetWorkspaceRoleCrossWorkspaceIsolation`, and the `Update` and `Delete` versions (0.66 to 0.73 s) | Role from a **sibling workspace in the same org** gives 404 on a real database | The characterization case uses another org. The service test covers siblings with a fake store | **merge**: add a sibling-role case to the characterization first |
| B7 | Same file: `TestCreate…`, `TestUpdate…` and `TestDeleteWorkspaceRoleByWsMemberForbidden` | Caller holds the builtin Workspace Member **role** | The characterization `wsMember` is a member without that role binding | **keep** |
| B8 | `handlers_instance_test.go`: `TestListInstanceAdminsRequiresInstanceAdmin`, `TestListInstanceAdminsRequiresAuth`, `TestUpdateInstanceSettingsRequiresInstanceAdmin`, `TestListOrganizationsRequiresInstanceAdmin`, `TestInstanceAccountsRequireInstanceAdmin`, `TestAddInstanceAdminRequiresInstanceAdmin`, `TestAddInstanceAdminUnknownEmail`, `TestAddInstanceAdminValidation`, `TestRemoveInstanceAdminInvalidID` (0.68 to 0.74 s) | Status only | `TestInstanceRoutesCharacterization`, matching routes and cases | **retire** |
| B9 | `handlers_instance_test.go` `TestRemoveLastInstanceAdminBlocked` (0.69 s) | 422 | `TestInstanceLastAdminRemovalCharacterization` also checks the code | **retire** |
| B10 | `internal/web/keyrotation_test.go` `TestRotateEncryptionKeysEndpointRequiresAuth`, `…ForbidsNonAdmin` (0.05, 0.07 s) | Status only | "rotate encryption keys" cases in `TestInstanceRoutesCharacterization` | **retire** |
| B11 | `keyrotation_test.go` `TestRotateEncryptionKeys`, `…TLSConfig`, `…SSHConfig`, `…SMTPPassword`, `…ReturnsReport` (0.05 to 0.07 s) | All stages on a real store; `server_name`, `insecure_skip_host_key`; report fields | Partial only | **keep** |
| B12 | `internal/services/rbac_test.go` `TestRBACBuiltinRoleIsImmutable` (1.27 s), `TestRBACDeleteRoleInUseIsRefused` (1.31 s) | Refusal through a real store | `internal/rbac` `TestBuiltinRolesAreImmutable`, `TestDeleteRoleInUseIsRefused`, plus real-database HTTP cases in B4's replacement and `TestDeleteRoleWithBindingsReturnsConflict` | **retire** |
| B13 | Other `internal/services/rbac_test.go` tests | Idempotent grants, expiry, last owner, workspace binding on real SQL | None complete | **keep** |
| B14 | `TestDeleteRoleWithBindingsReturnsConflict`, `TestDeleteWorkspaceRoleWithBindingsReturnsConflict`, `TestUpdateRoleDuplicateNameReturns422` | `binding_count` detail, binding survives, `name` field error | Not in the characterization | **keep** |
| B15 | `internal/rbac` `TestDenyMatrix`, `TestWorkspaceDenyMatrix` (0) | Exact permission per method | HTTP cases check wiring, not each permission | **keep both layers** |
| B16 | `handlers_workspace_files_test.go` and `internal/files` tests with similar names | HTTP: status, removed member, disk path. Service: typed errors, storage | Different assertions in each pair read | **keep** |
| B17 | `internal/execution` `TestLocalRuntimeContractMySQL` (15.0 s), `…Postgres` (2.94 s) | Real cancellation and transactions | None | **keep** |
| B18 | `handlers_connection_secrets_test.go` `TestRevealPersonalSpaceConnectionSecret` (0.66 s) | Reveal through the workspace form, `no-store` header | None | **keep and rename**: it uses an org workspace |
| B19 | `internal/files` `TestDeleteEmitsAuditAndFailsOpen` (3.18 s), `TestDuplicateCopiesCurrentContentIntoIndependentFile` (3.12 s) | Audit failure does not block delete; copies are independent | None | **keep**; B2 reduces the cost |

## Review Table: T2C, Supported UI

Paths are under `frontend/src`.

| # | Test | Behavior and unique assertions | Replacement | Decision |
|---|---|---|---|---|
| C1 | `components/ide/ConnectionSelector.test.tsx` "selects a filtered connection and closes the picker" (0.96 s) | Wrapper passes `onSelect` | `ConnectionCombobox.test.tsx` covers filtering and closing | **merge**: keep an `onSelect` check without the search steps |
| C2 | `components/ide/completion/render.test.ts` "falls back to parsing the legacy detail string for columns" | Parses `schema.table \| type` | None. **This is the live format:** `core.ColumnDefinition` produces it, and the server's `completion.Suggestion` has no `qualifier` or `data_type` | **keep**; the name and the comment in `render.ts` are misleading |
| C3 | Same file: "formats a column context as …" and "formats a table context as its schema" | Structured fields | None. `components/ide/completion/resolve.ts` builds them in the browser from the completion index | **keep** |
| C4 | `components/ide/ConnectionCombobox.test.tsx` "exposes the ALL_CONNECTIONS sentinel" | Constant equals `'all'` | "pins an All connections option" and the `HistoryPanel` filter tests | **retire** |
| C5 | `lib/api/runtime-settings-form.test.ts` "never serializes a schema snapshot freshness override" | A removed field is absent | "diffs every field independently in a single patch" compares the exact object | **retire** |
| C6 | `routes/-instance-settings-routes.test.tsx` (20 tests, 10.4 s): "surfaces field validation errors for the query cursor page size" | That field shows its server error | "…for the new operational settings" shows the same mechanism on other fields | **merge** into one multi-section case that keeps this field |
| C7 | Same file, remaining tests, including both SQLite toggles and three SMTP password cases | Different fields and payloads | None | **keep** |
| C8 | `routes/-organization-runtime-settings.test.tsx` and `lib/api/runtime-settings-form.test.ts` | Route wiring; patch logic | Different layers | **keep**, except C5 |
| C9 | Inline `Connection` objects in 8 test files: `connections.test.tsx` route, `useConnectionActions`, `useEditConnectionForm`, `ideDeepLink`, `ConnectionCombobox`, `useIdeStore`, `ConnectionSelector`, `useToolbarQueryAction` | Setup only | A `connectionFixture` in `test/fixtures.ts` | **rewrite** setup |
| C10 | `components/ide/ideLayout.test.ts` "migrateToLayout" | Builds one group from v0 tabs | Called by the `migrate` option in `useIdeStore.ts` | **unknown**, keep |
| C11 | Redirect tests for `/administration/configuration` and organization `settings/runtime` | Old bookmarks still work | Both routes still exist | **unknown**, keep |
| C12 | `HistoryPanel`, `FavoritesPanel`, `DatabasePanel`, `useConnectionForm`, `useEditConnectionForm` tests | Similar names, different components and payloads | Compared by title only | **unknown**, keep |

## Shared Fixtures

- `migrateSQLiteToVersion`, `closeTestMigrator`: defined in the migration 46 SQLite test file. The migration 47 test and the PostgreSQL 46 test use them. Move them before touching that file.
- `insertConnectionSecretTestConnection`, `setLegacyColumn` (`internal/database`): used across the legacy and credential tests.
- `setLegacyColumn` (`internal/web/keyrotation_test.go`): a separate helper with the same name.
- `newAccessCharacterizationFixture`, `runAccessCharacterization`: defined in the orgs file and used by the policy, instance, invitation, team, membership, workspace, settings and gap characterization files, and `handlers_principal_order_test.go`.
- `wsJoinAs`: defined in `handlers_workspace_policy_test.go` and also used by the workspace files and connection secrets tests.
- `engineFixtures`: used only in `rotation_test.go`.
- `frontend/src/test/fixtures.ts`: referenced by 16 files.

## Coverage Gaps

1. Migration 47 on PostgreSQL has no test with existing rows.
2. The migration 47 SQLite test does not seed `schema_snapshot_objects`, `schema_snapshot_relationships`, `schema_objects`, `schema_relationships` or `workspace_teams`.
3. The migration 46 PostgreSQL test does not check dependents such as query history and favorites.
4. I found no test that runs `MigrateUp` twice on PostgreSQL and checks that the second run changes nothing. SQLW-265 requires this check.
5. The IDE store's `migrate` callback has no direct test; only its helper does.

## Proposed Batches

Each batch can be approved separately. Before removing a test, SQLW-265, SQLW-266 or SQLW-267 must show that the retained test fails when the behavior is broken.

| Batch | Rows | Ticket | Effect | Risk |
|---|---|---|---|---|
| 1. Exact duplicate and setup cost | B1, B2 | SQLW-266 | Largest saving in the services group; removes no unique assertion | Low |
| 2. Characterization runner | B3 | SQLW-266 | Largest possible saving in `internal/web`; removes nothing | Medium: parallel database use |
| 3. Duplicate HTTP and service tests | B4, B5, B6, B8, B9, B10, B12 | SQLW-266 | Less to maintain; little wall time, because the web tests in it already run in parallel | Low to medium |
| 4. Obsolete checks and fixtures | A4, A5, A12 to A16 | SQLW-265 | Removes 0.x leftovers. Add gap tests 1 and 2 first | Low |
| 5. Frontend | C1, C4, C5, C6, C9 | SQLW-267 | Small saving, less repeated setup | Low |

W1 to W3 follow the SQLW-258 approval. W6 changes which error bodies the client accepts, so it needs its own decision. Recommendation: remove the reader and its test, and keep the fallback for unknown payloads. All `keep` and `unknown` rows stay.

### Batch 1 result (SQLW-266)

- **B1:** `TestSQLStoreContract` is removed. Each of its five subtests has the same name and body under `TestCoreWriterContract`. Four temporary breaks in `CoreWriter` and `SQLStore` (dropped field, overwritten identity, repeated identity, skipped validation) each failed the matching retained subtest.
- **B2:** the four fixtures use `databasetest.NewSQLite`, which copies a template that each test binary migrates once. No other test was removed.

Three-run medians for the services group, same machine and command, under the shared lock:

| | Inventory | Before, re-measured | After |
|---|---|---|---|
| Wall | 47.6 s | 52.4 s | **18.3 s** |
| `services` | 46.7 s | 51.4 s | 4.2 s |
| `files` | 43.6 s | 47.8 s | 5.3 s |
| `jobs` | 38.2 s | 41.1 s | 4.9 s |
| `audit` | 17.2 s | 19.2 s | 1.7 s |
| `execution` (not changed) | 20.7 s | 21.6 s | 17.3 s |
| Passed, skipped | 1,176, 0 | 1,176, 0 | 1,170, 0 |

`execution` now sets the wall time. The six fewer passes are `TestSQLStoreContract` and its subtests.

### Batch 2 and 3 results (SQLW-266)

- **B3:** the characterization tests run in parallel. Cases run in parallel only where each case builds its own application and database. Suites that share one fixture between the cases of a route run the routes in parallel and keep the cases in order. All 2,034 test names stayed the same.
- **PostgreSQL limit:** each test database pool is capped at one connection, and Go runs at most `GOMAXPROCS` tests at a time. The sampled peak was 12 client connections on 16 CPUs; the container allows 200.
- **B6:** the workspace role characterization now has a "role of a sibling workspace" case for get, update and delete. The old "role of another workspace" case is renamed "role of a workspace in another org", which is what it checks. It does not detect a missing workspace check; the new case does.
- **B4, B5, B6, B8, B9, B10:** 22 tests are removed. For each one, a temporary break in production code failed both the removed test and its named replacement.
- **B12 is not removed.** `TestRBACBuiltinRoleIsImmutable` and `TestRBACDeleteRoleInUseIsRefused` are the only tests that refuse these role changes on a SQLite metadata store. With a break that affects SQLite only, no other test in `web`, `services`, `rbac`, `access` or `database` failed.

Three-run medians for `go test -count=1 -json ./internal/web`, under the shared lock:

| | Inventory | Before batch 2, re-measured | After batch 2 | After batch 3 |
|---|---|---|---|---|
| Wall | 106.8 s | 103.6 s | 65.7 s | **64.5 s** |
| Passed, skipped | 2,060, 0 | 2,034, 0 | 2,034, 0 | 2,015, 0 |

SQLW-265 made the change from 2,060 to 2,034.

## Not Verified

- No saving was measured, because no test was changed.
- No replacement was proved by breaking the production code. The mappings come from reading both tests.
- Oracle integration tests, `-race`, and the full suite with `-tags enterprise` were not run.
- The review covers the listed candidates, not all tests. Anything not listed counts as `unknown`, so keep it.

## Results

### SQLW-265: batch 4, W1 to W3, and W6

| Rows | Before | After | What still covers the behavior |
|---|---|---|---|
| Gaps 1, 2 | Migration 47 tested on SQLite only, five tables not seeded | `TestMigration47RemovesPersonalSpacesAndKeepsOrgWorkspaces` on both stores, 22 tables, checks which row survives | Same test |
| Gap 4 | No repeated `MigrateUp` check | `assertMigrateUpChangesNothing` compares the schema and every row, on an empty and on a seeded database, on both stores | `TestMigrateUp` and the migration 47 test |
| A4, A5 | Faked version 40 and 29 with hand-written DDL | Start from a database migrated to that version | Same tests, same assertions |
| A12, A13 | Owner type `user` fixture; `CountLegacyConnections` used only by tests | Two org workspaces; helper removed | `TestListLegacyConnectionIDsSpansWorkspaces` and the two other legacy tests |
| A14, A15 | One HTTP test for each removed route | Removed | `TestArchitectureRouteInventory` |
| A16 | Absence test for `schema_lazy_threshold` | Removed | A4 for the column; `TestUpdateInstanceSettingsValidatesFields` for unknown fields |
| W1, W2 | `/me` tests | W1 removed with the route; W2 uses `/account` | Same tests on `/account` |
| W3 | 11 of 34 workspace-form connection routes had a direct HTTP test | 34 of 34. Four characterization rows for get, update, connect and delete became identical to the workspace rows and were removed | The moved tests, plus `TestEnvScopedCreateRoleUsesEnvironmentRoutes` for the environment routes that stay |
| W6 | `parseAPIErrorPayload` read bodies without the envelope | Such bodies use the fallback message | "uses the fallback for an unknown payload" |

Three-run medians: migration and credential packages 31.2 s before and 30.6 s after; `internal/web` 106.8 s before and 104.3 s after. These differences are within the variation between runs. The full Go suite went from 6,204 to 6,179 passing tests, and Vitest from 1,714 to 1,716.

Gaps 3 and 5 are still open. `TestAddOrgMemberEndpointRemoved` and `TestListOrgMemberCandidatesEndpointRemoved` are the same kind of test as A15, but they were not in a selected row, so they stay.
