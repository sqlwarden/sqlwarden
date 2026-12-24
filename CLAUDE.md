# CLAUDE.md

This file gives AI coding agents working guidance for this repository. For architecture details, read `docs/sqlwarden-architecture.md`. For the meaning of words, read `docs/glossary.md`.

## Hard Rules

- Use CodeGraph (`codegraph_*`) before grep/read for structural code questions: symbol lookup, call graph, impact, architecture, or flow tracing.
- Use grep/read only for literal text search, docs, or files already identified.
- Never commit unless the user explicitly asks.
- Do not revert user changes unless explicitly requested.
- Per-engine behavior must use the abstraction+implementation pattern: define a capability interface and implement it per engine, so adding a new database means writing one implementation, not editing a shared `switch`/conditional. Never inline engine-specific logic (SQL shape, quoting, dialect quirks, schema introspection) into shared components or handlers. Examples: backend `internal/engine` engine interfaces (`Driver`, `SchemaInspector`) and per-engine inspectors; frontend `SqlDialect` (`sqlDialect.ts`) and the object-detail `DriverHooks` renderer registry. Provide a sensible default (e.g. a base class) only as an override point, not as a place to branch on engine name.
- Keep `frontend/src/routeTree.gen.ts` generated; do not hand-edit it.
- Use Conventional Commits when committing.
- Start every ticket you write with a "Real-world example" section when one applies: a short story in plain language of who does what, what goes wrong or is missing today, and what changes after the work. A reader who does not know the code must understand from it why the ticket matters. Say how likely the case is, and do not invent impact. Put code names and technical detail after it. If no user-visible scenario exists, such as for an internal refactor, say so in one sentence and name who benefits.
- Every exported Go identifier needs a doc comment that starts with its name and states its contract (behavior, errors, side effects, ownership or concurrency), not just the name in other words. For a method that satisfies an interface, `Name implements [pkg.Interface].` is enough unless it adds behavior. `make lint/go` and `internal/architecture` enforce this.
- A Go function body has at most 80 lines (comments excluded) and 50 statements, tests included. Split a longer one by responsibility. Use `//nolint:funlen // reason` on the function only when a split would make the code harder to follow, such as a declarative test table.
- Use the words in `docs/glossary.md` in the UI, docs, comments, and tests: for example "database session", not "live session". When you introduce a term, add it there in the same change. Do not rename identifiers, API fields, or stored names to match it.
- Write code comments only for context that lives in the code itself (non-obvious rationale, invariants, gotchas a future reader needs). Never write comments that narrate the change, the conversation, or the decision history — a maintainer reading the file has none of that context. If a comment only makes sense to someone who saw the original request or PR discussion, omit it or let the code speak for itself.

## Current Architecture Summary

SQLWarden is a Go API plus embedded React SPA.

- `cmd/sqlwarden` is a thin server entrypoint with `serve`, `migrate`, and `rotate-keys` subcommands.
- `internal/app` is the composition root. It builds the database, migrations, keyring, enforcer, and stores, and runs the selected process kinds (`all`, `api`, `jobs`) as `jobs`, `settings`, and `http` kinds. Only `cmd/*` imports it.
- `internal/config` loads and validates configuration.
- `internal/web` is transport only: routes, authentication and path-id middleware (`authenticateV1`, `requireAccount`, `orgScope`, `workspacePath`/`environmentPath`/`connectionPath`), handlers, and static frontend serving. Handlers decode, call services, map errors, and encode; every service method authorizes. Production web code never imports `internal/database`, `internal/platform/encrypt`, `internal/connection`, `internal/engine`, `internal/schema`, or `internal/query/completion`; direct `.db` use in web is ratcheted at 0. Web imports are an allow-list, and `bundle_test.go` pins the fields web receives; all are enforced by `internal/architecture`.
- `internal/services` composes the service graph: `services.Build(services.Deps)` returns `*Services` (authorization services plus the `settings.Sender`, `identity.Authentication`, and `catalog.ConnectErrorRedactor` ports, the only thing web receives) and `*Infra` (job store and registry, settings appliers, navigator, live mailer; held by `internal/app` only). `internal/app` supplies the deps.
- `internal/platform/invalidate` is the cache-invalidation port (`Invalidator`, in-process `Memory` bus). Caches publish on a topic and subscribe with a TTL ceiling; Postgres and Redis transports are future work.
- `internal/jobs` also owns the `Supervisor` (job runner lifecycle), `Scheduler` (recurring enqueues such as the file reap), and unique per-process worker ids. `internal/settings.Watcher` applies instance setting changes in every serving process.
- `internal/settings`, `internal/orgs`, `internal/rbac`, `internal/identity`, `internal/keyrotation`, `internal/catalog`, `internal/query`, `internal/files`, `internal/exports`, and `internal/jobs` are authorization services. Exported `Service` methods take `context.Context` and `access.Principal`, with reasoned exemptions in `internal/architecture/authz_contract_test.go`. The auth chain sets `Principal.InstanceAdmin` per request. `rotate-keys` authorizes through `keyrotation.OperatorPrincipal()`.
- `internal/database` stores SQLWarden metadata through Bun against SQLite/PostgreSQL.
- `internal/access` owns the RBAC enforcer and `Requirer` (`Org`, `Workspace`, `WorkspaceMember`, `Connection`, `ConnectionMember`, `ResolveConnection`, `OrgPermission`, and the resolve-free `Authorize`, `Can`, and `EffectivePermissions`), the `DenialRecorder` port, shared `ErrForbidden`/`ErrNotFound`, and the `CredentialJob` principal kind.
- `internal/execution` owns database sessions behind the `Runtime` interfaces; handlers never touch `internal/connection`, which is internal to execution (and `internal/credentials`). `internal/execution/resultstream` formats the rows behind `Runtime.Stream` and authorizes nothing.
- `internal/credentials` owns connection secret values behind the `Provider`, `Writer`, `Sealer`, and `RevealPolicy` ports; `EncryptedColumnProvider` is the only built-in provider and `credentialstest` is its contract suite. Nothing else reads secret values; editions wrap the provider through `edition.CredentialDecorator`.
- `internal/catalog` owns connections (validation against the engine `ConnectionSpec`, secret writes, reveal), workspaces, environments, and workspace members and teams.
- `internal/query` owns authorized connect/disconnect, classified execution and per-class permissions, cursors, transactions, session list/revoke, schema navigation, DDL, statements, completion, history, and favorites. `internal/query/completion` is its connectionless completion coordinator: it depends only on `internal/engine` packages, and engines never import it.
- `internal/exports` owns export requests, bounded downloads, and background export jobs; `internal/jobs.Service` owns user job list/get/events/cancel routes.
- `internal/engine` contains external data-system integrations and capabilities; each engine is a package in `internal/engine/engines`.
- `internal/files` takes an `access.Principal` and authorizes workspace file operations; `internal/files/filestore` implements content storage.
- `internal/architecture` enforces context-plus-Principal service contracts, the `internal/web` import deny-list and allow-list, the web bundle and dependency field allow-lists, a ratchet of 0 on any `.db` use in production `internal/web` code and its subpackages, no `slog.Default()` in production code, no import of `internal/web` or its subpackages outside that tree except from `internal/app`, an import allow-list for each `internal/web` subpackage, no `internal/assert` or `*test` support packages in production code, no module imports in the shared leaf packages (`pagination`, `password`, `revocation`, `token`, `validator`), `Can` only through the `Requirer`, access errors mapped only by `sharedServiceError`, and principal-first handler order.
- `deploy/experimental/helm` is an experimental, unpublished Helm chart (modes `all` and `split`; split requires PostgreSQL).
- `frontend/` is the React app using TanStack Router, TanStack Query, Tailwind CSS, shadcn/ui, Base UI, CodeMirror, Zustand, IndexedDB, Y.js, and BroadcastChannel.

Future Wails desktop work should reuse `internal/web`; do not put reusable web logic in `cmd/sqlwarden`.

## Source Of Truth

Use this order when information conflicts:

1. Code, migrations, and tests.
2. `docs/sqlwarden-architecture.md`.
3. `CLAUDE.md`.
4. README and older archived docs.

`docs/superpowers/**` may exist locally for reference, but it is not the committed architecture source of truth.

## Common Commands

```bash
make test
make test/enterprise
make test/cover
make audit
make lint/go
make vuln/go
make tidy
make build
make run
make run/live
make frontend/install
make frontend/build
make frontend/format
make frontend/format/check
make frontend/lint
make frontend/typecheck
make frontend/test
make frontend/dev
```

Focused commands:

```bash
go test ./internal/web -run TestName -v
go test ./internal/access -run TestName -v
go test ./internal/database -run TestName -v
cd frontend && bun run test
cd frontend && bun run build
cd frontend && bun run format:check
cd frontend && bun run lint
cd frontend && bun run typecheck
```

Migration commands:

```bash
make migrations/new name=migration_name
make migrations/up
make migrations/down
make migrations/goto version=5
```

## Configuration

Configuration uses spf13/viper through `internal/config`.

- Supports config file, environment variables, and CLI flags.
- Default SQLite application database path is `~/.sqlwarden/sqlwarden.db`.
- Default file storage path is `~/.sqlwarden/files`.
- `profile` (`server` or `desktop`) selects product behavior through `internal/profile`. Shared code reads profile capabilities and never branches on the profile name.
- The desktop profile requires SQLite and derives the default DB path from `desktop.app_dir`.
- `server.trusted_proxies` lists the proxy networks whose `X-Forwarded-For` hops are trusted when the client IP is resolved.
- Desktop setup seeds a local org and normal RBAC policies. It is not an authz bypass.
- PostgreSQL TLS modes are `disable`, `prefer`, `require`, `verify-ca`, and `verify-full`; only `prefer` keeps a plaintext fallback, and legacy `allow` maps to `prefer`.

## Backend Conventions

- Keep `cmd/sqlwarden` thin.
- Put reusable HTTP behavior in `internal/web`.
- Before adding or moving a Go package, follow "Repository Layout" in `docs/sqlwarden-architecture.md` and update its "Go Packages" list; a move can silently change which architecture rules cover the package.
- Authorize in the service method (via `access.Requirer` and the policy evaluator), never in route middleware or handlers. Route middleware only authenticates, enters the org (`orgScope`), and parses path ids.
- Handlers must not read the application database, keyring, or engines; add a service method and, if handlers encode its types, a type alias in the service package.
- Use `internal/web/request` for JSON decoding and `internal/web/response` for JSON responses.
- Errors must use the standard envelope:

```json
{
  "error": {
    "code": "validation_failed",
    "message": "Name is required.",
    "field_errors": {
      "name": "Name is required."
    }
  }
}
```

- UI-facing paginated lists use `{ "items": [], "page": 1, "page_size": 25, "total": 0 }`.
- Non-paginated list responses should still avoid top-level arrays.
- A `PATCH` that updates a record returns 200 with the record as saved, in the shape a read returns, through `writeUpdated`. A caller who may update but not read it gets an empty 204. Add each new `PATCH` route to `recordUpdates` in `internal/web/handlers_updates_test.go`.
- Keep API JSON lower snake_case.
- When you add, change, or remove a route, update its row and class in `docs/api-support.md`. `TestRouteClassificationMatchesServer` in `cmd/sqlwarden` fails otherwise.
- Add robust logs for new backend behavior where useful. Use request-aware `logDebug`, `logInfo`, and `logWarn` helpers in `internal/web` for HTTP/domain events so logs carry request/resource correlation. Log high-signal lifecycle events, denied/degraded paths, unsupported capabilities, cache decisions, and background worker outcomes. Do not log request bodies, authorization headers, DSNs, SQL text, bind parameters, raw query strings, or row values.

## RBAC Invariants

- Org membership is the first access gate for org-owned resources.
- RBAC cannot grant org access to accounts outside `org_members`.
- Builtin roles are immutable.
- Role bindings are idempotent.
- Role scope validation must happen before custom role creation.
- Permission catalog API is the backend source of truth for permission labels, descriptions, role scope maps, and resource applicability.
- Org owner-level policy grants such as `org:delete` and `org:transfer_ownership` require the actor to already hold the privileged permission. So does making a member an owner, and adding one of them to a custom role or removing it. Only these two are protected; any other permission can be granted by a holder of `policy:modify`.
- Only the builtin `Owner` role can give `org:delete` and `org:transfer_ownership` to someone new (`access.OwnerLevelPermissions`, marked `owner_only` in the catalog). No custom role can gain one. A custom role that has one from an earlier version keeps working, but it cannot be assigned, and nobody can be added to a team that has it. Removing the permission, revoking its role bindings, and deleting the role stay possible. No migration removes the permission.
- Taking one of these two permissions from someone else also requires the actor to hold it: org member removal, team member removal, team delete, a member role change, and a policy revoke. Every change that gives or takes one of them decides in the write transaction under `lockOrgOwners` (`internal/database/owner_permissions.go`), also when a check before it passed. A new way to give or take such access must use `requirePrivileged` there. Take that lock before any other row, and never write a role row twice in one transaction (PostgreSQL then needs the organization row last, which deadlocks).
- Discovery queries must defensively ignore invalid role/resource scope combinations.
- Discovery/list queries honor binding expiry, the principal Ceiling, and edition policy decorators so lists match the open path.
- A connection is listable when the principal holds `conn:read` or any runtime permission (`conn:execute`, `conn:dql`, `conn:dml`, `conn:ddl`); `access.ListableConnectionPermissions` is the single set used by discovery SQL and the restricting recheck. `conn:update`, `conn:delete`, and `conn:reveal_secret` alone do not list; the catalog marks them `requires: [conn:read]` and role authoring only warns.
- Role bindings with an `expires_at` at or before the current time grant nothing. Expiry is evaluated at check time, not when the policy is cached.
- A connection or query service method that makes several permission checks starts with `access.BeginOperation(ctx)` so the checks share loaded facts. Never keep that context after the operation, pass it to a job, or use it after changing roles, bindings, or memberships.
- Services authorize through the composed `access.PolicyEvaluator`. Edition policy decorators may deny but never grant.
- `PolicyEvaluator.Prefetch` only loads facts for a list; every resource is still decided by `Can`. Never add a batch method that returns decisions, because an embedded core evaluator would answer it past the decorator.
- Org outsiders, non-account subjects, and credentials bound to another org get `ErrNotFound` (404); org members without the permission get `ErrForbidden` (403).
- The `Requirer` intersects RBAC with the principal's `Ceiling` and `OrgBinding` and records every denial (except through `Can`) to its `DenialRecorder`, which writes `access.denied` audit events. Use `Authorize` to refuse an operation; use `Can` only to branch.

## Editions

- Enterprise code lives in `ee/` behind the `enterprise` build tag. Community code never imports `ee/`; only `cmd/sqlwarden/edition_ee.go` may.
- Enterprise behavior enters through `internal/edition` module contributions (decorators, routes under `/ee`, jobs, `ee_*` migrations), not through edition checks in shared code.
- The license key comes from the `license` setting. The community build rejects it.
- Frontend enterprise UI registers through the `@edition` registry and `EditionGate`; never branch on the edition name in shared UI.

## Resource Invariants

- Use helpers such as `InsertWorkspace`, `InsertEnvironment`, and `InsertConnection`; do not raw-insert resources that need hierarchy rows.
- Resource creation must populate `resource_hierarchy`.
- Delete paths must invalidate ancestry cache when relevant.
- Workspace creation must seed workspace builtin roles/policies.
- Environment and connection role bindings must verify the target resource belongs to the requested workspace.
- Access removals (org member removal and org delete, team member removal and team delete, member role demotion, workspace member and team removal, workspace delete, connection delete, forced connection update, connection `open` to `restricted`, role permission removal, org and workspace policy revocation) revoke affected database sessions through `revocation.Revoke` after the change commits. Drop the cached access before the call: closing a session can take a while, and the account must not reconnect on the old access in that time. When revocation is still pending, the route answers `202` with `{"session_revocation":{"status":"pending"}}` instead of an empty 204. An update keeps the record in its body and answers 202 instead of 200.
- The last org owner and last instance administrator are guarded inside the write transaction under a per-driver `WriteLock` (`internal/database/driver_locks.go`); role updates compare the expected permission set under the role row lock and report `access.ErrRoleChanged` (409) on a concurrent change.
- Legacy single-DSN connection rows are converted at every `serve` start and never block it. A row that cannot be converted keeps its legacy columns, is exposed as `needs_reentry`, and fails resolve with `credentials.ErrNeedsReentry` (409 `connection_needs_reentry`) until an update supplies `params`.
- `connection.Manager.mu` is held for map work only, never during a connect, a close, a hook, or a wait for a session. One slow database must not stop other users.
- A connection update that changes the target (params, TLS/SSH configuration, or any connection secret) while database sessions are open is refused with `ErrActiveSessions` unless `force` is set; reuse this Force gate for any other edit that invalidates sessions.
- A connection update with `expected_version` is refused with `ErrConnectionChanged` when the connection or its secrets changed since that version was read; `force` never bypasses it. Every web app save of a connection sends the version its form was filled from.
- Connection create and update write the row, structured settings, and secrets in one metadata transaction (update under the connection row lock, applied only if the row and secrets still match what the update was planned on). Secret writes join it through `credentials.TransactionalWriter`; do not add connection writes outside these transactions.

## Sign-In And Session Notes

- `POST /api/setup` is self-sealing.
- Multi-user setup creates the first account, instance administrator, and first organization.
- Desktop setup seeds a local organization and normal owner policy.
- Sign-in sessions and organization access sessions are database-backed when session revocation is enabled.
- Refresh tokens are stored in DB and rotated.

## Frontend Conventions

- Use shadcn/ui and Base UI primitives.
- Use Tailwind and CSS variables from `frontend/src/styles.css`; avoid ad-hoc color tokens.
- Treat Prettier as the sole formatting authority. Do not hand-format around it or add ESLint formatting rules; run `make frontend/format` after frontend edits.
- Keep ESLint at zero warnings. Do not add blanket rule suppressions; use a narrow suppression with an adjacent rationale only when a framework API makes the rule inapplicable.
- Keep the frontend type-safe under `tsc --noEmit`. Prefer explicit domain types and type-only imports over `any`, unchecked assertions, or duplicated response shapes.
- Centralize API calls/query options in `frontend/src/lib/api`.
- Define shared query keys in `frontend/src/lib/api/query-keys.ts` and keep domain query options in `frontend/src/lib/api/queries`; do not construct competing cache keys in components.
- Let API helper/query functions unwrap response envelopes so UI components remain simple.
- Use backend permission catalog data for permission labels/descriptions/scope maps.
- Use Sonner for user-visible mutation/error toasts where needed.
- Avoid adding future-plan/development artifact text into the UI.
- Keep trivial helpers local when they have one caller. Before adding a helper, search for an existing implementation; move repeated or correctness-critical behavior into a domain-appropriate module with focused tests rather than a catch-all utilities file.
- Keep route and presentation components focused on composition. Extract stateful workflows and reusable domain behavior into named hooks/modules, and colocate focused Vitest tests with them.
- Add database-specific IDE behavior through `frontend/src/components/ide/engines` and its registries. Every supported engine is registered at build time; do not add runtime engine-name conditionals or silent fallback implementations in shared UI code.

## IDE Notes

Current IDE uses:

- CodeMirror 6 for editing.
- Zustand for IDE state.
- IndexedDB for local persistence.
- Y.js and BroadcastChannel for same-browser cross-window sync.
- Backend workspace file APIs for saved files.
- Request cancellation for foreground query cancellation.
- Statement-level cancel: a cancel (request abort or the owner-only `session/cancel` route) stops only the running statement and keeps the session and its transaction. Engines opt in through `cancel.StatementCanceler`; an engine without it discards the session, answers at once, and closes the session in the background. The editor asks first when `cancel_discards_changes` is set.

Saved files should be treated differently from console scratch state. Browser-local IDE state is acceptable for temporary console/tab layout behavior unless a backend persistence feature is explicitly requested.

## Testing Expectations

Add or update tests with every behavior change.

Backend:

- Handler/middleware/API tests: `internal/web/*_test.go`.
- RBAC tests: `internal/access/*_test.go`.
- DB behavior tests: `internal/database/*_test.go`.
- File service/storage tests: `internal/files/*_test.go`, `internal/files/filestore/*_test.go`.

Frontend:

- Add Vitest coverage for complex state, parsing, and utility behavior.
- Run `make frontend/format/check`, `make frontend/lint`, and `make frontend/typecheck` after frontend changes.
- Run `make frontend/test` after frontend logic changes.
- Run `cd frontend && bun run build` when API types, routes, dependencies, or build-sensitive code change.

Operational note: database tests may require Docker/testcontainers.

## Go Upgrade Checklist

When changing Go version:

- Update `go.mod`.
- Update GitHub Actions `actions/setup-go` pins.
- Update Docker builder image tag.
- Run `go mod tidy`.
- Run `make audit`.
- Run a local Docker build if release images are affected.
