# SQLWarden Architecture

Updated: 2026-12-23

SQLWarden is a self-hosted database access platform and SQL editor. The current repository contains a Go backend, embedded React SPA, custom RBAC engine, database session manager, and workspace file storage foundation. Future product direction includes Wails desktop packaging, SSO/SCIM, stronger audit/compliance features, connector agents, and broader file/storage backends.

This document is the committed architecture source of truth for the repository. When it conflicts with code, migrations, or tests, code wins. The words it uses, such as database session, role binding, and engine, are defined in the [glossary](glossary.md).

## Current Product Shape

Implemented today:

- One Go server binary in `cmd/sqlwarden`.
- HTTP application package in `internal/web`, reusable by future entrypoints such as Wails desktop.
- REST API under `/api/v1`.
- Embedded React SPA served from `assets/static`.
- First-run setup through `POST /api/setup`.
- Local username/password auth, JWT access tokens, refresh tokens, database-backed sign-in sessions, and organization access session revocation.
- Instance administrator layer above organizations.
- Organization, workspace, environment, connection, team, role, policy, and account models.
- Product profiles (`server`, `desktop`) in `internal/profile`.
- Identity chain and principal model in `internal/identity`, with reason-coded authentication failures.
- Audit core in `internal/audit` that records setup and sign-in events.
- Custom additive RBAC enforcer in `internal/access`.
- Effective permissions API and permissions catalog API for frontend capability gating.
- Workspace direct/team membership model and `workspace_members` role binding subject.
- Database sessions through `internal/execution`.
- Foreground query cancellation through request cancellation; a cancel stops only the running statement and keeps the session and its transaction.
- Database engines for PostgreSQL, MySQL, SQLite, SQL Server, Oracle, MariaDB, TiDB, CockroachDB, YugabyteDB, Neon, and Supabase.
- Server-side SQLite target connection gating through database-backed instance settings for local-file and in-memory sources.
- Workspace file metadata/content APIs for private and shared files.
- Filesystem-backed file content storage under `~/.sqlwarden/files` by default.
- Workspace file content retention reaper.
- Database-backed background job framework for durable one-off and scheduled work.
- User-facing job event timeline for progress updates on background jobs.
- Structured connection storage with per-secret encryption, explicit secret reveal, and a `rotate-keys` command for connection secret and file encryption key rotation.
- Database engine registry and capability abstractions for schema inspection, query classification, parsing, rewriting, completion, and cursor-backed result paging.
- Schema introspection abstraction, cache, and API.
- React 19 frontend with TanStack Router, TanStack Query, Tailwind CSS 4, shadcn/ui, Base UI primitives, CodeMirror 6, Zustand, IndexedDB, Y.js, and BroadcastChannel.
- Editor workspace tabs, split layouts, explorer, file and console tabs, schema filtering, object details and diagrams, query execution and explain plans, transactions, results, history, favorites, editor theme preferences, and same-browser cross-window sync.
- Organization invitation creation, delivery, inspection, revocation, and acceptance.
- Config through spf13/viper with config file, environment variables, and CLI flags.
- SQLite application database by default at `~/.sqlwarden/sqlwarden.db`; PostgreSQL application database support exists.

Explicitly future or incomplete:

- Wails desktop binary.
- SSO, SCIM, and enterprise identity lifecycle.
- Multi-backend desktop/server selector UX.
- Connector agent and WebSocket routing for databases behind firewalls.
- Background query runs and query-run observability.
- Full audit log product surface and SIEM forwarding.
- Deny rules.
- Cross-process cache invalidation transports (PostgreSQL LISTEN/NOTIFY, Redis; SQLW-164).
- Shared-file collaborative editing through WebSockets.
- File uploads, revision browsing UX, S3-compatible file storage, and storage migration tooling.
- PWA service worker setup.

## Repository Layout

```text
sqlwarden/
├── assets/
│   ├── migrations_postgres/          # embedded PostgreSQL migrations
│   ├── migrations_sqlite/            # embedded SQLite migrations
│   └── static/                       # embedded frontend build output
├── cmd/
│   └── sqlwarden/                    # thin server entrypoint
├── deploy/
│   └── experimental/helm/            # experimental Helm chart (not published, no CI)
├── docs/
│   └── sqlwarden-architecture.md     # canonical committed architecture doc
├── ee/                               # enterprise edition (enterprise build tag only)
├── frontend/
│   ├── components.json               # shadcn/ui registry config
│   ├── bun.lock
│   ├── vite.config.ts
│   └── src/
│       ├── main.tsx
│       ├── routeTree.gen.ts          # generated by TanStack Router
│       ├── styles.css
│       ├── routes/
│       ├── components/
│       └── lib/
└── internal/                         # Go packages, see "Go Packages" below
```

`cmd/sqlwarden` should remain thin. Reusable HTTP behavior belongs in `internal/web`, except for the MCP transport in `internal/mcp`. Only `internal/app` imports that transport and supplies its handler to `internal/web`.

`internal/app` is the composition root. Only `cmd/*` imports it.

Before you add a package:

- Name its one responsibility and its owner, and add a line to [Go Packages](#go-packages). Put it below the owner when only that owner uses it, for example `files/filestore` or `web/response`.
- Add a top-level package only for a responsibility that no existing package has. State which packages it must not import and add that rule, with a rejected sample, to `internal/architecture`.
- `pagination`, `password`, `revocation`, `token`, and `validator` are shared by several domains and stay top-level because they import nothing from this module. A package that needs a domain type does not belong in this group.
- Many rules use the first directory below `internal/`. Moving a package into another tree can therefore change which rules cover it. [package-hierarchy-review.md](package-hierarchy-review.md) records the moves that were rejected and why.

### Go Packages

This is the only list of the Go packages in this repository. Add, rename, or remove a line in the same change as the package. The package comment holds the details.

A "Capability" is something an engine can support. Engines implement most of them; [Query Execution And Database Sessions](#query-execution-and-database-sessions) explains how. "Test support" packages sit beside their owner and end in `test`; `internal/assert` is the one general exception. Production code must not import them.

| Package | Purpose |
| --- | --- |
| `assets` | Embeds the application database migrations, email templates, and web app build into the binary. |
| `cmd/sqlwarden` | Server entrypoint with the `serve`, `migrate`, and `rotate-keys` commands. |
| `deploy/experimental/helm` | Tests that check the Helm chart against `internal/config`. |
| `ee` | Enterprise edition, compiled only with the `enterprise` build tag. |
| `ee/assets` | Embeds the enterprise migrations. |
| `internal/access` | Permissions, builtin roles, the RBAC enforcer, and the `Requirer` that services authorize with. |
| `internal/access/accesstest` | Test support: assertions for service authorization tests. |
| `internal/app` | Composition root: builds the process and runs its process kinds. Only `cmd/*` imports it. |
| `internal/architecture` | Tests that check package boundaries, contracts, and this list. No production code. |
| `internal/assert` | Test support: general assertions. |
| `internal/audit` | Audit events, their store, and the denial recorder. |
| `internal/audit/audittest` | Test support: the contract every audit writer must satisfy. |
| `internal/catalog` | Service for connections, workspaces, environments, and workspace members. |
| `internal/config` | Loads and validates the bootstrap configuration of a process. |
| `internal/connection` | Database sessions, cursors, and SSH tunnels. Internal to `execution`. |
| `internal/credentials` | Owns connection secret values: provider ports and the encrypted-column provider. |
| `internal/credentials/credentialstest` | Test support: the contract every credential provider must satisfy. |
| `internal/database` | Opens and migrates the application database, and holds its models and queries. |
| `internal/database/databasetest` | Test support: migrated application databases for tests in other packages. |
| `internal/edition` | Extension points through which an edition adds modules. |
| `internal/edition/community` | The Community edition. |
| `internal/edition/editiontest` | Test support: the contract every edition must satisfy. |
| `internal/engine` | The engine registry, the `Driver` interface, and capability discovery. |
| `internal/engine/cancel` | Capability: stop one running statement and keep the database session. |
| `internal/engine/classifier` | Capability: classify SQL as DQL, DML, DDL, or unknown for authorization. |
| `internal/engine/completion` | Capability: SQL completion requests, results, and vocabulary. |
| `internal/engine/completion/core` | Completion logic shared by all dialects. |
| `internal/engine/completion/core/completiontest` | Test support: completion scenarios for a dialect. |
| `internal/engine/completion/core/mssql` | SQL Server completion. |
| `internal/engine/completion/core/mysql` | MySQL completion. |
| `internal/engine/completion/core/oracle` | Oracle completion. |
| `internal/engine/completion/core/postgres` | PostgreSQL completion. |
| `internal/engine/completion/core/sqlite` | SQLite completion. |
| `internal/engine/connectionspectest` | Test support: the contract every `ConnectionSpec` must satisfy. |
| `internal/engine/cursor` | Capability: read a query result page by page. |
| `internal/engine/ddl` | Capability: structured schema changes made outside the SQL editor. |
| `internal/engine/engines/cockroachdb` | CockroachDB engine, built on the PostgreSQL engine. |
| `internal/engine/engines/mariadb` | MariaDB engine, built on the MySQL engine. |
| `internal/engine/engines/mysql` | MySQL engine. |
| `internal/engine/engines/neon` | Neon engine, built on the PostgreSQL engine. |
| `internal/engine/engines/oracle` | Oracle engine. |
| `internal/engine/engines/postgres` | PostgreSQL engine. |
| `internal/engine/engines/sqlite` | SQLite engine for target databases. |
| `internal/engine/engines/sqlserver` | SQL Server engine. |
| `internal/engine/engines/supabase` | Supabase engine, built on the PostgreSQL engine. |
| `internal/engine/engines/tidb` | TiDB engine, built on the MySQL engine. |
| `internal/engine/engines/yugabyte` | YugabyteDB engine, built on the PostgreSQL engine. |
| `internal/engine/enginetest` | Test support: the contracts every registered engine must satisfy. |
| `internal/engine/errcode` | Capability: read a safe error code from a target database error. |
| `internal/engine/explain` | Capability: wrap a statement in the EXPLAIN form of a dialect. |
| `internal/engine/metadata` | Capability: navigator grammar, listings, and object detail of a target database. |
| `internal/engine/metadata/build` | Builds table detail and foreign keys from catalog rows. |
| `internal/engine/metadata/metadatatest` | Test support: completion views filled with test metadata. |
| `internal/engine/parser` | Capability: parse SQL into statements and an opaque syntax tree. |
| `internal/engine/result` | The result set types that every engine returns and the API encodes. |
| `internal/engine/rewriter` | Capability: rewrite a statement, for example for paging. No engine implements it yet. |
| `internal/engine/safety` | Capability: find statements that need confirmation, such as `DELETE` without `WHERE`. |
| `internal/engine/statement` | Capability: generate SQL templates for an object. |
| `internal/engine/transaction` | Capability: manual commit mode and savepoints. |
| `internal/execution` | The `Runtime` contract for database sessions, and its in-process implementation. |
| `internal/execution/executiontest` | Test support: the contract every `Runtime` must satisfy. |
| `internal/execution/resultstream` | Writes query results as CSV for `Runtime.Stream`. No authorization. |
| `internal/exports` | Service for export requests, downloads, and background export jobs. |
| `internal/files` | Service for workspace files. |
| `internal/files/filestore` | Stores file content on the filesystem. |
| `internal/identity` | Service for accounts, sign-in, first-run setup, and instance administration; builds the principal. |
| `internal/jobs` | Job queue, runner, scheduler, and the service for a user's own jobs. |
| `internal/keyrotation` | Service that re-encrypts stored secrets and files with the primary key. |
| `internal/mcp` | Stateless Streamable HTTP transport for MCP. It authenticates, decodes, calls services and encodes results. |
| `internal/orgs` | Service for organizations, members, teams, and invitations. |
| `internal/pagination` | The page type of list responses. |
| `internal/password` | Hashes and checks account passwords. |
| `internal/platform/encrypt` | Encrypts and decrypts stored values with the keyring. |
| `internal/platform/invalidate` | Tells caches that data changed. |
| `internal/platform/observability` | Configures logging. |
| `internal/platform/smtp` | Sends email from templates. |
| `internal/platform/version` | Build and release version. |
| `internal/profile` | Defines a product profile: the choices that differ between server and desktop. |
| `internal/profile/desktop` | The single-user desktop profile. |
| `internal/profile/server` | The multi-user server profile. |
| `internal/query` | Service for work on a connected database: statements, cursors, transactions, schema, completion, history, and favorites. |
| `internal/query/completion` | Coordinates completion without a database session; loads missing metadata through a port. |
| `internal/rbac` | Service for roles, role bindings, and the permission catalog. |
| `internal/revocation` | Closes database sessions that an access change no longer allows. |
| `internal/schema` | The navigator: caches and stores the metadata of target databases. |
| `internal/schema/schematest` | Test support: runs the navigator directly on an engine. |
| `internal/services` | Builds all services from their stores and ports. |
| `internal/settings` | Service for instance, organization, and workspace settings, and the target policy. |
| `internal/token` | Signs access tokens (JWT) and generates refresh tokens. |
| `internal/validator` | Collects field errors of API input. |
| `internal/web` | HTTP server: routes, middleware, and handlers. |
| `internal/web/clientip` | Finds the client IP address behind trusted proxies. |
| `internal/web/request` | Decodes JSON requests. |
| `internal/web/response` | Encodes JSON responses, pages, and the error envelope. |

## Process Kinds And Runtime

`process_kinds` (`PROCESS_KINDS`) selects the runtime responsibilities of a process: `all` (default), `api`, `jobs`, or a combination. `internal/app` builds one `ProcessKind` per responsibility; each has `Start`, `Ready`, and `Close`. A serving process runs these kinds:

- `jobs` (processes that select `all` or `jobs`): starts a `jobs.Supervisor` with the worker configuration derived from instance settings, then a `jobs.Scheduler`.
- `settings` (every serving process): runs the `settings.Watcher`, which applies instance setting changes to the process (mailer, query tracing, log level, access logs, and the supervisor configuration when the process runs jobs). Every applier runs on each change and their errors are joined, so one rejected setting does not hold back the others.
- `http`: the listener. A `jobs`-only process serves only the health endpoints (`/livez`, `/readyz`); the API routes return 404. `/readyz` fails while any started kind is not ready or the application database does not answer a ping. A listen failure stops the process instead of failing readiness.

Start order is jobs, settings, http, so the initial worker configuration is applied before the watcher can apply a later change. Close runs in reverse: HTTP drains, the watcher stops (cancelling the context of any supervisor restart waiting on a job), the scheduler stops, the supervisor stops and cancels in-flight jobs, and only then do the web app, execution runtime, and database close. Each kind's `Close` returns when its context deadline passes, even if a stop it waits for has not finished, so shutdown stays within `shutdown_timeout`. Constructors start nothing.

`jobs.Supervisor` owns the job runner and restarts it when the job worker settings change. Its worker id is unique per process (`<hostname>-<pid>-<random>`), so claim leases from replicas never collide. `jobs.Scheduler` runs recurring enqueues; its one schedule is the file content reap, which enqueues the existing singleton job immediately and then every 15 minutes, so replicas race safely on the database-enforced `singleton_key`. The job registry is built by `Infra.JobRegistry` (core definitions plus edition definitions; a duplicate type fails startup for every kind selection). The `session_revoke` handler lives in `internal/jobs` behind the `SessionRevoker` port.

In a split deployment (`api` and `jobs` processes), `session_revoke` retry jobs run in the jobs process, which holds no database sessions. A successful retry there does not confirm that an action stopped in the API process. Organization MCP restrictions stop matching sessions and openings directly in the serving API runtime after the settings commit. Unconfirmed cleanup is reported as pending.

## Services And Infrastructure

`services.Build(services.Deps)` returns `(*Services, *Infra, error)`:

- `Services` is the bundle handed to `internal/web`: the authorization services (`Settings`, `Identity`, `Catalog`, `Orgs`, `RBAC`, `Query`, `Files`, `Exports`, `Jobs`, `KeyRotation`) and three narrow ports: `settings.Sender` (send mail only), `identity.Authentication` (builds the session authenticator and instance administrator lookup without exposing the auth store), and `catalog.ConnectErrorRedactor` (authorizes the principal against the connection, then removes its resolved secrets from connect failures). It has no unexported fields, so web holds no hidden reference to `Deps`.
- `Infra` holds what `internal/app` needs to run background work and apply instance settings: `JobStore`, `Navigator`, the live `Mailer`, `AccessLogs`, plus `JobRegistry`, `FileReapSchedule`, and `SettingsAppliers`. It does not repeat what `internal/app` built itself: the runtime, the policy evaluator, and the invalidation bus stay there. Only `internal/app` holds it; web never references it. `internal/app` applies the initial instance settings through `Infra.SettingsAppliers` and hands the same appliers to the settings watcher. `web.Dependencies` carries only `AccessLogsEnabled`, a read-only view of the access log switch those appliers set, so a jobs-only process builds no web application.

`internal/architecture/bundle_test.go` pins this shape (see Testing).

## Configuration

Configuration is loaded by `internal/config` using spf13/viper. Supported sources are config file, environment variables, and CLI flags. Defaults are intended to support local development with minimal setup.

Important concepts:

- `profile` (`server` or `desktop`) selects a `profile.Profile` implementation. The profile supplies config defaults, validation, the setup plan, the invitation policy, and the sign-in strategy. Shared code reads these capabilities and never branches on the profile name.
- The desktop profile requires SQLite, derives the default DB path from `desktop.app_dir`, disables invitations, and disables password sign-in.
- `server.trusted_proxies` lists the proxy networks whose `X-Forwarded-For` hops are trusted. `internal/web/clientip` walks the header from the direct peer and stops at the first untrusted address. IPv4-mapped IPv6 addresses and prefixes are unmapped before the check. The same resolution supplies `remote_ip` in request and access logs and the client IP recorded on sign-in sessions and audit events.
- Session revocation can be enabled/disabled for deployments that do not need account session management overhead.
- File storage currently supports local filesystem storage. Config names are designed around active backend plus future backend registry.
- Target SQLite connections are explicitly gated through database-backed instance settings; REST clients cannot rely on the frontend driver list as the security control.

Configuration ownership is split deliberately:

- Bootstrap configuration is deployment-managed and must be available before the application database opens. It covers listeners, profile, trusted proxies, application database connectivity, secrets, TLS, storage topology, desktop topology, and log format.
- Runtime instance settings are typed columns in the singleton `instance_settings` row. They cover product policy, limits, log level, database query tracing, job-runner tuning, and SMTP delivery without restarting.
- Organizations store typed nullable overrides for the small set of policies they may tighten. Effective settings are the instance values plus valid organization overrides.
The current consistency model intentionally performs a database read when an operation resolves policy settings. The `settings.Watcher` in every serving process re-applies instance settings when the `instance_settings` invalidation topic fires and reconciles the singleton row every two seconds, so all replicas converge after an update even if a message is lost. A request uses one immutable resolved value set; background jobs capture policy settings when execution begins. Running jobs finish or cancel through the normal runner shutdown path when worker tuning changes.

If settings reads become measurable load at larger horizontal scale, the settings service is the replacement boundary for a versioned in-process cache. Such a cache must use database notifications or an external pub/sub mechanism for cross-replica invalidation and retain a bounded fallback check. No cache or Redis dependency is part of the current implementation.

Defaults:

- Application database: `~/.sqlwarden/sqlwarden.db`
- File storage: `~/.sqlwarden/files`

A SQLite application database is opened through `sqliteConnector` (`internal/database/sqlite_connector.go`), which sets `foreign_keys` and `busy_timeout` on every connection the pool opens. Do not set connection-scoped pragmas with a statement on the pool: `database/sql` replaces the connection after a cancelled query and at the idle and lifetime limits. Migrations open their own connection with foreign keys off (`sqliteMigrationDSN`), because table rebuilds would otherwise run `ON DELETE` actions. After the migrations, `serve` runs `database.DB.ForeignKeyViolations` and logs one warning with row counts by table; it never repairs rows or stops startup.

## Request Lifecycle

Typical org-scoped request:

```text
HTTP request
  -> chi route
  -> authenticateV1 (identity chain -> principal on the request context)
  -> requireAccount
  -> orgScope (org slug -> org id; the org membership gate)
  -> workspacePath / environmentPath / connectionPath as needed (integer id parsing only)
  -> handler (take the principal, decode input, call service)
  -> service method (authorizes the access.Principal, then validates and acts)
  -> response.JSON / centralized API error helpers
```

`internal/web` is transport only. Route middleware does authentication, `orgScope` org entry, and path id parsing into the request's `pathIDs`; a malformed or non-positive path id is 404. No middleware reads a store or checks a permission. Every service method authorizes its `access.Principal` before validation, storage, or runtime work, so the service is the only authorization boundary. The service graph is built once by `services.Build(services.Deps)` in `internal/services`; web receives only the `Services` bundle (see Services And Infrastructure).

`internal/web` never imports `internal/database`, `internal/platform/encrypt`, `internal/connection`, `internal/engine` (and subpackages), `internal/schema`, or `internal/query/completion`; `internal/architecture` enforces this (see Testing). Service packages expose type aliases for the types handlers encode.

Every authenticated handler takes the request principal before it reads the body, query, or headers; a request that reaches a handler without one gets 401 `authentication_required`. The handlers that take no principal are the unauthenticated endpoints: register, login, refresh, logout, setup, setup status, and invitation lookup and acceptance. Edition capabilities also takes none, because it returns the same data to every caller, but its route requires an account through `requireAccount`.

Handlers decode and validate the request shape before calling the service. A malformed body, query, or path id therefore yields 400, 422, or 404 for any caller whose request reached the handler, including callers the service would deny. Organization membership is still checked first by `orgScope`, so non-members learn nothing across organizations.

## API Contract

### Errors

Error responses use a standard envelope:

```json
{
  "error": {
    "code": "validation_failed",
    "message": "Name is required.",
    "field_errors": {
      "name": "Name is required."
    },
    "errors": [],
    "details": {}
  }
}
```

Fields:

- `code`: machine-readable error code. Clients branch on it or on the status, never on `message`.
- `message`: user-facing summary.
- `reason`: optional machine-readable cause of a rejected credential. Only a 401 `invalid_authentication_token` carries it, for example `token_invalid`, `auth_session_expired`, or `invalid_credentials`. The values come from `identity.CredentialError`.
- `field_errors`: optional map for form fields.
- `errors`: optional non-field validation messages.
- `details`: optional structured metadata.

Common HTTP semantics:

- `400`: malformed JSON or primitive parse errors.
- `401`: unauthenticated or invalid authentication token.
- `403`: authenticated but not permitted. On organization routes only members get 403.
- `404`: missing resource, resource outside requested scope, or an organization the caller is not a member of.
- `409`: state conflict.
- `410`: something the caller held has ended. The code says what: `database_session_unavailable`, `transaction_unavailable`, `query_cursor_unavailable`, or `invitation_expired`.
- `413`: `request_too_large`, for file content or completion SQL over its limit.
- `422`: validation failure.
- `428`: `precondition_required`, when existing file content is updated without `If-Match`.
- `499`: `query_cancelled`, when the statement was cancelled or interrupted, or `query_cancel_unconfirmed`, when the database did not confirm the stop. `details` says what else ended.
- `500`: unexpected server error.
- `501`: `not_supported`, when the database driver lacks the operation.
- `503`: a dependency is unavailable: `settings_unavailable` or `file_storage_unavailable`.

`errorMessage` derives the code from the status through `defaultAPIErrorCode`. When a status has more than one meaning, the handler names the code with `apiError`. `TestErrorMessageStatusesHaveNamedCodes` fails when a handler sends a status that has no named code.

Each service has a domain mapper in `internal/web` for its own sentinels. Every mapper falls through to the shared `serviceError`, which alone maps `access.ErrNotFound` to 404 `not_found`, `access.ErrForbidden` to 403 `not_permitted`, and each service's `ValidationError` to 422 `validation_failed` with its field errors; anything else is 500. Mappers for runtime-backed operations (query execution, schema edits, exports) apply the same shared cases and treat the remainder as an execution failure.

Execution failures for a session that is gone return 410 with a code and message that name the cause: `database_session_unavailable`, `The database session has expired or does not exist.` for an unknown or expired session, and `transaction_unavailable`, `The transaction is no longer available because its database session ended. Reconnect and run it again.` when an open transaction was lost with its session.

### Lists

UI-facing paginated endpoints use:

```json
{
  "items": [],
  "page": 1,
  "page_size": 25,
  "total": 0
}
```

Shared query parameters:

- `page`
- `page_size`
- `sort`
- `order`
- `q`

Resource-specific filters stay as flat query params, for example `driver`, `access_mode`, `role`, `slug`, or `name`.

Small non-paginated list endpoints must still avoid top-level arrays and use the same `items` key, for example workspace file list/recent, query favorites, database sessions, the engine list, connection fields, and file search:

```json
{
  "items": []
}
```

### Single Resources And Actions

Every `PATCH` that updates a record returns 200 with the record as this update saved it, in the shape a read of that record returns. `TestEveryRecordUpdateReturnsTheRecord` lists every `PATCH` route and fails when one returns an empty success or is not listed.

- A connection in a response never contains secret values. It includes the new `version`, which the next update can send as `expected_version`.
- When an update leaves session revocation pending, the response is 202 instead of 200, with the same record as its body. This applies to connections, organization member roles, and roles.
- A caller who may update a record but not read it gets an empty 204, or 202 with only `session_revocation`. This occurs for a team or member role without `org:read`, and for a connection without `conn:read`. Permission to update a workspace or environment also makes it visible, so those updates return the record.
- Changing the account password is an action without a record and returns an empty 204.
- A removal returns an empty 204, or 202 with `session_revocation` when session revocation is pending.
- After a 202 from such an update or removal, the web app adds "Some database sessions are still open. SQLWarden is ending them." to its message. API functions send these requests with `sendRecordUpdate` or `sendRemoval`, and the page confirms them with `toastAccessChange`. `route-paths.test.ts` fails when a call to a route that can answer this way skips one of them. Other 202 answers, such as a started background export, do not show this notice.

Job events page by cursor (`after_id`, `next_after_id`) because clients follow them as they are appended. `POST .../schema/objects` returns `objects`, an editor-specific body for a requested set of refs, not a list.

Many current create/update/get endpoints still return the raw resource directly. This is accepted current state but should be cleaned up incrementally if the API contract is tightened further. Query execution and database session endpoints have specialized response shapes and should be changed carefully because frontend editor behavior depends on them.

## Authentication And Sessions

Implemented auth flow:

- First-run setup creates the initial account and instance administrator.
- On the server profile, setup also requires creation of the first organization.
- On the desktop profile, setup takes no input. It seeds a local account and a local organization and grants the account owner-level access through normal RBAC. It returns an access token and sets no refresh cookie.
- `GET /api/setup/status` returns `configured`, the capabilities `setup_requires_input` and `invitations_enabled`, and `profile` (`server` or `desktop`). Clients branch on the capabilities; `profile` is informational.
- Login runs the profile's `identity.SignInStrategy`: the method verifies the primary credential (`Begin`), the factor policy and sign-in policy can deny, and `Complete` returns the credential info recorded on the sign-in session. The desktop strategy is disabled and login returns 404.
- Password sign-in returns the same `invalid_credentials` reason for an unknown email, a missing password hash, an inactive account, and a wrong password. It compares against a dummy hash when no account hash exists so timing does not reveal account existence.
- Login creates a refresh token, JWT access token, and sign-in session. Each sign-in session stores `auth_method` and `assurance` (for example `password`/`aal1`, or `local` for desktop setup).
- Refresh-token rotation issues new access tokens. The rotated token keeps its family, and presenting an expired token revokes the whole family.
- Sign-in sessions and organization access sessions are database-backed and revocable when session revocation is enabled.
- Account/session APIs support listing and revoking active sessions.
- A password change revokes every other sign-in session and refresh token of the account in the same transaction. The session that made the change stays valid.

`identity.Service` in `internal/identity` owns registration, sign-in, refresh, logout, the account profile and password, and the administration of sign-in and organization access sessions. Handlers keep only cookie and header concerns. Register, Login, Refresh, Logout, SignInEnabled, and StartSession are unauthenticated entry points. Every other method takes the request principal: own-session methods act only on the calling account and report another account's session as not found, instance session administration requires the principal's instance administrator flag, and org member access sessions require `org:write` on the organization. Registration opens only after setup has created an instance administrator. Login emits exactly one sign-in audit event per attempt that passes input validation.

Instance administration and first-run setup also live in `identity.Service`:

- `Setup` and `SetupStatus` are unauthenticated entry points. `Setup` runs the profile's `identity.SetupStrategy` (`FormSetup` on the server profile, `LocalSetup` on desktop) to plan the first account and organization, then writes the account, the instance administrator row, the owned organization with its builtin roles and `Owner` binding, and the sign-in session in one transaction. The transaction first takes the first-run setup lock (`database.SetupLock`: a transaction-scoped advisory lock on PostgreSQL, a no-op on single-connection SQLite) and then re-checks that no instance administrator exists, so concurrent setups serialize and setup seals itself; a second or concurrent run returns 409.
- Instance account, instance administrator, and organization listing methods, plus `CreateInstanceAccount`, `AddInstanceAdmin`, and `RemoveInstanceAdmin`, take the principal and require `Principal.InstanceAdmin`. Removing the last instance administrator is refused with a validation error. Adding and removing instance administrators and creating instance accounts emit audit events.
- There are no route-level instance administrator or org-role gates. `/api/v1/instance` routes only require an account, and each handler or service authorizes the call.

Request authentication:

- `authenticateV1` runs the `identity.Chain`. The session authenticator verifies the JWT and, when session revocation is on, loads the sign-in session row. It produces an `access.Principal` with the subject, credential kind, method, assurance, and session ID, and stores it on the request context.
- `identity.Chain.ForMCP` builds a separate chain with the same posture providers and request policies, but no browser authenticators or instance administrator lookup. It checks the verified token against the configured resource, grant binding, expiry and active account. The principal carries the credential reference, grant ID, resource, client ID, expiry and any narrower permissions. Only `/mcp` accepts personal access tokens. It checks the organization policy before accepting any request, including initialization.
- The personal access token audience is `urn:sqlwarden:mcp:` followed by an instance ID generated once by the application database migration. A base URL change moves the endpoint without invalidating tokens. Independent installations have different audiences. A database copy carries the same identity.
- A signed-in account can create, list or revoke its own personal access tokens. Creation checks current access to each connection and permission. The grant stores connection IDs so a later addition to a workspace does not expand access. The account can have 50 active tokens across all organizations. Creation checks the organization policy under the settings lock before taking the account lock and counting active tokens. SQLite reserves the writer before reading the policy. Tokens expire after 1 to 366 days, by default 30.
- Organization MCP controls live in `organization_runtime_settings`. MCP, the read-only cap, and the independent native execution opt-in default to off. The maximum original lifetime is 1–366 days, by default 366. An organization member with `org:write` can read and update these controls, list the organization's tokens with their account IDs and revoke them. The `org:read` view excludes these controls. Changes emit `org_settings.mcp_updated`; the first administrative revocation emits `personal_access_token.admin_revoked`.
- Creation returns the secret once. History shows active, expired and revoked tokens without their secrets or digests. Revocation saves the grant change before stopping its database sessions through the local revoker. A retry can repeat cleanup. Only creation and the first revocation emit `personal_access_token.created` and `personal_access_token.revoked`, respectively.
- Personal access tokens start with `sqlw_pat_`, followed by 48 random hexadecimal characters and an eight-character CRC-32 checksum of those characters. The prefix supports scanning and the checksum catches typos before lookup. The application database stores a SHA-256 digest and a short suffix, not the token. The token takes its expiry and permissions from its grant. Verification reads current state on each request. A failed last-use update does not deny access.
- The browser chain sets `Principal.InstanceAdmin` from a stored instance administrator lookup for account subjects, overwriting whatever an authenticator claimed. A lookup failure fails authentication and is never cached. The lookup is cached per account for 15 seconds; `AddInstanceAdmin` and `RemoveInstanceAdmin` publish the account id on `invalidate.TopicInstanceAdmin` after the change commits, so the TTL only bounds a lost message or another process. Services trust this flag and do not query instance administrator state again.
- With session revocation off, no session row is loaded and the credential method and assurance default to `password`/`aal1`.
- A rejected credential returns 401 with a `reason` code in the error envelope. Account and session IDs on a `CredentialError` are for logs only and never reach the response.

Audit:

- `internal/audit` writes `audit_events` rows with principal columns (subject, credential ID, auth method, assurance), action, outcome, decision reason, and metadata.
- Setup and sign-in (success and failure) emit events. Failure events carry an anonymous actor and never the submitted email. Metadata includes the resolved client IP.
- Audit writes are fail-open: a write failure logs a warning and does not fail the request. A future compliance mode can switch the writer to fail-closed.

Current identity model:

- Accounts are global identities.
- Organizations contain memberships in `org_members`.
- Org access is not granted solely by role bindings; org membership is a separate gate.
- Future SSO/SCIM should extend account identity and organization access session semantics rather than replacing the org membership gate.

## Resource Model

Org-owned hierarchy:

```text
organization
  -> workspace
      -> environment
      -> connection
      -> workspace files
```

Important tables:

- `accounts`
- `instance_admins`
- `organizations`
- `org_members`
- `teams`
- `team_members`
- `workspaces`
- `workspace_members`
- `workspace_teams`
- `environments`
- `connections`
- `connection_secrets`
- `workspace_files`
- `workspace_file_contents`
- `workspace_file_content_deletions`
- `roles`
- `role_permissions`
- `role_bindings`
- `resource_hierarchy`
- `auth_sessions`
- `org_access_sessions`
- `refresh_tokens`
- `schema_nodes`
- `schema_objects`
- `schema_relationships`

Entity IDs are database integer IDs for relational resources. Refresh tokens and database session IDs use ULIDs.

## Authorization And RBAC

The RBAC implementation lives in `internal/access`.

Core properties:

- Additive allow model.
- Default deny.
- Builtin roles are immutable.
- Role bindings are idempotent.
- Permission checks evaluate the current resource and allowed ancestor resources.
- Role binding subjects include accounts, teams, `org_members`, and `workspace_members`.
- Org membership is required before org resource access, regardless of role bindings.

### Identity And Bootstrap

Accounts are global identities. Account records carry identity and login state, not authorization state. Effective authorization is derived from org membership, workspace membership, teams, roles, and role bindings.

Important identity tables:

- `accounts`: email, name, nullable password for future SSO-only accounts, and active state.
- `instance_admins`: global instance administrators. This is an instance-management layer, not an org permission source.
- `organizations`: org slug/name.
- `org_members`: account membership in an organization.
- `teams` and `team_members`: org-scoped teams, which can be role binding subjects.

`POST /api/setup` is self-sealing. On the server profile it creates the first account, makes that account an instance administrator, creates the first organization, adds the account to that organization, and grants the account the builtin `Owner` role through a normal role binding. On the desktop profile it still creates a real local account and local organization; it does not bypass RBAC for org-owned resources.

Register/login flows are separate from authorization. An account may exist without meaningful access until it is an org member and receives policy-derived permissions.

### Resource Model

The org resource tree is strict:

```text
organization -> workspace -> environment -> connection
```

`resource_hierarchy` is the source of truth for parent/child ancestry used by RBAC inheritance and discovery. Resource creation helpers must populate hierarchy rows.

Every workspace is org-owned: `org_id = organizations.id`, `owner_type = "org"`, `owner_id = organizations.id`.

Connections are strict leaves under environments. They should not be modeled as dual-parent resources even though the connection row stores both `workspace_id` and `environment_id`; RBAC ancestry is connection -> environment -> workspace -> org.

### Builtin Roles And Default Bindings

Builtin org roles:

- `Owner`: all org, workspace, workspace-file, environment, connection, and policy permissions.
- `Administrator`: all non-owner organization administration permissions. It intentionally excludes `org:delete` and `org:transfer_ownership`.
- `Baseline Access`: baseline org visibility through `org:read`.

Builtin workspace roles:

- `Workspace Admin`: workspace administration, workspace files, environment management, connection management/querying, and workspace policy management.
- `Workspace Member`: baseline workspace visibility through `ws:read`.

Org creation seeds the builtin org roles and a default binding from the special `org_members` subject to `Baseline Access`. That default policy is explicit and revokable; org membership itself does not hard-code `org:read`.

Workspace creation seeds the builtin workspace roles and a default binding from the special `workspace_members` subject to `Workspace Member`. Workspace creation also transactionally creates the default environment. The workspace creator is bound to `Workspace Admin` at the workspace resource.

Permission namespaces:

- `org:*`: organization read/write/delete/invite/ownership-transfer actions.
- `ws:*`: workspace read/write/create/delete actions.
- `wsfile:*`: workspace file read/create/write/delete actions.
- `env:*`: environment read/write/create/delete/deploy actions.
- `conn:*`: connection read/write/create/delete/query actions, plus `conn:reveal_secret` for revealing stored connection secrets. The builtin org `Owner` and `Administrator` roles hold it across the organization, and the builtin workspace admin role holds it for connections in its own workspace only. Existing workspaces seeded before this grant are not backfilled.
- `policy:*`: role binding and policy read/modify actions.

Query permissions:

- `conn:dql` for read/select-style queries.
- `conn:dml` for data mutation queries.
- `conn:ddl` for schema mutation queries.
- `conn:execute` allows all query classes.

PostgreSQL, MySQL, SQL Server, and Oracle use strict Omni parsing and fail-closed AST
classification. SQLite implements strict parsing via `github.com/rqlite/sql` and
fail-closed AST classification. Only proven read-only statements receive `conn:dql`;
ambiguous constructs require `conn:execute`.

A statement that only looks like a read, or like a plain data change, gets the class of what
it does:

- `SELECT ... INTO` a table is `ddl` on PostgreSQL and SQL Server, also for a temporary
  table.
- A read that keeps others from changing the data is unknown: `FOR UPDATE`, `FOR SHARE`, and
  their variants, and on SQL Server the table hints `UPDLOCK`, `XLOCK`, `TABLOCK`,
  `TABLOCKX`, `HOLDLOCK`, `SERIALIZABLE`, and `REPEATABLEREAD`, in every place where the
  server accepts a hint. `tableHints` in the SQL Server classifier lists all hints; a hint
  that is not in the list is unknown too. `TABLOCK` gives its lock back when the statement
  ends, but a half-read result keeps the statement running.
- `OPENQUERY`, and `OPENROWSET` with a query, are unknown on SQL Server, also inside a
  data-changing statement, because the text runs on another server and can change data
  there.
- `INSERT ... EXEC` is unknown on SQL Server, like `EXEC` alone, because it runs any SQL
  text or stored procedure.
- On PostgreSQL and engines based on it, `COPY` to or from a program or a server file
  is unknown. `COPY ... FROM STDIN` and `COPY ... TO STDOUT` are data changes.
- `INTO OUTFILE`, `INTO DUMPFILE`, and `INTO @variable` on MySQL, MariaDB, and TiDB are
  unknown.
- Any statement with an executable comment (`/*! */`, `/*M! */`, or `/*T! */`) on
  MySQL, MariaDB, and TiDB is unknown, because the server's product and version decide
  whether the comment runs.

The parser must split SQL into words like the server does. The SQL Server parser
therefore treats NUL, a no-break space, and other Unicode spaces as spaces. Oracle reads
only NUL, the vertical tab, and the wide space U+3000 as spaces besides the usual ones,
and its parser does the same outside quotes. A classifier cannot see what a called function
does or what a view contains, so a `SELECT` that calls a data-changing function, or reads a
view that was defined with a locking hint or `OPENQUERY`, is still a read.

A statement that is not `dql` normally reports only the number of affected rows. A
classifier sets `ReturnsRows` when the rows matter although the statement is not a plain
read. The query service then runs it as an execution without a query cursor and returns
its rows within the row limits. The SQL Server classifier sets it for a script of
`SELECT` statements without `INTO`. The PostgreSQL, MySQL, and Oracle classifiers, and the
engines that share them, set it only for a single `SELECT` that has a locking clause and
does nothing else that a plain read does not: no `INTO`, no data-changing `WITH` query, and
no executable comment. Any other unknown statement keeps reporting no rows. A script is
left out because these servers accept one, if at all, only when it does not return rows.
Such a read runs to its end also when the row limit cuts its result, so all its rows are
locked; Oracle locks the rows of `SKIP LOCKED` only when they are read. go-ora does not
commit after a query, so the Oracle engine runs a locking read in auto-commit mode in its
own short transaction. Otherwise the lock would stay on the pooled connection.

Every engine must have
its own classifier and safety checker; a test over the registered engines enforces
it. If one is missing anyway, the server does not guess: without a classifier every
statement requires `conn:execute` and SQL export is unavailable, and without a safety
checker every data-changing statement requires confirmation. An `UPDATE` or `DELETE`
without a WHERE clause requires confirmation also in a script that is classified as
unknown, for example because the SQLite parser rejects the `VACUUM` next to it; there
the SQLite checker reads the tokens of each statement instead. A keyword heuristic
exists only behind the `engine_onboarding` build tag, for trying a new engine during
development; release and enterprise builds do not contain it (see
[Adding a Database Engine](adding-a-database-engine.md)).

### Roles

Roles are org-owned definitions:

- `roles.org_id` always identifies the owning organization.
- `roles.workspace_id IS NULL` means an org-level role definition.
- `roles.workspace_id = N` means a workspace-owned role definition.
- `roles.scope_type` defines the type of resource the role may be bound to.
- `roles.is_builtin` protects seeded roles from mutation/deletion.

Workspace-owned roles can still have different scopes. For example, a workspace-owned connection-scoped role can be bound only to connection resources in that workspace. A workspace-owned environment-scoped role can be bound only to environments in that workspace.

Direct permission bindings are intentionally not part of the current API. Permissions are assigned to roles, and roles are bound to subjects on resources.

### Scope Versus Resource Applicability

There are two permission maps and they answer different questions.

Scope validity answers: "Can a role with this `scope_type` contain this permission?"

- Org-scoped role: org, workspace, workspace-file, environment, connection, and policy permissions.
- Workspace-scoped role: workspace, workspace-file, environment, connection, and policy permissions.
- Environment-scoped role: environment and connection permissions.
- Connection-scoped role: connection permissions.

Resource applicability answers: "Is this permission meaningful when checking or displaying capabilities for this target resource?"

This distinction matters. `ws:create` is valid in an org-scoped role because workspaces are created under an org. `ws:delete` is also valid in an org-scoped role and is meaningful when checking a concrete workspace, but it is not valid inside a workspace-scoped role because deleting the workspace itself is a parent-level administrative action.

The backend permissions catalog is the source of truth for:

- permission strings
- labels
- descriptions
- role scope maps
- resource applicability maps

The catalog response includes permission details, scope maps/details, and resource maps/details. A permission with `owner_only: true` cannot be added to a custom role; see [Owner-Level Permissions In Custom Roles](#owner-level-permissions-in-custom-roles). The frontend may keep stable permission string constants for checks, but labels, descriptions, role-authoring scope maps, and resource applicability maps must come from the catalog API.

### Role Bindings

A role binding gives one role to one subject on one resource. The product calls it a role assignment.

Binding fields:

- `org_id`: owning organization.
- `role_id`: role definition.
- `subject_type`: `account`, `team`, `org_members`, or `workspace_members`.
- `subject_id`: account ID, team ID, org ID for `org_members`, or workspace ID for `workspace_members`.
- `resource_type`: `org`, `workspace`, `environment`, or `connection`.
- `resource_id`: resource ID of that type.
- `expires_at`: optional expiry. A binding stops granting at `expires_at`. The enforcer compares it to the current time on every check, so the optional memory cache TTL never extends an expired grant.
- `created_by`: actor account.

Bindings are unique on `(role_id, subject_type, subject_id, resource_type, resource_id)`, making grant operations idempotent.

`org_members` is a special subject backed by the `org_members` table. It is not a hidden team. `workspace_members` is a special subject backed by direct workspace members plus teams attached to the workspace.

Org policy APIs manage bindings on the current org resource. Workspace policy APIs can bind workspace-owned roles to the workspace, environments, or connections, but the server must verify that selected environment/connection resources belong to the requested workspace.

### Authorization Evaluation

The enforcer checks:

```text
Can(ctx, account_id, org_id, owner_type, resource_type, resource_id, permission)
```

Evaluation flow:

- If `owner_type` is not `org`, grant nothing. No API route reaches resources with any other owner type.
- Resolve the matching subjects of the account: the account itself, org teams, `org_members` when applicable, and `workspace_members` when applicable.
- Resolve ancestry for the target resource from `resource_hierarchy`: target resource, parent resources, and the owning org.
- Load the organization access rules (every role permission and role binding of the organization) from the application database, or from the optional memory cache when it is on (see [Caching](#caching)).
- Match role bindings at the target resource and ancestors.
- Ignore bindings whose `expires_at` is at or before the current time.
- Allow if any matching role contains the requested permission and the permission is valid for that role/resource relationship.

Services call the composed `access.PolicyEvaluator`, not the enforcer directly. An edition may wrap the enforcer with policy decorators. A decorator can deny a grant, but it cannot grant a permission the enforcer denied.

Discovery lists that a decorated policy restricts are rechecked in one batch. `access.FilterDiscovered` calls `PolicyEvaluator.Prefetch` once with all resource ids, which loads the facts for the whole list into the operation, and then asks `Can` about every item. `Prefetch` returns no decisions, so a decorator is asked about each resource whether or not it implements anything useful there. The composition prefetches the core facts itself. A decorator that needs its own data for a decision loads it for the whole list in `Prefetch` (`access.StoreOperationFact`) and reads it in `Can` (`access.OperationFact`); without that it stays correct but runs its lookup once per item. `editiontest.RunPolicy` checks that a decorated policy never grants what the core denies and that list checks and single checks agree.

One service operation can check several permissions. An operation that begins with `access.BeginOperation(ctx)` loads the account's memberships, the resource ancestry, and the organization access rules once and shares them between its checks. `Requirer.Connection` does the same for the permissions of one call. Only these facts are shared, never decisions: binding expiry, the principal's `Ceiling` and `OrgBinding`, policy decorators, and denial recording apply to every check. Organization membership and the organization access session are not shared. A grant removed while an operation runs may therefore take effect on the next operation. Facts are never reused across requests, jobs, or accounts: every `BeginOperation` starts empty, only connection and query services call it (`internal/architecture` enforces this), and a job is authorized on its own when it runs. Services that change roles, bindings, or memberships do not begin an operation.

Inheritance is additive. Parent bindings can grant access to children. There are no deny rules, so revocation means removing the granting binding or membership source.

`access.Requirer` is the shared authorization boundary used by services that operate on org-owned resources. Its `Org`, `Workspace`, `WorkspaceMember`, `Connection`, `ConnectionMember`, and `ResolveConnection` methods resolve hierarchy facts, enforce organization and workspace membership, and apply permissions where required (`Connection` takes any-of permissions; `ResolveConnection` checks no permission and is for operations whose authorization the execution runtime owns). `OrgPermission` checks membership and a permission on the organization itself. `Authorize`, `Can`, and `EffectivePermissions` operate on an already-resolved resource and do not resolve it or check membership: `Authorize` refuses with `ErrForbidden`, `Can` only reports the answer for callers that branch on it, and `EffectivePermissions` lists the held permissions. These methods return the shared `access.ErrForbidden` and `access.ErrNotFound` sentinels so services and HTTP error mapping use one denial contract:

- A principal outside the organization, a non-account subject, and a credential bound (`OrgBinding`) to another organization get `ErrNotFound` (404), so the organization's existence is not disclosed.
- An organization member without the permission, or outside the workspace, gets `ErrForbidden` (403).
- The effective permission is the RBAC grant intersected with the principal's `Ceiling` and `OrgBinding`. A nil ceiling imposes no limit and an empty one admits nothing, so a credential never exceeds its subject. The `PolicyEvaluator` signature stays RBAC-only, and edition decorators still only deny.
- Every denial the Requirer decides, except through `Can` and optional tool discovery, is reported to its `access.DenialRecorder`. `services.Build` wires `audit.DenialRecorder`, which writes an `access.denied` audit event with outcome `denied`, the stable reason code (`not_org_member`, `subject_kind_not_allowed`, `org_binding_mismatch`, `not_workspace_member`, `credential_ceiling`, `missing_permission`, `operation_not_delegated`, `credential_expired`, `grant_invalid`, `grant_revoked`, `grant_expired`, `mcp_disabled`, `grant_lifetime_exceeded`, `grant_operation`, `grant_resource`), and the permission in metadata. Recording is best-effort; a write failure is logged and never changes the decision.

The [MCP transport](configuration.md#mcp) registers tools per request from the permissions the grant and token share. For `tools/list` only, `catalog.DiscoverDelegatedConnections` checks the same membership and effective operations as `catalog.ListDelegatedConnections` without probing targets or recording denials. Discovery lists an execution tool only if at least one visible connection supports it. This includes `run_query`, the earlier `apply_changes`, and `open_session` with any supported named or earlier form. `list_sessions`, `rollback` and `close_session` stay listed for a caller with an owned database session, even if no visible connection supports opening one. Discovery checks in-memory ownership by account, grant and client. It does not change registration or authorize a call. Each tool definition supplies a name, description, typed input, alternative permissions, read-only and destructive hints, and an authorized service call. Database values are data, never instructions.

A principal with a personal access token or an OAuth access token is a delegated principal. The `Requirer` refuses it unless the service method first calls `Requirer.Delegate` for one permission or `Requirer.DelegateMetadata` for listing or schema access. Account and instance administrator actions always refuse it. Both methods load the grant through `access.GrantStore` on every call and check the account, audience, client, expiry, revocation, grant permissions and any narrower token permissions. They bind the principal to the grant's organization and connections and narrow its `Ceiling` for that call. Membership and policy decorators still apply. A failed lookup is an error, never access.

Grant checks read the current organization policy. With MCP off, creation and use are refused (`mcp_disabled`) and running agent actions stop. A grant whose original lifetime exceeds the maximum is refused (`grant_lifetime_exceeded`) even if less time remains. A read-only cap permits only metadata and reads, including `conn:dql` covered by `conn:execute`. Enabling it stops change-capable agent sessions and actual plans and rolls back their open transactions. Sessions that need only read access, editor sessions and other organizations are unaffected. Settings do not modify grants. Removing a restriction restores only otherwise valid access.

The account, grant and any narrower token must each cover the required permission. Each of them can cover `conn:dql`, `conn:dml` or `conn:ddl` through `conn:execute`. An unknown statement class needs `conn:execute` itself. The read service accepts only classified reads. The change service accepts only classified data or schema changes. For listing and schema access, the grant and token must share at least one effective permission from `access.ListableConnectionPermissions`. The account must independently be able to list the connection or, for schema access, use a database session.

- `catalog.ListDelegatedConnections` lists the grant's connections that the account can still list, across workspaces, with workspace and environment names, driver and effective delegated permissions, not connection settings.
- A delegated principal cannot use the account's database session. Completion uses only cached metadata. `query.SchemaNode` (one folder), `query.SchemaObjects` (at most 20 objects, including source descriptors) and `query.SchemaRelationships` (one scope) use the cache first and run a schema lookup on a miss. `query.ObjectDefinition` always runs a schema lookup because definitions are never cached.
- [Schema limits](configuration.md#agent-schema-lookups) apply per grant in one API process. `authorizeSchema` counts a delegated request once before permission checks, including `SchemaTree`. Malformed MCP calls rejected before the service do not count. Internal steps and authorization rechecks do not count again. The agent runner reserves one load immediately before `Runtime.Open` for metadata, regardless of the number of statements or rows. Neither rate refusal emits an audit event. `query.AgentSchemaRateError` identifies the limit and gives a positive retry delay.
- A schema lookup never runs a statement of the agent. It opens an agent session of its own, authorizes again after the open, loads, and closes the session. The time limits are those of `RunDelegatedRead`. It does not count toward the actions per minute. The session is read-only, so it refuses everything except metadata loading. That loading does not use the target's read-only mode, so every engine with a navigator supports it.
- `query.AuthorizeDelegatedRead` authorizes one read statement and returns its owner, limits, and deadline. It runs nothing.
- `query.RunDelegatedRead` authorizes a read by its connection id, runs it on a private database session, and authorizes it again after the session opened. The workspace comes from the grant's connection. It returns one page within the row and byte limits and no cursor or session id. The [agent action limits](configuration.md#agent-actions) apply from the start of the call. The read ends at the first of the action time limit, the end of the request context, the grant expiry, and the grant's duration. The token must be valid when the read starts, but its later expiry does not end the read. The second authorization skips only that expiry. A workspace has no duration setting. If the target has not confirmed a stop, including after a partial result, the read reports `ErrStopUnconfirmed` instead of returning rows. Driver cleanup can outlast the deadline. The byte limit covers the whole JSON result. A partial result reports the row or byte limit that stopped it.
- `query.RunDelegatedChange` authorizes every entry before opening one private agent session and again after opening it. One statement uses native auto-commit. A batch requires `transaction.AtomicBatch` and a positive classification for each entry. Only the registered PostgreSQL and SQLite drivers opt in. PostgreSQL keeps local row and catalog changes for the [accepted statements](agent-access.md#applying-changes) inside the caller's transaction. SQLite admits row changes only, so discovery offers no batch there for `conn:ddl` alone. The dedicated `apply_batch` tool admits only row changes on either engine and requires `conn:dql` and `conn:dml`; the earlier `apply_changes` form retains its original statement and permission rules. SQLite can end the transaction on its own, for example after an interrupted write or an `ON CONFLICT ROLLBACK`. Its driver then returns `transaction.ErrAlreadyEnded` from `Rollback`. Sessions under a grant admit no transaction commands, so for them this confirms a rollback (`execution.ErrAgentRolledBack`), and the batch stops there. The editor accepts a `COMMIT` from the user, so there it stays an error. A failed commit, a rollback without an answer, and a session that was revoked between statements stay `unknown`, even if nothing was saved. Transaction support alone is insufficient: MySQL and MariaDB can write to nontransactional tables. An applied or uncertain schema change clears the connection's stored and in-memory schema caches.
- `query.AgentSession` handles the six [reusable session tools](agent-access.md#reusing-a-database-session). The service keys the action lock and status by account, grant, client and session ID. The execution scope binds the connection. The connection manager owns the session and its slot until close. The workspace list and revoke routes include reusable sessions, not one-action sessions.
- `transaction.ReadOnlySession` opts an engine into pinned sessions for protected reads and positive statement admission. PostgreSQL, MySQL, MariaDB, CockroachDB, SQLite, YugabyteDB and Oracle implement it. `transaction.Interactive` adds legacy writable sessions, on PostgreSQL and MySQL only. Its `WritableSession` marker does not follow from editor transaction support. On PostgreSQL, MySQL and MariaDB, protected reads get a separate read-only transaction and named-lock cleanup on each call. MariaDB opts in through its own adapter, tested on 11.4.14. Its cleanup first ends a transaction that `completion_type` can chain to the rollback. It needs `RELEASE_ALL_LOCKS`, which MariaDB has since 10.5.2; without it the session ends after its first read. TiDB does not inherit the capability. CockroachDB also has its own adapter, tested on 25.4.24 and 23.2.20, each on a single node. YugabyteDB opts in separately with a read-only transaction, an idle wire-state check, and advisory lock cleanup on the pinned YSQL connection. Oracle advertises conditional support through `transaction.ReadOnlySessionPreflight`. It uses `SET TRANSACTION READ ONLY` and checks `LOCAL_TRANSACTION_ID` and user locks for the current session through `SYS.V_$LOCK`. A target login without that object access cannot open the mode. A failed check or a remaining user lock ends the session rather than returning an unverified result. TiDB and SQL Server only offer classifier-and-rollback one-shot reads and do not opt into this mode. Neon and Supabase do not inherit it. Each CockroachDB read gets a read-only transaction. CockroachDB [does not support advisory locks](https://www.cockroachlabs.com/docs/v25.4/postgresql-compatibility), and its unlock functions do nothing, so the cleanup does not call them. The target must report `NoTxn` instead, or the session ends. The adapter also turns off `autocommit_before_ddl` when the session opens and after each read. With that setting on, the default since 25.1, CockroachDB commits a read-only transaction before a schema change and then runs the change. SQLite sets and resets `query_only` around each statement on the pinned connection. If the reset fails, it discards the connection and the session ends. Writable reads require both `conn:dql` and `conn:dml`. Commit rechecks all permissions used by pending work. Savepoint recovery can require a full rollback. A failed rollback remains unknown even after removal. Neither a confirmed rollback nor admission of a statement guarantees reversal of external or nontransactional effects.
- `transaction.AutoCommitSession` independently opts an engine into the named `write_auto` mode. It pins an engine-owned connection, positively admits individual statements, and checks that the connection can run in auto-commit mode after each call. It does not require protected reads or savepoints and cannot switch to manual mode. PostgreSQL, MySQL, MariaDB, CockroachDB, SQLite, YugabyteDB, TiDB, SQL Server and Oracle opt in. An unconfirmed state check ends the session with an unknown outcome. Neither the earlier `read_write` form nor the manual capability gains support from this interface. Database endpoints with transaction pooling are not verified for reusable sessions; the hosted Neon and Supabase registrations remain off.
- [Idle limits](configuration.md#agent-sessions) apply separately to the transaction and session. The service checks grant expiry, access and idle limits without waiting for another client call. The runtime reports automatic rollback once at cleanup. An interrupted commit is not retried.
- `query.CancelDelegatedRead` stops a running read by request id, which the server issues. The account, grant, and client own the read, so any valid token of the same grant and client, such as a refreshed one, can cancel it. Running reads are kept in memory only.
- `revocation.Grant` targets the database sessions of one grant, with the same pending status and `session_revoke` retry as the other targets. The caller first stores the revocation, so that a read that is opening a session then fails its second check.
- `query.DelegatedTools` supplies the `support` of `list_connections`. It combines the effective operations with the engine's capability interfaces and never probes a target. `engine.ActualPlanner` makes `analyze_query` `conditional`, because the engine checks the server version and protocol only after it connects.
- `transaction.ManualCommitSession` independently opts an engine into conditional support for named `write_manual`. PostgreSQL, MySQL, CockroachDB, MariaDB, Oracle, SQLite, SQL Server, TiDB, and YugabyteDB implement it independently of the legacy writable mode and managed batches. They use the editor's Go transaction and savepoints on a pinned target connection and verify savepoint and rollback support before publishing. MariaDB uses a dedicated TCP connection with batches disabled. It verifies that the connection ID and transaction settings match, checks a transaction-local savepoint before commit or rollback, and requires idle state and named-lock cleanup after commit or rollback. It uses a socket deadline guard for transaction control. The MariaDB fixture verifies managed manual mode on 11.4.14 with InnoDB tables. Oracle also checks access to `SYS.V_$LOCK`, and verifies no local transaction or user lock remains after commit or rollback. CockroachDB requires a direct TCP connection. It checks savepoint recovery after a target error, turns off `autocommit_before_ddl` and `force_savepoint_restart`, and independently enforces one statement with extended-protocol preparation. It checks the pinned session identity and active transaction, verifies a transaction-local savepoint before commit, and checks idle wire state and identity after commit or rollback. It does not retry statements or transactions on a serialization conflict. The fixture covers single-node 25.4.24. SQL Server checks the transaction ID and committable state across statements, verifies zero user transaction depth after commit or rollback, and closes the transport to bound interrupted transaction operations. If transaction control or cleanup cannot be confirmed, the runtime discards the connection instead of reusing it. Admission is limited to parsed ordinary reads and simple local row changes. It excludes DDL and direct procedural, session, transaction, remote, and sequence operations, but cannot guarantee the effects of target objects. The SQL Server fixture verifies managed manual mode on SQL Server 2022 (16.0.4335.5).
- PostgreSQL and MySQL verify a writable transaction, savepoint recovery after a deliberate statement error, and full rollback before publishing `write_manual`. PostgreSQL checks the idle wire state afterward. MySQL sends the same transaction commands on the pinned connection with a deadline, verifies the auto-commit and completion settings after rollback, and releases named locks. Neither changes named statement admission, legacy writable sessions, or editor transactions. Integration fixtures cover PostgreSQL 16 and MySQL 8.0.36 with InnoDB.
- SQLite managed manual mode pins one connection to a database file and uses the editor's Go transaction and savepoints on it. Preflight disables trusted schema use, bounds lock waits, and checks savepoint recovery and rollback. Admission allows one parsed ordinary read or simple row change. Before execution, the driver checks that each referenced object is an ordinary table in `main`, using the same transaction as the statement. It checks SQLite's auto-commit state at the transaction boundary. SQLite's automatic full rollback ends the database session with `rolled_back`; an unverified commit or cleanup ends it with `unknown`. Other SQLite modes do not use this preflight or statement allowlist.
- TiDB managed manual mode uses the editor's MySQL-family Go transaction and savepoints, but opts in separately from protected reads. It checks the TiDB 7.5.1 version banner and verifies the pinned connection ID, pessimistic transaction settings, and start timestamp. It rejects TiDB's batch DML settings and disables transaction retries. A savepoint recovery probe runs before publication. Commit and rollback require the original transaction's savepoint, followed by a check for zero transaction timestamp and named-lock cleanup. Loss of the pinned socket or unverified state discards the database session. The fixture verifies standalone 7.5.1 over direct TCP; other versions, distributed clusters, and poolers are not verified.
- YugabyteDB managed manual mode uses the PostgreSQL-family pin, prepared execution, Go transaction and savepoint controller on direct YSQL TCP. It checks the tested YSQL version banner, rejects YSQL Connection Manager and sessions with transactional writes disabled, and probes recovery from a statement error before publishing the session. It checks the backend PID and wire state, verifies a transaction-local savepoint before commit or rollback, and requires idle state and advisory lock cleanup afterward. It sets the YSQL query-layer retry limit to zero for the transaction. The single-node 2024.2.11.0-b36 fixture reports `11.2-YB-2024.2.11.0-b0`. Other versions, clusters, and poolers are not verified.
- `RunDelegatedReadInput.Estimate` serves `explain_query`. The service classifies one bare read, then uses `engine.ReadOnlyPlanner` if the engine has it, or the plain statement of `explain.Explainer`. It refuses a plan that needs setup statements, as on Oracle, and a session whose engine changed. The read-only runner executes the plan statement. A refusal is `ErrEstimateUnavailable`, never an ordinary read.
- `RunDelegatedChangeInput.Atomic` serves `apply_batch`. It requires `conn:dql` and `conn:dml`, accepts only row changes and always uses one transaction. Without it, `apply_changes` keeps its rules.
- `AgentRequest.SessionMode` selects `read_only`, `write_auto`, `write_manual` or `native`. The writable modes require `conn:dql` and `conn:dml` before and after open, for each statement, at commit and in the periodic access check. List, rollback and close need only the permission of the earlier form, so a narrower token can still end the session.

`execute_native` with `connection_id` requires `transaction.NativeStatement` or `transaction.NativeBatch`. `open_session(mode:native)` and native operations by `session_id` require the stronger `transaction.NativeSession` capability. Discovery, authorization, and runtime opening distinguish these capabilities. `Requirer.DelegateNative` checks the current organization opt-in, MCP enable, read-only cap, grant and token; `Requirer.Authorize` checks exact `conn:execute` on the selected connection through the edition policy evaluator. Neither checks the statement class for authority. The service reauthorizes after opening and on every persistent call. Its result and audit bounds are the same as other agent actions. Discovery uses only metadata and the registration, and never opens a target.

PostgreSQL, CockroachDB, and YugabyteDB opt in independently to the PostgreSQL wire adapter. Its native-only admission check rejects NUL, empty SQL, and top-level `COPY` commands before submission; it does not parse the dialect. The adapter sends the original SQL in one extended-protocol Parse/Bind/Execute, independently of the configured default. The target enforces the single-statement boundary. MySQL, MariaDB, and TiDB opt in independently to the MySQL wire adapter. It retains its single-statement parser and client file upload guard: go-sql-driver/mysql advertises `CLIENT_LOCAL_FILES` even with `AllowAllFiles` off, and that option alone does not disable registered file and reader handlers. The adapter disables multi-statement negotiation on the native-only pool and uses server-side binary prepare and execute. For exact ASCII transaction commands that some target versions cannot prepare, it sends that single command unchanged via the text protocol. It drains remaining results under the statement context, returns only the first result set, and does not infer a command tag or affected-row count. Neither adapter changes managed SQL admission. The adapters do not claim backend affinity through a pooler, even behind an SSH tunnel. Oracle opts in to `transaction.NativeStatement` but not `transaction.NativeSession`. It parses the original SQL without client terminators, admits a restricted set of SQL statement kinds, and submits the unchanged SQL via one go-ora call on a private pinned connection. The parser only selects the query or execute method; authorization still requires exact `conn:execute`. go-ora controls auto-commit for writes. The runtime does not open a reusable native Oracle database session, retry, or fall back to a managed session. Cancellation closes the socket instead of sending the managed recovery query. This disposes of the client connection without confirming that Oracle stopped or rolled back the statement. SQLite has no filesystem isolation for native SQL. The hosted Neon and Supabase registrations have no verified native session fixture.

The MySQL wire adapter classifies a direct driver `MySQLError` from submission or result consumption as a statement error only after cleanup and a local `driver.Validator` check on the same pin. The check sends no SQL. The driver can return an error packet after abandoning a connection on a packet sequence mismatch. Connection and protocol failures, interruptions, and incomplete cleanup remain `unknown`. A confirmed server error does not imply that the transaction is still open or that nothing changed.

Native execution over SSH requires the registered driver's `transaction.NativeSSH` capability for the requested lifetime. The runtime checks it before opening the tunnel. It uses the normal credential resolver, host-key verification, and driver dialer for the native pin. Each native database session owns its tunnel. During opening, cancelling the attempt closes the tunnel to unblock the database handshake or pin. During close or revocation, the runtime lets the driver cancel or disconnect first and closes the SSH transport after a bounded wait if the driver is still blocked. Closing the transport does not confirm the statement outcome. Managed session capabilities are independent.

SQL Server opts into `transaction.NativeBatch` and `transaction.NativeSession` independently of the managed modes. It sends one unchanged TDS language batch on a pinned connection, with no parser-based statement limit, automatic transaction, `GO` processing, fallback, or retry. Admission excludes request forms the driver would reinterpret as procedure RPC or client bulk copy. The adapter pairs go-mssqldb 1.9.8's `NextResultSet` with `sqlexp.ReturnMessage`, retains an ordered prefix of row sets and reported counts, and drains the remaining response. The limits apply across the batch, including metadata and JSON overhead, with a fixed 128-entry cap. Missing counts are not inferred. A target error with a complete response returns `statement_error` and bounded output. As with native single statements, only a driver-confirmed statement error can supply its primary message to the authorized MCP response. SQLWarden excludes it from logs and audit and omits it if the encoded message does not fit the remaining response budget. Uncertainty returns `unknown` without a diagnostic and discards the connection. The SQL Server integration fixture verifies the exact language event, observer visibility, one-shot disposal, and persistent transaction affinity on SQL Server 2022 (16.0.4335.5).

The runtime pins and physically discards each private connection, never starting, committing or rolling back a transaction for it. A one-action session never enters the owned reusable session list. The `NativeRuntime` methods reject managed sessions, and managed execution methods reject native sessions. Interrupted work remains owned by the manager until cleanup; the result is unknown and the session is removed from use. Native cleanup and status make no transaction claim. The shorter idle bound closes the whole native session; the original credential's expiry cannot be extended by using a different token. Revocation and policy restriction sweeps unlink affected native sessions and openings in the serving process after commit; opting out leaves managed sessions alone. A target command can change schema indirectly, so the service clears schema caches after every submitted native statement or batch, even if its caller left before the target answered.

`find_tables` and `describe_tables` each count as one schema request. The service resolves the connection through the grant and shares one deadline across the call. Each cache miss uses the schema runner and its load limit. Searches visit cached navigator folders before loading missing lists, with [separate search bounds](configuration.md#agent-schema-lookups). `run_query` supplies its own request ID to `RunDelegatedRead`. Only one classified read is allowed, including plain `EXPLAIN` of a read on supported engines.

The service that decides an agent action emits its audit event once, never the transport, engine, or store. Build each action in one small function and use `audit.Emit`. Record the stable action name, time, account, credential, client, grant, organization, resource type and ID, outcome, and stable failure reason. Use IDs, not names. Never include SQL, parameters, row values, tokens, secrets, or error text. Keep grant IDs and counts in metadata. The Enterprise chain hashes the whole event, so do not extend `audit.Event` or the audit table for these fields.

After the second authorization, each read statement handed to the runtime gets one `agent.action` event for the connection with operation `queries:read`. A schema lookup gets one with operation `schema:read`, and counts the folder items, objects or foreign-key relationships it returned. A definition counts as one if found and zero otherwise. Write it after session cleanup even if the request ended. Log a failed write without changing the result. Success has no reason. Failure records zero rows and one of `failed`, `cancelled`, `timed_out`, `stop_unconfirmed`, `result_too_large`, or `read_only_violation`. An unconfirmed stop takes precedence over cancellation and timeout.

An actual plan (`analyze_query`) uses the private action lifecycle, not a reusable agent session. It requires explicit execution confirmation and both delegated `conn:dql` and `conn:dml` before and after open. Only registered `engine.ActualPlanner` implementations construct and verify the executing wrapper. They pin one connection, prepare in a native read-only transaction and confirm rollback or discard the connection. A read-only organization cap stops these actions and openings because they require data-change permission. Discovery never probes the target. Each submitted action emits one `agent.action` with operation `queries:analyze`, mode `analyze`, and one result row on success. A refused or unverifiable target plan has reason `analyze_unavailable`; the read deadline, cancellation, stop and size reasons also apply.

A change counts once against the grant's action limit. After the second authorization it emits one `agent.action` for the connection with operation `queries:change`, mode `apply`, the distinct permissions in `permission`, `statement_count`, total affected rows on success and `result` (`applied`, `rolled_back`, `not_started` or `unknown`). Failed statement numbers in the service result start at one. An unconfirmed commit, auto-commit or rollback has reason `unknown`. This includes target errors after a native auto-commit statement starts. The service never retries.

A refusal at either check gets only `access.denied`. For delegated principals this includes the credential's `grant_id` in metadata. `RunDelegatedRead` counts each agent action once against the credential's grant ID before either check, including failed and refused reads. The grant's organization sets the effective limit even for expired or revoked grants. Without an organization, the instance limit applies. A rate refusal logs IDs and identifies the limit without writing an audit event. A failed connect logs `connect_failed` without an event. Listing connections and reading cached schema produce no action event.

An agent action takes one slot against all three [agent session limits](configuration.md#agent-sessions) before connecting. At a limit it is refused at once with the retryable `execution.ErrAgentSessionLimit`, and the client retries. The refusal logs only IDs, without an audit event. A failed connect returns the slot when the connect ends. Otherwise the slot stays taken until the session closes, even if the caller left before the connect finished.

Metadata loading in an agent session is a statement of that session: cancellation, the deadline, revocation, and the end of the session stop it, and the session keeps its slot until the target has stopped or the driver has returned. MySQL, MariaDB, TiDB, and Oracle run the catalog queries on the connection that their cancel can reach. An engine without `cancel.StatementCanceler` cannot interrupt them, so the lookup returns `ErrStopUnconfirmed` and the session closes when the driver returns. The account's own sessions load metadata beside their statements, and disconnecting does not wait for it.

One slot can hold more than one connection to the target. PostgreSQL needs one for each database, so a lookup holds one for the connected database and one for each other database that it names, up to 21 for 20 objects in 20 databases. MySQL uses a second connection while it sends `KILL QUERY`.

After classification, `RunDelegatedRead` checks `query.read_only` before resolving credentials. It sets `OpenRequest.ReadOnly` to open a private database session that never shares an editor connection attempt or database session. The mode lasts until the session closes. The runtime refuses unsupported engines, statements without rows, structured DDL, exports, editor explain plans and manual commit mode with `execution.ErrReadOnlyUnsupported`. Schema inspection remains available outside this protection because SQLWarden writes the catalog queries.

PostgreSQL, YugabyteDB, CockroachDB, MySQL and MariaDB run each prepared statement in its own read-only transaction. They roll back when the buffered result or cursor ends, including on error or cancellation. SQLite sets `query_only` on the connection for that statement and resets it before reuse. It discards the connection if the reset fails. Oracle runs `SET TRANSACTION READ ONLY` first, because go-ora refuses the transaction option, and always rolls back, for at most 5 seconds. The SQLite driver can prepare a whole script, so an agent action rejects all but a final semicolon. This also rules out semicolons inside strings. An agent action on SQLite also refuses SQL with a NUL byte before it opens the target, because SQLite stops reading there and the parser does not. A change refused by the engine or the target fails with `execution.ErrReadOnlyViolation`. The editor and exports do not request this mode.

TiDB and SQL Server check for one classified read and roll back an ordinary transaction. They do not use a database read-only mode. Both engines refuse direct sequence use before sending the statement. SQL Server also refuses `OPENQUERY`, `OPENROWSET`, `OPENDATASOURCE` and names with a server part. Its driver prepares on the client, so preparation does not rule out scripts. TiDB closes the connection after the statement because rollback does not release named locks or reset database session settings.

An explicit `run_query` request with `explain: "plain"` requires `engine.ReadOnlyPlanner`. Only SQL Server opts in. It checks one bare read before and after opening the agent session and again at execution. On one physical connection it begins a transaction, enables `SHOWPLAN_XML`, then submits the read only after setup succeeds. It scans one XML plan, not an ordinary query cursor. Cleanup has a separate deadline and disables `SHOWPLAN_XML` before rollback: otherwise SQL Server plans the rollback instead of running it. Uncertain setup, stop or cleanup discards the physical connection. This path never calls the editor's `RunPinned` or falls back to reading data.

Read-only mode does not prevent every side effect. Limit the target account's privileges for agent actions. Some MySQL statements, such as `CREATE TABLE`, implicitly commit, so the driver also checks that the statement is a read.

[What An Agent Can Still Change](agent-access.md) explains the last column in plain words, with how to prevent it. Keep both in step.

The table covers SQL in an agent action, not schema lookups. A confirmed stop means that the test checked cancellation, a deadline and closing against the target. A dash means no protected execution was tested.

| Engine | Version tested | Agent actions | Protection tested | Stop confirmed | What can still happen |
| --- | --- | --- | --- | --- | --- |
| PostgreSQL | 16 | Enabled | `BEGIN READ ONLY` | Yes | With permission, a function can take advisory locks, terminate another backend or write through `dblink`. |
| MySQL | 8.0.36 | Enabled | `START TRANSACTION READ ONLY` | Yes | A function can take a named lock or change an existing temporary table. |
| MariaDB | 11.4.14 | Enabled | `START TRANSACTION READ ONLY` | Yes | `GET_LOCK` takes a named lock. The server refuses sequence changes. |
| YugabyteDB | 2024.2.11.0 | Enabled | `BEGIN READ ONLY` | Yes | A function can change session defaults until rollback. The server refuses sequence changes. |
| SQLite | 3.51.3 | Enabled | `PRAGMA query_only` on one connection | Yes | `ATTACH` is possible outside the classifier. `query_only` alone does not block a second pragma that turns it off. |
| CockroachDB | 23.2.20 | Enabled | `BEGIN READ ONLY` | Yes | `set_config` can change session settings. It did not let the same statement write a table or sequence. Each subsequent statement starts its own read-only transaction. Since 25.1 this transaction does not stop a schema change, so for `run_query` only the statement check does. Reusable sessions turn that behavior off. |
| TiDB | 7.5.1 | Enabled | Statement checks and rollback | Yes | A view can change a sequence with `NEXTVAL` or `SETVAL`. `GET_LOCK` takes a named lock. |
| SQL Server | 2022 (16.0.4335.5) | Enabled | Statement checks and rollback | Yes | A view can advance a sequence on a linked server. A function can call an extended procedure. |
| Neon | — | Untested | — | — | No test account (SQLW-348). |
| Supabase | — | Untested | — | — | No test account (SQLW-348). |
| Oracle | 23.26.4 | Enabled | `SET TRANSACTION READ ONLY` | Yes, for a busy statement. One that waits, such as for a row lock, is not confirmed after 5 seconds. | A function with `PRAGMA AUTONOMOUS_TRANSACTION` saves its changes, also DDL and through a view. `NEXTVAL` advances a sequence. The classifier refuses a function inside the query (`WITH FUNCTION`), which could do the same without any object. |

The existing execution, cursor, export, and job methods refuse delegated principals. The static engine catalog and completion vocabulary do not return account or connection data. Before enabling an engine for delegated reads, verify read-only execution, cancellation and cleanup. Classification and a returned cancellation error do not prove that a target stopped. The revocation worker and database sessions must be in the same process for queued cleanup to reach them.

Background work uses an `access.Principal` with `access.CredentialJob` and is authorized again when the job runs.

`rbac.Service` in `internal/rbac` owns organization roles, organization role bindings, and the permission catalog. Listing and reading roles and policies require `policy:read`; creating, updating, and deleting roles and granting and revoking policies require `policy:modify`; the catalog requires only organization membership. It enforces the role and policy invariants: builtin roles are immutable, role scope is validated before creation and update, bindings are idempotent, the subject must belong to the organization, a role still bound cannot be deleted, granting or revoking a role carrying `org:delete` or `org:transfer_ownership` requires the actor to hold each of them, no custom role can gain either permission, removing one from a custom role requires the actor to hold it (permissions the role keeps are not re-checked; refusal is a 403 like on the grant path), and the last organization owner binding cannot be revoked. It emits `role.created`, `role.updated`, `role.deleted`, `policy.granted`, and `policy.revoked` audit events carrying ids and permission names only.

### Effective Permissions

`GET /api/v1/orgs/{org_slug}/permissions/effective` exposes effective permissions for UI capability gating.

Parameters:

- `resource_type`: defaults to `org`; accepts `org`, `workspace`, `environment`, and `connection`.
- `resource_id`: required for workspace, environment, and connection.

The API reuses the same enforcer data path as service authorization and returns deduplicated, sorted permission strings. It is an advisory UI helper only; services still enforce authorization server-side.

Typical UI usage:

- Fetch once per context page rather than making one API call per button or menu item.
- Check create actions on the parent container: `ws:create` at org, `env:create` at workspace, `conn:create` at workspace/environment.
- Check existing resource actions on the concrete resource: workspace actions at workspace, environment actions at environment, connection actions at connection.

The effective-permissions endpoint validates resource ownership. Missing or cross-org resources should behave as not found.

### Route Middleware And Service Authorization

Org-scoped routes use:

```text
authenticateV1 -> requireAccount -> orgScope -> workspacePath/environmentPath/connectionPath -> handler -> service
```

There are no permission or role middleware. Each service method resolves its target through `access.Requirer` (which enforces org and workspace membership and the hierarchy relationship between the ids) and applies the concrete permission for the resource. Role-like checks map to permissions rather than role names: owner-level actions require `org:transfer_ownership` or `org:delete`, administrator-level actions require `org:write`.

Workspace resolution requires the workspace to have `owner_type = "org"` and to belong to the path organization; other rows resolve as not found.

### Authorization Service Contract

Every exported method on the `Service` type of `query`, `catalog`, `files`, `exports`, `jobs`, `settings`, `orgs`, `rbac`, `identity`, and `keyrotation` takes `context.Context` and `access.Principal` as its first two parameters. The exemptions are listed with reasons in `authzExemptMethods` (`internal/architecture/authz_contract_test.go`), keyed by package and `Receiver.Method`:

- `files`: `ReapContentDeletionsOnce`, `RunContentDeletionReaper` (background reapers).
- `exports`: `RunJob` (derives the owner principal from the stored job input).
- `settings`: `Subscribe`, `Instance`, `EffectiveForOrg`, `EffectiveForWorkspace`, `RotateSMTPPassword` (startup wiring, settings read before a caller is known, limits on the caller's own requests, and a key-rotation stage that `keyrotation.Service` authorizes).
- `identity`: `Register`, `Login`, `Refresh`, `Logout`, `SignInEnabled`, `StartSession`, `Setup`, `SetupStatus` (the caller has no account or the submitted credential authenticates it).
- `orgs`: `OnSchemaCachePurged` (startup wiring), `GetInvitation`, `AcceptInvitation` (the invitation token is the credential).

Other exported receivers in these packages (operator adapters such as `files.ContentRotator` and `settings.SMTPRotation`) are outside the contract: `internal/web` receives only the `Service` types pinned in `bundle_test.go`, so they are reachable only from the composition root.

Authorization service packages may not import `internal/web`, `internal/app`, or `internal/profile`; `internal/services` may not import them either.

`Principal.InstanceAdmin` is set by the identity chain on every authenticated request from a stored lookup. Services that require instance administrator status check it through `access.RequireInstanceAdmin` (an account subject with the flag set) and do not query it.

### Key Rotation

`keyrotation.Service.Rotate(ctx, principal, Options)` re-encrypts connection secrets (including the legacy split), file content, and the SMTP password, and returns a counts-only `Report`. The `POST /api/v1/instance/encryption/rotate` endpoint passes the request principal; instance administrators are allowed. The `rotate-keys` command calls the same method with `keyrotation.OperatorPrincipal()`, a `CredentialLocal` principal with a zero subject that has no HTTP path to construction. Any other principal gets `access.ErrForbidden`. Rotation stages run through ports (`ConnectionRotator`, `FileRotator`, `SMTPRotator`) wired in `services.Build`.

### Scope And Discovery Rules

A connection is listable when the principal holds `conn:read` or any runtime permission (`conn:execute`, `conn:dql`, `conn:dml`, `conn:ddl`), defined once as `access.ListableConnectionPermissions`. Workspace and environment discovery propagated from connection bindings uses the same set plus `conn:create` (so a creator can reach the workspace and environment before any connection exists); `conn:update`, `conn:delete`, or `conn:reveal_secret` alone never lists anything. The permission catalog marks those three `requires: [conn:read]`; role editors warn without blocking.

Discovery uses parent/self/child semantics:

- Parent binding check asks: "Does the user have any permission on this parent that would make this child visible?"
- Self binding check asks: "Does the user have any permission directly on this resource?"
- Child binding check asks: "Does the user have any permission on a descendant that requires showing this parent as navigation context?"

For workspace discovery:

- Org/workspace bindings: `ws:*`, `env:*`, or `conn:*`
- Environment bindings: `env:*` or `conn:*`
- Connection bindings: `conn:*`

For environment discovery:

- Org/workspace/environment bindings: `env:*` or `conn:*`
- Connection bindings: `conn:*`

For connection discovery:

- Only `conn:*` applies.

Invalid role scope/resource combinations should be ignored defensively by discovery queries even if earlier API invariants fail.

The discovery queries intentionally check only permissions that make sense for the level being discovered. For example, connection discovery checks `conn:*` only. Workspace discovery can consider child-level environment/connection permissions because a user may need to see a workspace as navigation context to reach a permitted child.

Lists honor the same limits as the open path. Discovery skips bindings whose `expires_at` is at or before the current time and counts only permissions the principal's `Ceiling` admits (an empty ceiling lists nothing without querying), using the `access.DiscoveryScope` from `Requirer.DiscoveryScope`. `GetWorkspace` and `GetEnvironment` use the same scoped existence queries. When the composed policy evaluator is `access.Restricting` (edition policy decorators are installed), `catalog.ListConnections` rechecks each discovered connection for any of `access.ListableConnectionPermissions` through `access.FilterDiscovered`; with the plain enforcer the recheck is skipped. `catalog.ListDelegatedConnections` always checks each connection this way, because it starts from the grant and not from role bindings.

### Caching

The enforcer reads organization access rules, matching subjects and ancestry from the application database once per operation, or on every check outside one (see [Authorization Evaluation](#authorization-evaluation)), so a committed access change applies to the next operation in every process. `access.WithMemoryCache()` turns on a process-local TTL cache of the same data for when profiling shows a hot path; it is off by default. Cross-process invalidation of that cache goes through the invalidation port described below.

Memory cache categories:

- Organization access rules cache keyed by org ID.
- Matching subjects cache keyed by org ID/account ID.
- Ancestry cache keyed by resource type/resource ID.

Policy changes and member removal invalidate the organization access rules cache. Team membership changes and team deletion invalidate the matching subjects cache. Resource deletion invalidates ancestry cache when relevant. Each invalidation deletes locally first and then publishes on the `authz` topic.

### Cache Invalidation

`internal/platform/invalidate` defines the `Invalidator` port (`Publish(ctx, topic, key)`, `Subscribe(topic, fn)`) and an in-process `Memory` bus. `internal/app` builds one bus per process and passes it to the enforcer and `services.Deps`. Messages carry only a topic and a key. Delivery is best-effort: a publish error is logged at Warn and never fails the operation, and every cache keeps a TTL ceiling that heals a lost message.

| Topic | Publishers | Subscribers | TTL ceiling |
| --- | --- | --- | --- |
| `authz` | `access.MemoryAuthorizationCache` when `WithMemoryCache` is on (key `org:<id>`, `principals:<org>:<account>`, `ancestry:<type>:<id>`) | the same cache, in every process | 15 min |
| `schema`, `completion` | `schema.Navigator` on `Refresh`, `Invalidate`, and `PurgeConnection` (key `<connectionID>/<originID>`) | `schema.Navigator`; `schema` drops a connection's listings, objects, and relationships, `completion` drops its session scopes and decode memo | 15 min navigator memory and decode memo; 30 s session scopes |
| `instance_settings` | `settings.Service` on `UpdateInstance` and a re-sealing `RotateSMTPPassword` | `settings.Watcher` | 2 s poll |

Navigator messages carry a random per-instance origin id, and a navigator ignores its own origin so a self-delivered message does not wipe freshly loaded memory. An unparseable key clears the whole cache for that topic. Only topics with a subscriber are declared; authentication reads the database per request, and the optional enforcer memory cache is covered by `authz`. A future cache adds its topic together with its subscriber.

PostgreSQL LISTEN/NOTIFY and Redis implementations of `Invalidator` are future work (SQLW-164). Until then a multi-process deployment relies on the TTL ceilings above for cross-process convergence of `authz`, `schema`, and `completion`.

### Privileged Org Policy Grants

`policy:modify` permits policy management but does not automatically permit self-promotion to owner-level powers. Org role bindings that grant privileged owner-level permissions such as `org:delete` or `org:transfer_ownership` require the actor to already hold those permissions at that org. This prevents an administrator with policy management from binding themselves to `Owner`.

The hold-to-grant check covers only `org:delete` and `org:transfer_ownership`. Every other permission, including `conn:reveal_secret`, `conn:execute`, `ws:delete`, and `policy:modify` itself, can be granted by any actor holding `policy:modify` at the scope, whether or not the actor holds it. Within its scope, `policy:modify` is therefore equivalent to every non-owner permission: assign it only to principals trusted with all of them.

Org and workspace policy grants validate, authorize, and run the hold-to-grant check up front, then write the binding with `database.DB.GrantRoleChecked`. Its transaction repeats the subject, resource, and role checks under the driver `WriteLock` (PostgreSQL: `FOR KEY SHARE` on the organization row, then `FOR SHARE` on the org membership or team, the workspace, the environment or connection, and the role row; SQLite: plain reads). A grant of a role with owner-level permissions takes the `OrgOwners` lock (`FOR UPDATE` on the organization row) instead of `FOR KEY SHARE`, and checks the caller again; see [Taking Owner-Level Permissions](#taking-owner-level-permissions). Other grants do not take that lock, so they do not wait for each other. A subject or resource removed after the up-front checks answers `404` and writes nothing, and a role whose owner-level permission set changed answers `409` (`access.ErrRoleChanged`). Org member removal, team delete, workspace delete, and role delete take their row lock before deleting bindings or counting them, so a grant that commits first is removed or counted with them.

#### Owner-Level Permissions In Custom Roles

Only the builtin `Owner` role can give `org:delete` or `org:transfer_ownership` to someone. Whoever needs one of them is made an owner. Earlier versions let an owner put them in a custom role. Such a role keeps working, and no migration changes it.

For example, Kim has the old custom role "HR helper" with `org:transfer_ownership`. She keeps the permission. Ana, an owner, can no longer give that role to Ben.

| Change | Answer, also for an owner |
| --- | --- |
| Create a custom role with one of them, or add one to a custom role | `422` on `permissions` |
| Assign a custom role that has one, to an account, a team, or all members | `422` on `role_id`. A caller who does not hold the permission gets `403`, as before |
| Grant a role binding that exists and has not expired again | Success without effect. It gives nobody anything new, and its expiry stays as it is |
| Grant an expired role binding again | `422` on `role_id`, because it would give the permission back |
| Add someone to a team that has such a role | `422` on `account_id`. Adding someone who is already in the team succeeds without effect |
| Edit the name, the description, or other permissions of such a role | Allowed, as before |
| Remove the permission, revoke a role binding, delete the role | Allowed for a holder of the permission, as before. A role without bindings can be deleted by any holder of `policy:modify` |

One way remains for someone new to get such a permission: when an old role is bound to `org_members`, everyone who joins the organization gets it.

`access.OwnerLevelPermissions` is the single list, built from the catalog entries marked `OwnerOnly`. A role in an API response has `is_assignable: false` when it is such a custom role.

`GrantRoleChecked` decides about a grant in its write transaction, under the `OrgOwners` lock, so a binding that is revoked at the same moment does not count as existing. A role update is decided before the transaction. It is safe because the transaction writes only if the role still has the permissions that the decision was based on, and answers `409` otherwise. `AddTeamMember` checks the team's roles in its transaction without a lock: no concurrent change can give a team such a role, or such a permission to its role.

At each `serve` start, `reportOwnerLevelCustomRoles` in `internal/app` logs one warning with the id, name, and organization of each such role. It changes nothing, and a failed check does not stop the start.

#### Taking Owner-Level Permissions

The same rule applies in the other direction: nobody can take `org:delete` or `org:transfer_ownership` from someone else without holding it. For example, an Administrator cannot remove an Owner from the organization. The rule covers:

| Change | What it takes |
| --- | --- |
| Revoke a role assignment, or remove the permission from a custom role | What the role grants |
| Remove a member from the organization | What the member holds directly, through teams, and through roles bound to all members |
| Remove a member from a team | What the team's roles grant |
| Delete a team | What the team's roles grant, also when the team has no members |
| Change a member's built-in role | What the replaced roles grant and the new role does not |

Expired bindings count for nothing in the last four rows. The rule does not apply to what you take from yourself: leaving the organization or a team, or lowering your own role, needs the same permission as before. The last-owner rule still applies.

The first row is stricter, because it acts on the role assignment or the role itself: it needs the permission also when the role assignment has expired or is your own. You hold what your own role assignment grants until it is gone, so an owner can revoke it while another owner remains.

The application database makes the decision inside the write transaction (`internal/database/owner_permissions.go`), under the `OrgOwners` lock of the driver `WriteLock`. This covers every change in the table and every change that gives an owner-level permission: granting a role and making a member an owner. For example, Ana revokes Sam's Owner role at the moment when Sam revokes hers. The change that gets the lock second is refused, although its caller was still an owner when the request arrived. `rbac.Service` also checks the caller before the transaction, so most refusals never take the lock.

The transaction locks and reads each affected role, so a grant, a revoke, or a role update in progress is seen. The caller must hold each permission twice: by its role bindings at that moment, and by the `Requirer`, which also applies the credential ceiling and edition decorators. A refusal changes nothing, closes no database sessions, records `access.denied`, and answers `403`: `rbac.ErrPrivilegedPolicy`, or `access.ErrForbidden` for making a member an owner.

All these transactions take their locks in one order, so that they cannot deadlock on PostgreSQL:

1. The organization row. A change of owner-level permissions, any revoke, and deleting the organization take it `FOR UPDATE`, so only one of them runs at a time in an organization. Ordinary grants and role creation take it `FOR KEY SHARE`.
2. The rows that the change is about: the membership, team, workspace, or role binding.
3. The role rows.
4. Unique keys, such as a role name.

An ordinary role update starts at step 3 and must never need the organization row. It therefore writes the role row only once: PostgreSQL checks the foreign keys of a row again when one transaction updates it twice, and that check waits for step 1.

## Personal Spaces

Personal spaces were removed. The `/api/v1/me/workspaces` routes and the `personal_spaces_enabled` setting no longer exist. Migration 000047 deletes any remaining `owner_type = "space"` workspaces with their environments, connections, files, roles, and bindings. File content blobs of deleted personal-space files are not deleted: they stay under `objects/<workspace_id>/` in the file store, and the operator can remove directories whose workspace id no longer exists. `GET /api/v1/account` returns the current account; `GET /api/v1/me` was removed. Desktop uses the seeded local organization and normal org routes.

## Workspace Membership

Workspace membership is explicit:

- `workspace_members` stores direct account membership.
- `workspace_teams` stores team membership.
- Effective workspace users can include direct members and inherited team members.
- `workspace_members` is also a special role binding subject that can be bound to workspace, environment, or connection resources inside that workspace.

Being a workspace member does not automatically grant environment, connection, query, file, or policy access. The default `workspace_members -> Workspace Member` binding grants baseline `ws:read` only. Additional access must come from explicit policies.

The `workspace_members` subject can be bound to child resources, but only for resources inside that workspace. This allows policies like "all current and future workspace members can read this environment" without turning workspace membership itself into a broad implicit permission.

Cross-org and cross-workspace boundaries must be enforced when creating workspace membership and when binding `workspace_members` to child resources.

## Query Execution And Database Sessions

`internal/engine` is for external data-system integrations. It is separate from
`internal/database`, which stores SQLWarden's own data in the application database. Current
engines target SQL databases, but the package name does not constrain future
integrations to relational systems.

Implemented engines:

- PostgreSQL
- MySQL
- SQLite
- SQL Server
- Oracle
- MariaDB
- TiDB
- CockroachDB
- YugabyteDB
- Neon
- Supabase

Bringing a new engine to capability parity is a fixed checklist; see
`docs/adding-a-database-engine.md`.

Each engine registers through the `engine` registry and advertises implemented capabilities. Current capability packages include:

- `metadata`: cheap catalog listing and on-demand object detail.
- `classifier`: query kind classification used for RBAC decisions.
- `parser`: strict SQL parsing with opaque ASTs and normalized statement spans.
- `rewriter`: query rewrite surface for future pagination/export behavior.
- `completion`: completion interfaces, requests, results, and vocabulary; `completion/core` holds the shared algorithms and metadata resolution.
- `cursor`: forward-only query result paging over a database session.

`internal/engine/result` holds the normalized result set types that every engine returns. The execute and cursor routes encode them, and `internal/web` names them through the `internal/query` aliases (`ResultSet`, `ResultColumn`, `ResultRow`).

Each concrete engine keeps optional capability implementations in separate
files alongside its driver. PostgreSQL and MySQL implement strict parsing and
AST classification with Omni. SQLite implements `parser`, `classifier`, `safety`,
and `completion` via `github.com/rqlite/sql` and the `completion/core/sqlite`
boundary; `rewriter` remains unimplemented. Capabilities are derived from the
interfaces the engine actually implements, so unimplemented capabilities remain
false instead of being backed by placeholder methods.

PostgreSQL and MySQL completion use the SQLWarden-owned
`internal/engine/completion/core` boundary, adapted from Bytebase's
MIT-licensed completion design. Omni supplies grammar candidates and
PostgreSQL parser-native scope snapshots. Until Omni exposes the equivalent
MySQL scope API, the MySQL adapter owns its isolated reference collector.
SQLite completion uses the same `completion/core` boundary; rqlite/sql supplies
the scanner from which cursor intent is derived (no ANTLR candidate collector),
and names resolve from the SQLWarden metadata index.
All dialects resolve semantic candidates through a `metadata.CompletionView`,
an immutable snapshot of the navigator cache adapted by `completion/core`'s
`SchemaResolver`; no completer opens or queries a live connection. When the
resolver needs a folder that is not cached (the tables of a referenced schema,
the columns of a referenced relation), it records a `metadata.Demand` instead
of guessing. Engine adapters map completion candidates into the stable
`completion.Suggestion` API and rank them with the shared `completion.KindScore`
table, so every dialect orders relations before other objects and then sorts
by name. SQL Server completion combines Omni MSSQL keyword and type candidates
with object names resolved from `mssqlparser.CollectCompletion` intent and
scope by the `completion/core/mssql` adapter, since Omni's MSSQL completer
resolves no catalog names. Unqualified names follow the navigator grammar's
`Tree.FallbackScopes` (`dbo` for SQL Server): the default scope is searched
first and shadows later scopes. Table-valued functions are recognised by a
`returns_table` listing attribute, so routine listings cached before that
attribute existed offer them as scalar functions until refreshed. This
boundary allows more resolution to move into Omni later without changing
metadata storage or the editor protocol.

### Execution

`internal/execution` owns every database session. Handlers, jobs,
and the schema navigator reach target databases only through its interfaces and
never import `internal/connection`. `internal/architecture` enforces that
`internal/connection` is imported in production code only by `internal/execution`
and `internal/credentials` (which aliases the connection package's SSH types),
that no other package under `internal/execution` imports it, that
`internal/files` and `internal/jobs` import nothing under `internal/execution`,
and that `internal/web` imports neither it nor the engine, schema, completion,
database, or encrypt packages.

The contract is a set of narrow interfaces composed into `Runtime`:

- `Sessions`: open, get, list, close.
- `Queries`: query, fetch, close cursor, execute, cancel, stream.
- `Transactions`: status, set mode, commit, rollback.
- `Metadata`: load children, inspect objects/relationships/definitions, current scope.
- `Capabilities`: session capabilities and DDL application.
- `Revoker`: count and revoke sessions by connection, workspace account, org account, or grant. See [Opening And Closing Database Sessions](#opening-and-closing-database-sessions).
- `Prober`: connect and ping a target, then run a callback against a short-lived inspector.
- `TargetPolicy`: vets a driver and the resolved DSN before any connection attempt.

`LocalRuntime` is the in-process implementation and the only code that wraps
`connection.Manager`. `internal/execution/executiontest` holds the shared
contract suite that any implementation must pass.
`internal/execution/resultstream` formats the rows behind `Runtime.Stream`: it
reads engine cursor pages from the driver it is given, writes CSV, and enforces
the byte limit. It opens no session and performs no authorization.

Rules every implementation follows:

- Every operation takes a `Scope`, which is never empty. A scope with a grant always gets a private session, which neither the account's own scope nor another grant can reach. Sessions and cursors owned by another scope and ids that do not exist are indistinguishable to the caller.
- Operations are keyed by opaque session and cursor ids. Request contexts bound only the single operation, never the lifetime of a session or cursor.
- Failures map to stable codes: `session_not_found`, `cursor_lost`, `transaction_lost`, `execution_outcome_unknown`, and `limit_exceeded`. A statement is never retried automatically, because the outcome of a statement that was in flight when the session was lost is unknown.
- Credentials arrive through the `credentials.Provider` seam, which resolves a connection's driver, DSN, TLS settings, and SSH tunnel settings from its structured storage (see Connection Credentials). Background exports go through the same path, so they honor the connection's stored TLS and SSH settings.

Schema access has two modes over the same inspector. `schema.Navigator` is the
cached, persisted navigator used by interactive routes and applies its cache
policy. `schema.Live`, built with `execution.NewLive`, reads straight from the
target through a session with no cache, for callers that need current catalog
state.

CockroachDB can commit an open transaction before a schema change, and version
25.4 does so by default. Its `BeginTx` turns `autocommit_before_ddl` off for
that transaction only. This prevents the schema change from committing earlier
statements before the user requests a commit. Auto-commit mode keeps the
server's setting. The driver leaves versions without the setting unchanged.
If it cannot turn off an available setting, it rolls back the new transaction
and reports the setup error. CockroachDB can refuse schema changes inside a
transaction, including under `READ COMMITTED`. If a refusal also prevents
savepoint recovery, SQLWarden rolls back the transaction. Some schema changes
fail only at commit: for example, the target can save row changes and report a
unique-index error. An error from commit is not proof of rollback.

`internal/query.Service` is the authorization boundary for interactive query behavior. It connects and disconnects database sessions; classifies SQL and checks the per-class `conn:dql`, `conn:dml`, `conn:ddl`, or `conn:execute` permission before execution; starts, fetches, and closes cursors; reports and changes transaction state; lists and revokes workspace sessions; and owns query history and favorites. Every exported request-facing method takes a context and `access.Principal` and authorizes within the method before reaching settings, storage, classifiers, or the execution runtime.

Session revocation runs through the services (`orgs`, `catalog`, `rbac`) using
`revocation.Revoke` in `internal/revocation` over the one `queuedRevoker` built
in `internal/services`. It is called only after the access change has committed
in the database, with the caller's cancellation detached. Every access-removal
path revokes: org member removal and org delete, team member removal and team
delete, a member role change that drops permissions, workspace member and team
removal, workspace delete, connection delete, a forced connection update, a
connection change from `open` to `restricted`, an update that drops permissions
from a role (every binding of the role), and org and workspace policy
revocation. A revoked role binding closes the
subject's sessions in the binding's scope (the org for an org binding, else the
binding's workspace; a team's members individually); a group subject
(`org_members`, `workspace_members`) closes every session on the connections
inside the binding's resource. Whether the subject keeps access through another
binding is not evaluated; a session that still may connect reconnects.

`revocation.Revoke` works on up to 16 targets at a time, so a session that is slow
to close does not keep the sessions of other accounts open. It returns when the
sessions have ended, including sessions that were already closing for another
reason. After 30 seconds it reports the slow ones as pending
(`execution.ErrStillClosing`). They can no longer be used and close without a
retry, because a retry would end the sessions that were opened since.

If revocation fails, the outcome is unchanged and a `session_revoke` job is
enqueued with `EnqueueSingleton` (keyed by the revoke kind and ids) and up to 5
attempts. The service returns a `revocation.Status`; when any revocation is
pending (still closing, queued for retry, or failed with no retry queued, which is logged at
Error), the route answers `202 Accepted` with
`{"session_revocation":{"status":"pending"}}` instead of the usual empty `204`.
An update keeps the record in its body and answers `202` instead of `200`.
Retries only help when the jobs worker shares the API process, because sessions
are process-local; a split API/jobs deployment needs a cross-process runtime
(SQLW-164). See Process Kinds And Runtime.

Database sessions are implemented by `internal/connection`, which works as follows:

- Sessions are keyed by account and connection.
- Session IDs are passed through `X-Warden-Session`.
- Queries on a database session are serialized.
- Sessions that have been idle for 30 minutes are closed. A session that is running a statement is not idle, and its idle time starts again when the statement ends.
- Foreground query cancellation is supported via request context cancellation (see Statement Cancellation).
- Backend session sync lets the editor show connected state across same-browser windows.
- The editor keeps the user from losing sight of an open transaction:
  - The browser stores only the database session id. After a reload, the editor reads the transaction of every database session in the workspace from the server, so the user still sees it and can commit or roll back. Windows share transaction state through `storeSync`.
  - Closing the last editor tab of a connection with an open transaction asks for Commit, Roll back, or Cancel (`useTabCloseGuard`), once per connection. "Last" counts every pane and every window of the same browser: `otherWindows` asks the other windows for their tabs and waits 250 ms. A window that does not answer counts as closed, so the user is asked once too often rather than not at all. Deleting a file, saving a console as a file, and switching a tab to another connection use the same guard. A switch affects only the window it is made in, so the same console in another window still counts.
  - Closing or reloading the page while a transaction is open shows the browser's own warning.
- Closing an editor tab closes its half-read cursors (`closedTabResults`), however the tab was closed. The results of a file that is still open in another window are left alone. A console closes in every window at once.

#### Opening And Closing Database Sessions

One `connection.Manager` serves every user of the process. A slow or dead
database may only affect the people who use it, so `Manager.mu` guards the maps
of sessions and is held for map work only. It is never held during a connect, a
close, an SSH tunnel teardown, a hook, or a wait for a session.
`internal/connection/isolation_test.go` checks this for opening and for every way
to end a session. It fails for a new `Remove...` method that it does not cover.

Opening:

- A caller first registers its request (`Manager.Begin`), before it reads the connection's settings. The connect then runs as an attempt on its own goroutine.
- Two simultaneous editor connects of one account to one connection wait for the same attempt and share its session. Connects of others do not wait.
- The attempt is cancelled when nobody waits for it any more, not when the request that started it ends. Each caller can leave at once, also when the driver does not react. A failed or panicking connect gives every caller the error and is not remembered.
- An SSH handshake ends with the connect timeout, also when the bastion accepts the connection and then says nothing.

Closing:

- A session is first unlinked under the lock and then closed outside it. Once unlinked it is not counted as active and cannot be found, listed, or reused, and work that was waiting for it does not start (`ErrSessionClosed`, answered as 410). A user who reconnects gets a new session.
- One operation closes up to 32 sessions at a time and first interrupts the statements of all of them. A user's disconnect returns when that session has ended, so that nobody believes a connection to be free that is still busy. A cancel that discards the session does not wait (`RemoveInBackground`).
- While 3 editor or 3 export sessions of one account on one connection are closing (`MaxClosingSessions`), the account cannot open another of the same kind there. Otherwise a user of an engine that cannot interrupt a statement could fill the target with connections by cancelling and connecting again. Editor and export sessions count separately. Agent sessions use only the agent session limits. This check gates new opens; it does not cap how many sessions can begin closing at once. `Open` returns `ErrTooManyClosing`. A browser connect returns 409 `too_many_closing_sessions`. A background export fails with the same code and does not retry automatically. Reusing an open session and joining a connect in flight stay possible. A connect that finishes after its callers have left or were stopped counts towards its own kind while its session is being closed. Such a session was never in use, so revocations do not wait for it, and it does not delay or trigger the connection-empty hook.
- The connection-empty hook runs when no previously linked session of the connection is open or closing.
- Shutdown refuses new sessions, stops the connects in flight, and returns when every session and connect has ended.

Revocation during an open:

- `RevokeConnection`, `RevokeWorkspaceAccount`, `RevokeOrgAccount`, and `RevokeGrant` also stop matching requests and attempts. Their callers get `ErrOpenRevoked` at once. A connect that finishes later is closed and never becomes a session, so none can appear after the revocation has returned.
- `query.Service.Connect` then authorizes again and starts over, at most three times. The user gets a session with the current settings, or the usual 403 or 404.
- A revocation between the authorization and `Runtime.Open` finds nothing to stop. `Connect` compares `RevocationCount` from before and after, and authorizes again when it changed. A background export always authorizes again after it opened its session.
- Services drop the cached access before they revoke. Otherwise the account could connect again on the old access while a slow session closes.
- `CountForConnection` counts the accounts that have a session or are opening one in this process. It includes private sessions, even unlisted background exports. A connection update that moves the target is refused with `ErrActiveSessions` while someone connects or exports in the API process. After the commit the update counts again and closes sessions that began to open after the check, also without `force`, because they can still use the old settings.

#### Statement Cancellation

A cancel stops only the running statement. The database session and any open
manual transaction survive it.

- Each engine opts in through the `cancel.StatementCanceler` capability in `internal/engine/cancel`. `StatementContext` derives the context one statement runs under, and a done context interrupts only that statement, also while its rows are being read. Its `release` function reports whether the target is known to have stopped an interrupted statement. There is no shared driver switch: an engine without the capability gets the fallback below.
- PostgreSQL, and the engines that embed its driver, replaces pgx's default context handling (which closes the connection) with a protocol cancel request. The server fails the statement with SQLSTATE 57014 and keeps the backend. Through an SSH tunnel the cancel request is dialed to the configured host and port through the tunnel. If the statement has not stopped 5 seconds after the cancel, the socket deadline closes the connection, and the stop is not confirmed.
- MySQL, and the engines that embed its driver, runs a statement on a context detached from the request, because the driver's own reaction to a done context closes the network connection and leaves the statement running on the server. A cancel issues `KILL QUERY` for the statement's server connection from another pooled connection. Outside a transaction the statement is pinned to one pooled connection so that its server connection id is known. If the statement does not answer, SQLWarden repeats the kill and checks `information_schema.PROCESSLIST`. It keeps waiting while the server is busy, even during a long undo. A missing entry does not mean idle: TiDB may list only one node. If the server stays idle (`Sleep`) for 5 seconds without an answer, or the kill cannot be sent, the driver closes the connection and the stop is not confirmed. An agent action on MySQL, MariaDB or TiDB gives the final `ROLLBACK` its own 5-second limit.
- SQLite uses `sqlite3_interrupt`. The driver itself interrupts only until the first row, so SQLWarden also interrupts the connection while later rows are read. SQLite rolls back the whole transaction when an `INSERT`, `UPDATE`, or `DELETE` inside it is interrupted; an interrupted read aborts only the statement. The session then reports the transaction as closed.
- SQL Server uses the driver's own reaction to a done context: go-mssqldb sends an attention, which stops only the running request, and reads up to the server's confirmation, so the attention cannot hit a later statement. go-mssqldb waits for that confirmation without a limit, so SQLWarden closes the connection if there is none after 5 seconds, and the stop is not confirmed.
  - While `XACT_ABORT` is on, SQL Server rolls back the whole transaction when it stops a statement. The engine reads the setting with every savepoint. A cancel by the user still stops the statement, and the session then reports the transaction as closed. SQLWarden's own stops, such as closing a half-read result, let the statement run to its end instead. The user's setting is never changed.
  - go-mssqldb also stops the request when its rows are closed early. The engine therefore first reads the rest of a statement that is not a pure read, so that an `INSERT`, `UPDATE`, or `DELETE` that returns rows is kept. A pure read is stopped on every early close, also where the table below says that the rest is read. That undoes nothing, because a function in a T-SQL `SELECT` cannot change data.
- Oracle uses go-ora's own break, which the server answers with ORA-01013. go-ora sends it only until the first rows arrive and does not export it otherwise, so the engine reads the driver's session by reflection. `TestSessionOfMatchesGoOra` fails when an upgrade of go-ora changes that field. Without it, a cancel closes the connection at once, and the stop is not confirmed.
  - go-ora gets every network connection as a `wire`, also through a tunnel and below TLS. A break is sent only while the driver waits in `Read`. This orders it with the driver's own reads, which are not safe for concurrent use. After the connect, go-ora never gets a context that can end, because it would send breaks of its own. The break is repeated every 250 ms.
  - A break that arrives after its statement would stop the next one. After a break the engine therefore runs `SELECT :1 FROM DUAL` on the same connection until it answers with its own argument. This does not touch the transaction. An answer of another call, another error, or none within 5 seconds closes the connection.
  - The server notices a break only while it works. A statement that waits, such as for a row lock or in `DBMS_SESSION.SLEEP`, notices it when the wait ends. After 5 seconds the engine closes the connection, the stop is not confirmed, and an open transaction is lost. The server keeps the statement and the locks of the transaction until the wait ends. Out-of-band breaks (`ENABLE_OOB`) would stop a wait, but TLS, tunnels, and proxies such as Docker's published port do not carry them. Once they are negotiated, a statement there cannot be stopped at all, so they are not used.
  - A call outside a statement, such as a catalog query for the editor, loses its connection when it is cancelled.
- `connection.Session` registers each running statement so `CancelStatement` can interrupt it without waiting for the session lock, and reports an interrupt it caused as `connection.ErrStatementCanceled`, which wraps `context.Canceled`. In manual commit mode the interrupted statement's savepoint is rolled back on a context detached from the request and bounded by a timeout, so the rest of the transaction stays usable. Closing or revoking a session interrupts its running statement first.
- The setup steps and the plan query of an explain share one cancellation. A cancel during setup stops the running step and skips the rest, including the plan query. An explain run inside a user's open transaction is wrapped in a savepoint and rolled back to it on failure or cancel, so an interrupted EXPLAIN does not abort the transaction. The plan's teardown also runs after a cancel, on a context detached from the request, because a setting such as SQL Server's `SHOWPLAN_XML` would otherwise make later statements return plans instead of running.
- `Runtime.Cancel` interrupts the session's running statement and keeps the session; cancelling an idle session is a no-op. For a driver without the capability, Cancel discards the session of a running statement, and a statement interrupted by request cancellation also discards it, because the connection's state is unknown. Cancelling an unknown or foreign session is always a no-op.
- A cursor's statement lives until the cursor is closed and is detached from the request that opened it, so a request that simply ends does not affect later pages. While a page is read, including the first, the cursor is tied to that request and registered with the session, so an aborted request or `CancelStatement` interrupts it. An interrupted or failed read ends the cursor, and later fetches report `cursor_lost`. In manual commit mode its savepoint is rolled back. A cancel leaves a cursor that is not being read alone. Closing or revoking a session interrupts its idle cursors too.
- Closing a cursor before its result was read to the end either interrupts its statement or reads the remaining rows first, which can take as long as the query itself. An interrupt undoes what a `SELECT` changed through a function:

  | What closes the cursor | Auto-commit mode | Open manual transaction |
  | --- | --- | --- |
  | The close route: the user closes the result or its last editor tab | Interrupts, also during a fetch | Interrupts, also during a fetch |
  | Another statement or an explain | Does not apply | Interrupts, also during a fetch |
  | Commit | Does not apply | Interrupts, also during a fetch |
  | Rollback | Reads the rest | Interrupts, also during a fetch |
  | The idle reaper (30 minutes) | Interrupts | Reads the rest, so that nobody commits a transaction from which a statement was silently undone |
  | Closing or revoking the session | Interrupts | Interrupts, and the transaction is rolled back |

  A commit or statement goes on after the stop, and the earlier changes in the transaction stay.
- Except when the session closes, an interrupt on close needs the engine's `cancel.StatementCanceler`, a statement that the engine's own classifier reports as `dql`, and, inside a transaction, savepoints. An `INSERT`, `UPDATE`, or `DELETE` that returns rows is thus never undone by closing its result, and on SQLite, where interrupting a write rolls back the whole transaction, such a write is never interrupted. An engine without the capability closes the rows without an interrupt, waits for a running fetch to end, and keeps its session and transaction.
- `Session.CloseCursor` interrupts without waiting for the session lock. Every close returns after the target stopped the statement or the driver gave up, so the interrupt cannot hit a later statement on the same connection. In manual commit mode the session then sets a savepoint. If the transaction refuses that because the interrupt aborted it, the transaction returns to the cursor's savepoint, which keeps the earlier changes. If the statement had already finished, its changes stay.
- Oracle produces rows only while a fetch runs, so a half-read result that nobody reads has nothing to stop.
- Stopping a cursor must not cost its transaction. The interrupt therefore carries a `cancel.Gently` cause: a driver that gets no answer keeps the connection and waits or repeats the interrupt, instead of closing the connection after 5 seconds as for a cancel by the user. The statement may then run to its end. This ends when the session is closed or the transaction is rolled back.
- Work that waits for a cursor to end (a statement, an explain, a commit, or a rollback) does not start until then. `Runtime.Cancel` and the end of the request end that wait with `ErrNotStarted`: nothing was changed, and the session, its transaction, and the cursor's statement are kept, also for an engine without the capability. A commit or rollback whose request ended before it started does not take effect. The web layer answers 499 `query_cancelled`.
- A cursor that another statement or a commit stopped says so. A transaction status lists the most recent ones in `stopped_cursors` (`query_cursor_id`, and `stopped_by` as `statement` or `commit`), so the response of the work that stopped them already reports them. A later fetch answers 410 `query_cursor_unavailable` with `details.stopped_by`. The editor keeps the loaded rows and shows "Stopped because you ran another statement" or "Stopped by the commit".
- An interrupted statement that the target is not known to have stopped carries `ErrStopUnconfirmed`. The web layer answers 499 in both cases, with the code `query_cancelled` when the stop is confirmed and `query_cancel_unconfirmed` when the statement may still be running.
- The editor sends the cancel route and keeps the statement's own request open to learn the outcome. It repeats the cancel every second, because a cancel that arrives before the statement starts has no effect, and aborts the request after 8 seconds. It says "Query cancelled" only for a confirmed stop or a statement that was never sent.
- An interrupted write maps to `execution_outcome_unknown`, which the web layer reports as HTTP 499. An interrupted read passes the context error through.
- `POST .../connections/{id}/session/cancel` with the `X-Warden-Session` header calls `query.Service.CancelStatement`, which reaches `Runtime.Cancel` in the caller's own scope, so only the session owner can cancel its statement; another account's session id is a no-op. Like disconnect it needs no connection permission. It answers 204 and the interrupted request fails on its own. Aborting the request also cancels its statement through request context cancellation.

**What else a cancel ended.** `execution.InterruptedError` wraps the error of an
interrupted statement or fetch when more than the statement ended:
`SessionClosed`, and `TransactionRolledBack` for a transaction from before the
statement. A statement that began the transaction itself had nothing else to
lose, so it reports no rollback. Both facts come from the state of the session
before and after the statement, never from the engine's name. The 499 answer
carries them as `details.session_closed` and `details.transaction_rolled_back`,
which are left out when false. An aborted request has no answer, so the editor
then compares the transaction status with the one it knew.

**The question before a cancel.** The editor asks first when cancelling can
roll back uncommitted changes.

- The transaction status has `cancel_discards_changes`. It is true when the open transaction can hold changes and the driver either lacks `cancel.StatementCanceler` or implements `cancel.WaitingStatementCancelRisk`. `connection.Session` sets it after a successful statement that the engine's classifier does not report as `dql`. A failed statement changed nothing. DDL clears it on an engine that commits on DDL (`transaction.DDLCommitter`). An unknown statement counts as a change. The user is thus asked once too often rather than not at all, and the question does not name a number: `pending_statements` also counts reads.
- Only Oracle implements `cancel.WaitingStatementCancelRisk`. It can miss an interrupt while waiting for a row lock. If Oracle does not answer within 5 seconds, the driver closes the connection and the transaction is lost. The database session stays usable. Other drivers with `cancel.StatementCanceler` do not prompt.
- `useCancelQuestion` asks for the toolbar's Cancel, and `useTabCloseGuard` for a tab that closes with a running query. The query runs on meanwhile. When it ends first, the question closes and nothing is cancelled. A script counts as one query.
- Nothing is asked for the Cancel of a commit or rollback, or while a statement only waits for another result, because those lose nothing. When the last tab of a connection closes, the question about the transaction comes first and usually makes this one needless.
- Leaving the editor inside the app cannot ask, so such a query is not aborted there. A tab that another window closes stays open while cancelling its query can cost changes.
- A statement can finish just before its cancel arrives. `Runtime.Cancel` therefore keeps an idle session on every engine.

**After the session closed.** The editor forgets the session but remembers that
it was in manual commit mode. A new session starts in auto-commit mode, so
`ensureSession` refuses the next statement with `TransactionSessionLostError`
until the user has connected again. The Connect button clears that memory.

**Abandoned calls.** A driver without the capability can ignore a cancel for
minutes. `connection.Detached` runs each query, execution, and fetch of such a
driver on its own goroutine and returns as soon as the request ends or the
session starts to close.

- The abandoned call keeps its goroutine, and only it and the closing session use what it touches: rows, cursor, and driver. Its result is dropped. The caller gets `ErrStopUnconfirmed`, and an execution also `execution_outcome_unknown`.
- An atomic state decides whether the call had started. One that still waited for the session never starts. It gets `ErrNotStarted`, or `ErrSessionClosed` when the session is closing.
- The session waits for its calls before it rolls back and closes the driver, so the open transaction can hold locks on the target until then. Revocation and shutdown wait for that end as before.
- A panic reaches the caller, or `SetOnCloseFailure` when nobody waits any more.
- Engines with the capability do not use this. Their caller waits for the confirmed stop.
- Exports are not detached, because an abandoned export would go on writing into the response. A cancelled commit or rollback that has started also completes.

The `executiontest` contract suite runs against SQLite, PostgreSQL, MySQL, SQL Server, and, in the Oracle integration tests, Oracle over TCP, an SSH tunnel, and TLS. CockroachDB reuses the PostgreSQL driver and is covered by driver-level tests that cancel a statement inside a transaction and a cursor; it does not run the runtime contract suite. It
checks that a cancel, through the request context or through `Runtime.Cancel`,
stops buffered queries, cursor opens, first pages, and fetches in both
transaction modes. It asks PostgreSQL, MySQL, SQL Server, and Oracle themselves whether the statement
still runs, and it checks that the session, an open transaction, and a commit
afterwards still work. It makes the same checks for closing a half-read cursor,
also when another statement, an explain, or a commit closes it, and checks that a write that returns rows is kept. It also cancels short and long
statements at many different moments and checks that no cancel hits the next
statement. Test drivers cover the fallback for engines without the capability.
Oracle does not run the check that a cancel ends the wait for a lock.
Driver-level tests cancel a cursor on MariaDB, TiDB, and
YugabyteDB. The suite also covers the `Revoker`, `Stream`, and
`limit_exceeded` behavior.

Interactive query execution has two server APIs:

- `POST .../query` executes a query and returns one bounded result set. For DQL/select-style queries, clients can request cursor use; when the engine supports cursor-backed results, the response can include `query_cursor_id`, `page_size`, and `exhausted`.
- `POST .../query-cursors` starts a cursor-backed query cursor and returns the first page.
- `POST .../query-cursors/{query_cursor_id}/fetch` fetches the next page.
- `DELETE .../query-cursors/{query_cursor_id}` closes the cursor-backed query cursor.

HTTP query cursors are in-memory and process-local. They are tied to the authenticated account, route context, database session, workspace, environment when present, and connection. They must not be treated as durable query history. Server restart, database session removal, cursor close, exhaustion, or idle reaping makes the query cursor unavailable and clients should run the query again.

Query-cursor authorization uses the same SQL classification as direct query execution. `conn:execute` can run any query class. Otherwise `conn:dql`, `conn:dml`, or `conn:ddl` is required based on the query. Authorization is checked when the query cursor is opened, and fetch checks that the principal still holds a runtime query permission without reclassifying the already-open SQL text. Close validates route scope and live parent session ownership without requiring a query permission.

The initial response and each fetch page apply `query.max_result_rows` and `query.max_result_bytes`. Page boundaries are not truncation; `exhausted=false` means more rows can be fetched. Byte-limit truncation is reported on the page and the cursor remains available when more rows exist.

The default cursor implementation wraps `database/sql.Rows` and scans only the requested page. Driver integration tests for PostgreSQL and MySQL assert that fetching a small page from a large generated result does not grow Go heap in proportion to the full logical result set. Add the same materialization guard test whenever a new engine advertises cursor support.

Operational logs cover query classification, permission denial, cursor opening, initial page return, fetch, close, cancellation (whether the session was kept and whether the driver supports statement cancel), fallback to buffered query, and unavailable cursor reasons. Logs intentionally omit SQL text, DSNs, bind parameters, and row values.

Future phases:

- Background query runs with their own serialized DB session.
- Query-run listing/observability.
- Admin cancellation.
- WebSocket updates for query state.

## Connection Credentials

### Storage

A `connections` row stores structured, non-secret settings in JSON columns:

- `params`: engine fields such as host, port, database, and username. Keys are the non-secret fields of the engine's `ConnectionSpec`.
- `tls_config`: TLS mode, server name, CA PEM, and client certificate PEM.
- `ssh_config`: tunnel host, port, user, auth method, and host-key settings.

Secret values live one per row in `connection_secrets`, keyed by `(connection_id, name)` with `source`, `value_encrypted`, `key_id`, and `updated_at`. Rows cascade with the connection. The stable secret names are `password`, `ssh_password`, `ssh_private_key`, `ssh_passphrase`, and `tls_client_key`. `source` is `stored` for values SQLWarden encrypts itself and `reference` for values a provider manages elsewhere.

The legacy `dsn_encrypted`, `tls_config_encrypted`, and `ssh_config_encrypted` columns are nullable and remain only so startup conversion can split pre-structured rows into the structured form. After the split, the legacy columns are cleared. Outside conversion, their presence only marks a row as needing re-entry; their values are never read.

### Engine Connection Specs

Each engine implements `engine.ConnectionSpec` on its driver: `Fields()` describes the accepted parameters and secrets, `BuildDSN` assembles the driver DSN from params and secrets, and `ParseDSN` converts a legacy DSN into params and secrets. `ParseDSN` rejects unmodeled DSN parameters so rotation cannot silently discard connection behavior. Engines whose DSN carries a native TLS mode also implement `engine.LegacyTLSMapper`, which maps that value to the structured TLS mode during the split. `engine.ConnectionSpecFor` resolves a spec by driver name.

PostgreSQL and its wire-compatible variants use host, port, database, username, and a password secret. Their legacy parser accepts both `postgres://` URIs and libpq keyword strings, and rejects an empty username, multiple hosts, and Unix socket hosts. PostgreSQL TLS modes are `disable`, `prefer`, `require`, `verify-ca`, and `verify-full`; only `prefer` keeps a plaintext fallback, and legacy `allow` maps to `prefer`. MySQL, MariaDB, and TiDB use host, port, optional database, username, and a password secret. SQL Server follows the same shape. Oracle uses host, port, `serviceName`, username, and a password secret. SQLite uses a single `path` field with no secrets. Structured TLS settings are the only source of TLS configuration; `BuildDSN` ignores any native TLS mode.

`GET /api/v1/engines/{driver}/connection-fields` returns the spec's fields so clients render connection forms from the backend. An unknown driver returns 404.

### Ports

`internal/credentials` is the only package that reads or writes connection secret values. Runtimes, handlers, and exports never touch `connection_secrets` or the legacy columns directly.

- `Provider` combines `Resolve`, `Reveal`, and `Describe`. `Resolve` returns the driver, default scope, finished DSN, SSH config, and TLS config for a `ConnectionRef` (org, workspace, connection). A ref whose workspace or organization does not own the connection resolves as not found. `Describe` returns a `SecretState` (`set` and `source`) per secret name and never a value. `Reveal` returns one stored value.
- `Writer` provides `Set` and `Clear` for a single secret. A `TransactionalWriter` also provides `WithStore`, which returns a writer bound to a given `Store` (such as a metadata transaction) and leaves the receiver unchanged.
- `Sealer` seals new plaintext and opens ciphertext. The built-in sealer wraps the application keyring and records the primary key id with each value.
- `RevealPolicy` decides whether the product profile permits reveal. It does not authorize the caller.
- `Credentials` redacts itself in JSON, `fmt` verbs, and structured logs.

`EncryptedColumnProvider` is the only built-in provider. It implements `Provider` and `TransactionalWriter` over the metadata store and a `Sealer`. A provider that sources a secret elsewhere reports it with `source: reference`, which makes it non-revealable. `internal/credentials/credentialstest` holds the contract suite every provider must pass, and `RunTransactionalWriterContract` for transactional writers.

`catalog.Service` in `internal/catalog` owns connection create, read, update, delete, test, and secret reveal. It authorizes against the policy evaluator, validates params against the engine spec, and drives the `Writer`. Handlers translate its results and errors to HTTP and do not read or write secrets themselves. `GET` connection responses carry `params`, `tls_config`, `ssh_config`, and a `secrets` map of `{set, source, revealable}` per name. They never carry a secret value.

`catalog.Service` also owns workspace and environment CRUD and workspace member and team management. Each method authorizes through the `Requirer` with the permission its route enforces. Workspace creation inserts the hierarchy rows and seeds the builtin roles in one transaction. Workspace and environment deletes invalidate cached ancestry. Added workspace members must already be org members. Member and team removals revoke the affected database sessions through the revoker, which queues a retry when revocation fails.

A connection update that moves the target (params, TLS or SSH configuration, or the password, TLS client key, or any SSH secret, even when the stored configuration is unchanged) or its default scope while database sessions are open or being opened is refused with `ErrActiveSessions` unless `force` is set, and then closes those sessions. The stored schema cache and the navigator's in-memory state for the connection are purged only after the update committed (a target change or newly disabled snapshots); a rejected or failed update leaves both in place. Connection delete purges the navigator's state for the connection and revokes its sessions.

Connection create writes the row, its hierarchy row, the structured settings, and the sealed secrets in one metadata transaction (`database.DB.CreateConnection`), so a failed step stores nothing. Connection update is planned outside the transaction, because planning consults authorization, the credential provider, the target policy, and the session runtime. The plan is built from a snapshot of the row and its secrets. The writes then run in one transaction under the connection row lock (`database.DB.UpdateConnectionLocked`; the driver `WriteLock` takes `FOR UPDATE` on PostgreSQL and is a no-op on SQLite). They apply only when the row and secrets read under the lock still equal the snapshot. Otherwise the update is planned again from the newer state, and after three attempts it answers `409` (`catalog.ErrConnectionChanged`). The Force gate, secret keep or replace decisions, and legacy-column clearing therefore always come from the state that commits. Secrets are written through the writer's `WithStore` bound to that transaction. When secrets change and the configured `Writer` is not a `TransactionalWriter`, the request is refused before any write, because a compensating rollback could leave half-applied settings. Session revocation, audit, and schema purge run after commit.

A connection detail (get and create) carries `version`, an opaque token over the row settings and the stored secret ciphertexts (`connectionVersion` in `internal/catalog`). An update that sends it back as `expected_version` is refused with `catalog.ErrConnectionChanged` when a setting or secret changed after the detail was read. The check runs on every snapshot the update is planned from, before planning and before the Force gate, so `force` does not bypass it and it holds for the state that commits. Ciphertexts use a random nonce, so the token changes on every secret write and cannot confirm a guessed value. Key rotation re-encrypts secrets and therefore also changes it. The web app always sends `expected_version`; a client that omits it updates unconditionally. The two conflicts have separate `409` codes: `connection_active_sessions`, where a retry with `force` is meaningful, and `connection_changed`, where the client must load the connection again.

`workspace.created` and `workspace.deleted` audit events carry ids only, and an audit failure does not fail the change.

### Reveal

`POST .../connections/{conn_id}/secrets/{name}/reveal` returns `{ "value": "..." }` for one stored secret. The route always sets `Cache-Control: no-store`. The service applies these gates in order:

1. The caller holds `conn:read` on the connection.
2. The secret name is supported, and the secret is set with `source: stored`. Reference-sourced and unset secrets return 409 `secret_not_revealable`.
3. The profile `RevealPolicy` allows reveal. The server profile reads the organization flag `allow_connection_secret_reveal`, which defaults to false; a false flag returns 403 `reveal_disabled`. The desktop profile always allows.
4. The caller holds `conn:reveal_secret` on the connection.

A successful reveal emits the `connection.secret_revealed` audit event with the secret name and workspace id in its metadata. A failed audit write fails the reveal. Secret values, ciphertext, and DSNs are never logged.

### Routes

Connection test returns 200 `{ok, latency_ms, ...}` for a successful test and for a failure at the `connect` stage. A failure while starting the SSH tunnel (`ssh_tunnel` stage) or initializing the driver (`driver_init` stage, including an unregistered driver) returns 422 in the standard envelope with code `connection_test_failed` and the redacted failure as `message`.

Connection create, update, and test accept `params`, `tls_config`, `ssh_config`, and a `secrets` map. In `secrets`, a non-empty string sets the value, `null` clears it, and an omitted name is unchanged. An actor who passes the same organization-policy and `conn:reveal_secret` checks used by the reveal endpoint can keep saved secrets across connection edits; Update preserves those values without opening them. When Test with `connection_id` reuses a saved secret against a changed target for such an actor, it emits one successful `connection.secret_revealed` audit event per reused secret with `via: test` before using the value, and an audit failure fails the test operation. Reuse against the unchanged stored target is not audited.

For actors who cannot reveal, any canonical target change requires re-entry or an explicit `null` clear for every omitted stored secret that exists. The target comprises all network parameters identified by the driver connection spec, TLS mode, TLS server name, CA PEM, TLS client certificate, port-relevant parameters, and every SSH setting: enabled, host, port, user, authentication method, known-hosts entry, fingerprint, and insecure host-key verification. Pure metadata edits and non-network parameter changes such as the database name do not trigger re-entry. Stored and submitted targets are normalized before comparison, including empty TLS mode as `disable`, SSH port `0` as `22`, and empty SSH authentication method as `password`, so unchanged legacy rows do not appear changed. Reference-sourced secrets remain immutable, and updates cannot repoint a target while leaving one in place. Connection routes expose secret operations through the reveal endpoint rather than per-document DSN, TLS, or SSH routes. Organization settings use `allow_connection_secret_reveal` to control stored-secret reveal; desktop's always-allow reveal policy therefore never prompts for re-entry on edits.

### Provider Decoration

`edition.CredentialDecorator` wraps a `credentials.Provider`. The edition composition applies registered decorators to the built-in provider, and the composed provider is the one passed to execution, background exports, and `catalog.Service`. The `Writer` is the undecorated built-in provider, so decorators observe and constrain resolve, describe, and reveal without owning writes.

### Upgrade And Rotation

Rows created before structured storage are converted automatically. No manual step is needed beyond the schema migration (`automigrate` or `sqlwarden migrate`).

Every `serve` start runs `credentials.Rotator.ConvertLegacy` after the keyring is built. It decrypts each legacy row with the keyring, splits it into `params`, `tls_config`, `ssh_config`, and sealed secrets, writes them in one transaction per connection, and clears the legacy columns. The split is guarded per row, so processes that start together convert each row once; a row another process converted first is counted as skipped. Conversion never blocks startup:

- A row that cannot be decrypted or parsed (`credentials.ErrLegacyParse`) is left unchanged and logged at warn level by id only. It is retried on every start, so configuring a missing key in `encryption.previous_keys` converts it on the next start.
- A store or sealing failure stops the pass, is logged at error level, and the server starts anyway; the remaining rows are retried on the next start.

A row that still carries legacy columns after startup needs re-entry. `database.Connection.NeedsReentry` is derived when the row is scanned, catalog responses expose it as `needs_reentry`, and the UI marks the connection and prompts for its settings in the edit dialog. `EncryptedColumnProvider.Resolve` refuses such a row with `credentials.ErrNeedsReentry`, which `sharedServiceError` maps to `409 connection_needs_reentry`. A catalog update that supplies `params` writes the structured columns and secrets, then clears the legacy columns, which makes the connection usable again.

If the schema predates structured storage, `serve` and `rotate-keys` refuse to start with `database schema predates structured connections; run migrate first`.

`sqlwarden rotate-keys` runs the same conversion first and reports `connections_need_reentry` alongside its other counts. It then re-seals stored secrets, file content, and the SMTP password that are not sealed with the primary key. Each re-sealed secret is written only if its ciphertext is unchanged since it was read; a secret deleted, replaced, or switched to a reference during the run is counted as skipped. The command is idempotent.

## Query Result Exports

Exports are intentionally built on top of the query, job, and file foundations rather than as a separate database-specific subsystem.

`internal/exports.Service` owns export request validation and enqueueing, bounded synchronous downloads, and background export execution. `Request` and `Download` authorize the caller's principal and require a read-class query; `RunJob` reconstructs a job principal, reauthorizes the org/workspace/connection hierarchy and read access, then streams through the query runtime into the file service.

Implemented:

- CSV export format.
- Synchronous export download under connection routes.
- Background export jobs under connection routes.
- Background export output stored as private workspace files in an `Exports` folder.
- User-facing job events for background export progress.

Synchronous exports use the caller's existing database session from `X-Warden-Session`. This avoids opening another target database connection for small explicit downloads and lets request cancellation stop the stream when the browser disconnects. Synchronous exports are bounded by `exports.sync_max_bytes`.

Background exports run through the persisted job framework. A background export opens its own short-lived target database connection, re-checks authorization at execution time, classifies the SQL as DQL/read-only again, streams the result through the engine cursor capability, and writes the output to a private workspace file. Background exports are appropriate when the user may leave the editor and return later to download the generated file.

Export jobs currently require an engine that supports cursor-backed query results. This keeps large exports streaming and avoids materializing the full result set in Go memory. Engines without cursor support should reject background export until a safe streaming strategy exists for that engine.

Export logs and job events must not include SQL text, DSNs, bind parameters, credentials, or row values. Job events are safe user-facing progress messages such as connection started, file created, rows streamed, and export completed.

Future export phases:

- Additional formats such as XLSX, SQL inserts, and Parquet.
- Export destination selection, including shared workspace files when permissioned.
- Optional resumable/download token behavior for generated artifacts.
- Admin observability for long-running export jobs.

## Workspace Files

Workspace files are scoped to workspaces and can be:

- private to an account
- shared within a workspace

Authorization differs by visibility:

- Private files require effective workspace membership and ownership of the file.
- Shared files require the relevant `wsfile:*` permission on the workspace.

This logic lives in `internal/files.Service` rather than only in route middleware because the same route family handles private and shared file behavior. Request-facing service methods take an `access.Principal` and authorize the workspace and file operation internally; only the system-level content reaper methods are principal-free.

Implemented:

- Metadata in `workspace_files`.
- Content metadata in `workspace_file_contents`.
- Deletion queue in `workspace_file_content_deletions`.
- Filesystem-backed content storage through `internal/files/filestore`.
- Private/shared file APIs.
- Recent file APIs.
- Browser/tree API.
- Content save/read APIs with ETag support.
- Retention reaper for stale content.
- Content revisions follow the workspace's effective settings (whether file revisions are enabled and how many to keep). `files.Service` resolves them through its `RevisionSource` dependency, which `internal/services` adapts from `settings.Service.EffectiveForWorkspace`, when a write creates a content version (content save and duplicate). Without a source the service uses its configured policy.
- File encryption key rotation foundation.

Background jobs:

- Jobs are persisted in the application database with user/internal visibility and lifecycle state.
- `internal/jobs.Service` owns the user job routes: list, get, event retrieval, and cancellation. Each method requires workspace membership and scopes `jobs.DatabaseStore` access to the principal's account.
- Processes that run the `jobs` kind (see Process Kinds And Runtime) run workers using database claim leases, cooperative cancellation, retry policy, priority-aware best-effort claiming, stale-claim recovery, and completed-job retention pruning.
- Singleton internal jobs use a database-enforced active `singleton_key` so multiple processes can safely race to schedule maintenance work without creating duplicate queued/running jobs.
- User-visible job APIs are scoped under organization workspace routes and currently expose only the authenticated user's jobs in that workspace.
- User-facing job events are append-only progress records for user-visible jobs. They are fetched incrementally with an `after_id` marker and are retained with the parent job.
- Job events are progress UX, not server logs or audit logs. They must not contain SQL text, DSNs, bind values, row values, credentials, or secrets.
- File content deletion cleanup is registered as a low-priority internal job and enqueued by the `jobs.Scheduler`.

Current default storage path is `~/.sqlwarden/files`.

Future:

- Upload arbitrary files through the UI.
- Revision browsing and selective revision retention.
- S3-compatible storage backend.
- Storage backend migration.
- WebSocket-backed shared collaboration.

## Schema Introspection

The schema tree is a lazy, DBeaver-style navigator: nothing is listed until a
user expands a node, and each expansion loads exactly one folder of one parent.

### Navigator Grammar

Each engine implements `metadata.SchemaInspector` (`internal/engine/metadata`):

- `Tree()` returns a static `metadata.Tree` grammar of node kinds and their
  folders. It never touches the target database. `GET /schema/tree` serves
  it so the frontend renders structure from the backend instead of
  duplicating per-engine layout rules.
- Each `metadata.Folder` carries a `Loader` that lists children for a batch of
  parents sharing a node kind and database, run against the `Querier` returned
  by `Querier(ctx, database)`.
- `InspectObjects` returns detail only for requested object refs.

The capability is reported as `schema.navigator`.

### Navigator Service

`internal/schema.Navigator` owns caching and loading:

- Listings are addressed by (parent path, folder kind). Lookup order is the
  process-local memory cache, then the persisted store, then a live load
  through the connection's session. Concurrent loads of the same listing are
  coalesced, except those of schema lookups: `LoadChildren` neither joins nor
  shares a load, so revoking a grant cannot fail an editor, and an agent does not
  wait for one. The result is cached for everybody.
- Everyone who may read a connection's schema shares its cache. That is safe
  because every session of the connection signs in with the same stored database
  login, so the target shows all of them the same metadata.
- An uncached listing without a database session returns `ErrSessionRequired`,
  surfaced as HTTP 409 `session_required`. The navigator never opens a target
  connection on its own; the UI shows cached data and a connect call to action.
- When a database session ends by itself (it expired, was revoked, or was lost
  in a server restart), the schema tree stays open with its cached objects and
  offers **Connect**. A folder that is not cached shows "Connect to load" and
  loads by itself once there is a new session. The editor notices the end
  through a 410 or the session list, and calls `clearSession`. Only Disconnect
  collapses the tree: it calls `disconnectSession`, which `storeSync` repeats in
  the other windows of the same browser. A Disconnect in another browser looks
  like a session that ended by itself.
- `Refresh` reloads every cached listing at or below a path, batched by parent
  node kind, folder, and database. Children that vanished have their cached
  subtrees, objects, and relationships deleted.
- Memory for a connection is dropped when its last database session closes
  (`ForgetConnection`, local to the process) and when its persisted cache is
  purged (`PurgeConnection`, which also publishes to other instances).
- After a delegated schema change, `PurgeSnapshots` orders deletion against
  cache writes for that connection and drops its memory and shared loads.
  It does not wait for target queries. An older lookup can finish for its
  caller, but cannot refill the cache or take on new callers.

### Persistence

Loaded listings, objects, and relationships are upserted into `schema_nodes`,
`schema_objects`, and `schema_relationships` (migration `000040`) as the user
expands the tree. Persistence is governed by the organization
`schema_snapshots_enabled` setting and the connection `schema_snapshot_policy`
(`inherit|disabled`), which can only tighten the organization policy. When
persistence is off, metadata lives only in the navigator memory cache while a
database session exists, so each schema lookup connects again unless another
session is open. Disabling it deletes the connection's persisted
metadata immediately.

### Databases And Scopes

For engines whose grammar has a database level, `show_all_databases` controls
whether the database folder lists every database or only the connection's
default database. It is forced on when the connection names no default
database. The default scope's database is marked current and is always
present in the listing.

### Routes

Connection-scoped schema routes:

- `GET /schema/tree`: the driver grammar plus DDL editor and statement specs.
- `GET /schema/nodes`: one folder listing for a parent path.
- `POST /schema/refresh`: refresh cached listings at or below a path.
- `GET /schema/relationships`: relationship graph for a scope.
- `POST /schema/objects`: object detail for requested refs.
- `GET /schema/object/definition`: object DDL text.
- `GET /schema/completion-index`: completion metadata.

Handlers and the navigator log session validation, unsupported capabilities,
and refresh summaries, never DSNs or object contents.

### Completion

Completion loads metadata on demand through the navigator rather than from a
prebuilt index. `query.Service` authorizes the request, resolves the session,
and maps editor offsets and the response. The connectionless
`internal/query/completion.Coordinator` reuses one completer per driver, and its
`CompleteWithMetadata` drives loading through the `Loader` in the same package:

1. `View` builds a `metadata.CompletionView` from cached listings and object
   detail only. It never queries the target.
2. The completer runs against the view and returns suggestions plus the
   demands it could not resolve.
3. If demands remain and the request has a database session, `Ensure` calls
   `Navigator.EnsureForCompletion`, which lists the demanded folders through
   the same single-flight path the navigator tree uses, so a completion load
   and a tree expansion of the same folder share one query. Loads are capped
   per round, deduplicated, and keep running detached after the request
   budget ends so the cache still fills.
4. The completer runs again on the refreshed view.

Rounds repeat for at most four rounds within a 1.5 second budget. Without a
database session no loads start and the response reports `partial` metadata.

The view's default scope is the connection's configured default scope,
extended with the database session's current scope where the configuration stops
short. Engines report that scope through the optional
`metadata.SessionScoper` capability (current database and schema), memoized
per connection and session key for 30 seconds. The key comes from the optional
`schema.SessionKeyed` capability; `query` keys each database session by account and
session id through `schema.WithSessionKey`, and a `Live` without a key is asked
on every read, so one session's scope is never served to another. Cached listings' current flags never drive it:
they reflect whichever pooled connection ran the listing and persist across
sessions. Without a database session the configured scope is used as is.

The completion index reports `search_schemas`, the ordered schema names
unqualified relations resolve in. `default_scope_relations_listed` is true
only when every search scope's relation folders are cached, and the editor's
local resolver hides an object shadowed by the same name in an earlier search
schema.

Decoded store rows are memoized per connection (keyed by blob hash and size)
so repeated completion reads skip JSON decoding; refresh bypasses the memo and
forgetting a connection drops it. Memoized values are shared and treated as
read-only.

`GET /schema/completion-index` projects the same cached view into the
frontend's local index, including each object's `KindScore`, so locally
resolved suggestions rank the same way as server suggestions. It also reports
whether every relation folder of the default scope is listed; the editor
answers a relation position locally only then, and otherwise asks the backend,
which can fetch what is missing.

## Frontend Architecture

Current frontend stack:

- React 19.
- TypeScript.
- TanStack Router.
- TanStack Query.
- Tailwind CSS 4.
- shadcn/ui and Base UI primitives.
- CodeMirror 6.
- Zustand for editor state.
- IndexedDB for local editor persistence.
- Y.js and BroadcastChannel for same-browser cross-window editor sync.
- Sonner for toast notifications.

Route groups:

- `/setup`
- `/login`
- `/`
- `/settings/*`
- `/orgs/{org_slug}/*`
- `/orgs/{org_slug}/ide`
- `/orgs/{org_slug}/workspaces/{workspace_id}/*`

The application no longer uses a global top bar as the primary shell. Settings and org/workspace sections use sidebar shells. The editor has its own workspace-tabbed layout and explorer.

Frontend API principles:

- Centralize API calls and query options under `frontend/src/lib/api`.
- Backend is source of truth for permission metadata.
- Prefer keeping UI component-facing types stable by unwrapping API envelopes in query/helper functions.
- Use shadcn/ui primitives and project CSS variables from `frontend/src/styles.css`.

## Testing

Backend tests are substantial and should be extended with every behavior change:

- `internal/web/*_test.go`: routes, middleware, handlers, auth, RBAC, files, sessions, integration flows.
- `cmd/sqlwarden/route_classification_test.go`: every route the built server registers, in both builds, has exactly one class in [api-support.md](api-support.md#adding-or-changing-a-route).
- `internal/access/*_test.go`: enforcer, permissions, inheritance, policy behavior.
- `internal/database/*_test.go`: query helpers and persistence behavior.
- `internal/files/*_test.go` and `internal/files/filestore/*_test.go`: file service/storage behavior.
- `internal/architecture/authz_contract_test.go`: exported methods on the `Service` type of every authorization service package (query, files, exports, jobs, settings, orgs, catalog, rbac, identity, keyrotation; the list is `authzServicePackages`) must take `context.Context` and `access.Principal`. Principal-free exemptions each carry a reason and are checked for continued existence.
- `internal/architecture/imports_test.go`: production `internal/web` code imports none of `internal/database`, `internal/platform/encrypt`, `internal/connection`, `internal/engine` (and subpackages), `internal/schema`, or `internal/query/completion`. `internal/engine` never imports `internal/query`, and `internal/query/completion` depends only on `internal/engine` packages. Service packages own type aliases for the metadata and engine types handlers encode (for example `identity.Account`, `orgs.ListMembersParams`, `files.File`, `catalog.ScopePath`, `query.Tree`), and the live mailer is installed through `Infra.SettingsAppliers`, so the web layer never holds the keyring. Web tests are exempt and reach the application database and keyring through the `testDB`/`testKeyring` fixture accessors.
- `internal/architecture/imports_test.go` (`TestImportViolations`): the import boundary rules live in `importViolations`. This table holds imports each rule must reject and nearby imports it must allow, and every package it names must exist. Add samples with each new rule.
- `internal/architecture/imports_test.go`: `internal/pagination`, `internal/password`, `internal/revocation`, `internal/token`, and `internal/validator` (`sharedLeafPackages`) import nothing from this module. `internal/platform` packages and `internal/config` import no other `internal` package, except `internal/platform/version` and `internal/validator` respectively.
- `internal/architecture/imports_test.go`: outside the `internal/web` tree, only `internal/app` may import `internal/web` or its subpackages in production code. This covers `cmd` and `ee` too.
- `internal/architecture/imports_test.go` (`TestProductionDoesNotImportTestSupport`): production code, in `cmd` and `ee` too, never imports `internal/assert` or a package in a directory whose name ends in `test` (for example `accesstest` or `databasetest`). Test support packages may import each other. Give a new test support package this suffix so that the rule covers it.
- `internal/architecture/bundle_test.go` (`TestWebImportsAreAllowListed`): production `internal/web` code may import only the packages in `webAllowedImports`, each with a reason. The test is strict in both directions: an unlisted import fails, a stale entry fails, and an entry that is on the deny-list fails.
- `internal/architecture/bundle_test.go` (`TestWebSubpackageImportsAreAllowListed`): every package below `internal/web` is listed in `webSubpackageAllowedImports` with the module packages it may import. `internal/web/request` and `internal/web/clientip` use only the standard library; `internal/web/response` may also import `internal/pagination`. No subpackage may import a third-party package or `database/sql`. An unlisted subpackage and a stale entry both fail.
- `internal/architecture/bundle_test.go`: `services.Services` exports only `*X.Service` fields for packages in `authzServicePackages` plus the ports in `webBundlePorts` (`settings.Sender`, `identity.Authentication`, `catalog.ConnectErrorRedactor`); `web.Dependencies` fields are an exact name-and-type allow-list with a reason each.
- `internal/architecture/webdb_test.go`: in production code of `internal/web` and every package below it, any `.db` selector, on any receiver, is ratcheted at an exact ceiling of 0, and `services.Infra` is never named: handlers reach metadata only through services.
- `internal/architecture/docs_test.go`: exported Go identifiers have doc comments that start with their names. The mandatory revive rule `exported` in `.golangci.yml` checks most of them. This test covers what that rule skips: exported helpers in test files, `package main`, and methods named like a standard library method (`Write`, `Error`, `Unwrap` and similar) with another signature. `make lint/go` also runs the pinned linter on the fixtures in `testdata/godoc` and compares the exact findings.
- `internal/architecture/lint_test.go`: the linter fixtures for function length in `testdata/funlen`, and a rule against file-wide `//nolint` directives. The mandatory funlen rule allows 80 lines and 50 statements in a function body, tests included. Blank lines count and comments do not. Split a longer function by responsibility. If a split makes the code harder to follow, for example for a declarative test table, put `//nolint:funlen // reason` on that function; a stale, unnamed or unexplained directive fails `make lint/go`.
- `internal/architecture/logger_test.go`: production code, in `cmd` too, never calls `slog.Default()`; components use their injected logger or a discard logger. The only exception is the `credentialstest` contract suite, and a stale exception fails.
- `internal/architecture/conformance_test.go`: authorization services and `internal/services` never import `internal/web/response`; outside `internal/access`, `internal/edition` itself, and its `editiontest` contract suite, `Can` is called only on the `Requirer`; in production web code only `sharedServiceError` matches `access.ErrForbidden` and `access.ErrNotFound`; a web handler that takes a principal calls `requestPrincipal` before `request.DecodeJSON` or `readListQuery`.

Database tests use testcontainers where needed; Docker must be available locally.

Tests outside `internal/database` that need a SQLite application database call `databasetest.NewSQLite` (`internal/database/databasetest`). It gives each test its own copy of a template that the test binary migrates once. Tests of the migrations themselves call `MigrateUp` on an empty database.

Frontend tests currently cover editor state, Y.Doc registry, and SQL cursor statement behavior. Add tests for new complex client-side behavior.

## Build And Operations

Core commands:

```bash
make test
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
make frontend/dev
```

### Helm Chart

`deploy/experimental/helm` contains an experimental Helm chart. It is not published and has no CI; its Go test only checks the config keys it sets against `internal/config` statically, and no Helm engine has rendered or schema-validated it. `mode` is `all` (one Deployment running every process kind) or `split` (separate `api` and `jobs` Deployments). Split mode requires PostgreSQL and a shared (ReadWriteMany) `storage.existingClaim`; SQLite requires `all`. The `all` and `api` Deployments are capped at one replica because the invalidation bus is in-process only; the schema and the templates both reject more. Secrets reach pods only through a Secret. The `session_revoke` limit under Process Kinds And Runtime applies to split mode.

When upgrading Go:

- update `go.mod`
- update GitHub Actions `actions/setup-go` pins
- update Docker builder image tag
- run `go mod tidy`
- run `make audit`
- run a local Docker build if release images are affected

## Security And Compliance Posture

Current implemented controls:

- Connection secrets encrypted individually at rest and revealed only through an audited, policy-gated route.
- Key rotation for connection secrets, file content, and SMTP credentials.
- Server-side target driver validation/gating.
- SQLite target connection allowed-source controls.
- Org membership gate before org-scoped RBAC.
- Service-level authorization on every request-facing method, enforced by an architecture contract test.
- Web layer cannot reach the application database, keyring, or engines directly (import rule and `.db` ratchet at 0).
- Guard for owner-level org permissions: nobody can grant them, or take them from someone else, without holding them, and only the builtin `Owner` role can be granted with them.
- Auth/session revocation.
- Query cancellation.
- Workspace private/shared file scoping.
- Audit events for setup, sign-in, organization, member, invitation, workspace, role, policy, and instance administrator changes, and secret reveal.
- Trusted-proxy client IP resolution.

Important open gaps:

- Audit trail for data access events and for changes not yet audited (for example role updates, environment changes, and workspace membership changes).
- SSO/SCIM identity lifecycle.
- SSRF-safe cloud deployment model.
- Cross-process cache invalidation transport (SQLW-164).
- Service accounts/API tokens.

SQLWarden is primarily self-hosted. Any future hosted/cloud offering needs stronger controls around SSRF, target network egress, tenant isolation, audit integrity, and managed identity lifecycle before it is safe.

## Distributed Target Architecture

This section describes the target state, not current behavior. The current build supports one `all` process, or an `api` plus `jobs` split that shares a database and a file volume. Immediate revocation and the read-only cap require exactly one serving API process, including in a split deployment. Jobs workers do not serve API requests. Multiple serving processes, even during a rolling update, are outside this guarantee. A shared application database lets other processes refuse subsequent requests but cannot stop actions already running there. The parts below are the steps toward horizontally scaled replicas.

### Topology

| Process kind | Holds | Scales by |
| --- | --- | --- |
| `api` | Nothing durable. Authenticates, authorizes, and calls services. | Replicas behind a load balancer. |
| `jobs` | Claimed job leases. | Replicas. Claims are lease-based and singleton keys are database-enforced. |
| `connector` (future) | Database sessions. Implements the execution `Runtime` behind the `executiontest` contract suite. | Replicas. Each session is pinned to one connector. |
| `realtime` (future) | Collaboration WebSockets and in-memory document state. | Replicas. Each document is routed to one replica. |

Desktop and single-node servers keep running every kind in one process with in-memory implementations of every port below. Adding a distributed implementation never changes service code.

Shared state:

- PostgreSQL: metadata, small hot transactional state (job queue, session directory, collaboration update log).
- Object storage: large blobs (file content, exports, collaboration snapshots when large).
- Invalidation bus: cache invalidation and cross-replica notifications.

### Invalidation Bus

The `Invalidator` port keeps its in-process `Memory` bus for single-process deployments. The first distributed transport is PostgreSQL `LISTEN/NOTIFY`, so a split deployment needs no extra infrastructure. A Redis transport is an option for later.

- Notifications carry topic and key only, never payloads or secrets. `NOTIFY` payloads are limited to 8000 bytes.
- `NOTIFY` is not durable. A replica that reconnects to the bus must drop its caches for every subscribed topic. The TTL ceiling on each subscription remains the bound on staleness.
- Session revocation reaches the replica that holds the session through the bus (or through direct routing to its connector), which closes the split-deployment gap where a `jobs` process retries `session_revoke` without holding the session.

### Session Directory

A session directory maps a database session id to the connector that holds it. It is runtime data, but PostgreSQL is acceptable if the write rate stays low. The port is `SessionDirectory`. The `Memory` implementation serves desktop and single-node deployments; the PostgreSQL implementation serves distributed deployments.

Rules that keep the directory cheap and correct:

- The session id embeds the connector id. Routing a request needs no directory lookup; the directory is used only for listing, ownership checks, and revocation fan-out.
- Rows are written only on session open and close. Last-used timestamps and idle tracking stay in connector memory.
- Each connector heartbeats a row of its own. When a connector misses its heartbeat lease, its session rows are deleted, because its live connections are gone.
- The table is `UNLOGGED`. After a PostgreSQL crash it is empty, which is correct, because no session survives a connector restart.
- Revocation queries the directory by account, org, workspace, or connection and sends a revoke to each owning connector.

### File Storage

Content storage is behind `filestore.Store` (`Put`, `Get`, `Delete`). Metadata (tree, visibility, content rows, hashes, versions) stays in the application database. Today the only implementation is the filesystem store; split deployments share one read-write volume (Helm `storage.existingClaim`).

Target:

- Add an S3-compatible `Store` implementation. The filesystem store remains the default for desktop and single node.
- Export output keeps flowing through the files service into the private Exports folder, so exports land in the same store. Large downloads can use presigned URLs from the object store after the service authorizes the request.
- The content reap job deletes unreferenced objects. It must tolerate objects that a writer has put but not yet committed (grace period by object age).

#### Concurrent Writes

Current behavior across replicas is not safe:

- `files.Service.WriteContent` serializes writers with a process-local workspace lock. That lock does not cover other replicas.
- The `ExpectedHash` precondition is checked against content read from the store, outside the database transaction. Two replicas with the same expected hash can both pass the check.
- `SaveWorkspaceFileContent` does not compare the current content id. The later commit wins and the earlier write is lost without an error.
- Storage keys are not unique per write. Non-versioned files reuse one key (`.../current` or the visible path), and versioned files compute `version+1` before the transaction, so two writers can put the same key. The bytes in the store and the hash and size in the database can then come from different writers.
- `workspace_file_contents(file_id, version)` has an index but no unique constraint, so two writers can insert the same version.

Required before more than one replica writes files:

1. Compare and swap in the database transaction: lock the file row (`SELECT ... FOR UPDATE` on PostgreSQL) or update with `WHERE id = ? AND current_content_id = ?`, and check `ExpectedHash` against the hash in the current content row, not against the store. A lost race returns `ErrStaleContent`.
2. A unique storage key for every write (content-addressed by hash, or a random suffix). A put can then never overwrite bytes that another row references, and an uncommitted put leaves only an orphan for the reap job.
3. A unique constraint on `workspace_file_contents(file_id, version)`.
4. Remove the process-local workspace lock from correctness. It can stay as an optimization for one process. Tree operations that need it (moves, renames, relocations) use a database row lock or a PostgreSQL advisory lock keyed by workspace.

### Collaboration (CRDT)

Real-time collaborative editing of workspace files uses Y.js, which the frontend already uses for cross-window sync.

- The `realtime` process kind holds the WebSockets. It authorizes on join through the files service, and it closes connections when the bus reports a revoked session or a permission change for the document.
- Each document is routed to one `realtime` replica (consistent hash on document id). That replica holds the in-memory document, so updates fan out locally. If routing is not available, replicas relay updates through the bus with a pointer to the update row, never the update itself, because of the `NOTIFY` size limit.
- Storage: every Y.js update appends to an update log table in PostgreSQL. Compaction periodically merges the log into a snapshot (stored in PostgreSQL, or in object storage when large) and deletes the merged updates.
- The saved file is a materialized text view. Save and periodic checkpoints write the document text through the files service, so normal file reads, history versions, and the concurrent-write rules above all stay in effect.
- Server-side merge and compaction need a Y.js implementation in Go. `reearth/ygo` is a candidate pure-Go implementation; its maturity and wire compatibility with the frontend Y.js version must be verified first. Fallbacks are `yrs` (the Rust implementation) through WebAssembly with `wazero`, or a relay-only server that stores updates without merging and lets a client compact.

Collaboration state goes in PostgreSQL because updates are small, frequent, and need ordering in a transaction. Object storage is for large immutable blobs: file content, exports, and large snapshots.

## Desktop/Wails Direction

Future Wails support should reuse `internal/web` instead of importing `cmd/sqlwarden`.

Recommended model:

- `profile=desktop` selects the desktop profile, which controls bootstrap, sign-in, and invitation behavior.
- Desktop still creates a real local account and local organization.
- Desktop does not bypass RBAC for org-owned resources.
- Desktop session renewal (no refresh cookie today) is part of the future `cmd/desktop` work.
- Wails-specific code should be isolated behind a small bridge layer in the frontend and a future `cmd/desktop` entrypoint.

Future desktop may support multiple remote SQLWarden backends, such as separate prod and non-prod enterprise instances. That should be modeled as a client-side backend registry, not as a change to the server authorization model.

## Open-Core / Enterprise Direction

The community distribution is licensed under `AGPL-3.0-only`. Enterprise code lives in `ee/` and compiles only with the `enterprise` build tag, which produces a separate binary. Community code must not import `ee/`. `internal/architecture` tests enforce this, and the only allowed importer is `cmd/sqlwarden/edition_ee.go`.

Edition composition (`internal/edition`):

- An `Edition` has a name, a `Licenser`, and a list of `Module`s. `cmd/sqlwarden/edition_ce.go` selects the community edition (`internal/edition/community`). `cmd/sqlwarden/edition_ee.go` selects the enterprise edition.
- `edition.Compose` runs after the application database opens and before migrations. Each module registers through a `Registrar`. `Registrar.Deps()` gives modules the application SQL handle, audit event store, logger, and clock.
- Modules contribute audit writer decorators, policy decorators, authenticator decorators, extra authenticators, request policies, posture providers, HTTP routes under `/ee`, background jobs, and migrations.
- A module whose feature the license does not cover is not registered. Contribution kinds that this build does not wire (for example settings or sign-in methods) fail `Build` with an error instead of being dropped.
- Enterprise migrations run in a separate stream tracked in `schema_migrations_ee`, on `ee_*` tables. A module declares the lowest core migration version it needs.
- The feature catalog is static. `GET /api/v1/instance/capabilities` reports each feature as `available`, `upgrade` (not in this build), or `unlicensed` (in this build but not covered by the license).
- The enterprise license key is read from the `license` setting (`LICENSE` environment variable). The community build rejects a configured license key. Licensing is currently a no-op licenser that enables every enterprise feature.

The first enterprise module is the tamper-evident audit writer. It wraps the core audit writer, seals new events into a hash chain in `ee_*` tables, and passes sealed events to an exporter interface. Signing and exporting are interfaces with no concrete product implementation yet.

Frontend editions use the `@edition` import alias. `bun run build` resolves it to `src/edition/community.ts`, and `bun run build:ee` resolves it to `src/enterprise/index.ts`. The `/ee/$` route renders a registered enterprise page when its feature is available, and an upsell page for any catalog feature in the `upgrade` or `unlicensed` state. `EditionGate` applies the same rule inside other pages.

Likely future enterprise-only features:

- SAML/LDAP SSO. OIDC SSO is planned for the community edition.
- SCIM provisioning.
- SIEM forwarding.
- Advanced compliance packaging.
- License enforcement.
- Air-gapped enterprise packaging.

The core RBAC engine, local auth, SQL editor, database engine layer, and self-hosted server should remain usable in the community distribution.

## Behavior Changes In This Slice

Authorization moved from route middleware into services. Valid requests behave as before, except:

- Password change revokes the account's other sign-in sessions and refresh tokens. With `SessionsRevocationEnabled` off, other sessions' access tokens stay valid until their TTL.
- Granting the `Owner` role through member role update requires `org:delete` in addition to `org:transfer_ownership`.
- `DeleteTeam` clears the cached organization access rules.
- Validate-before-authorize is general: a malformed body, query, or path id returns 400, 422, or 404 instead of 403 for an unauthorized caller, and a bad body naming a foreign or nonexistent workspace, environment, or connection id returns 400 or 422 instead of 404. Org membership still gates first, so nothing leaks across organizations. Examples: instance administrator, account, and org list queries 422; `POST` admins and accounts with malformed JSON 400; schema mutation, statement, object, refresh, node, relationship, definition, and completion requests with malformed input 400.
- `RevokeSession` requires workspace membership first, matching `ListWorkspaceSessions`.
- Job list and job events no longer validate `sort`/`order` (unknown values return 200), and events ignore a malformed page.
- `setTransactionMode` returns 410 for a foreign or unknown session and 422 for an invalid mode on the caller's own session; malformed JSON is 400.
- Connection test failures at the `ssh_tunnel` and `driver_init` stages return 422 `connection_test_failed` in the standard envelope instead of a `{ok: false}` body.
- A handler reached without a request principal returns 401 `authentication_required` instead of 403.
- A lost transaction returns 410 with its own message instead of the expired-session message, and the `session_lost` failure code no longer exists.
- `GET /api/setup/status` includes `profile`.
- Workspace resolution requires `owner_type = "org"`.
- New audit events: `org.created`, `org.updated`, `org.deleted`, `org.member_removed`, `org.member_role_changed`, `invitation.created`, `invitation.accepted`, `workspace.created`, `workspace.updated`, `workspace.deleted`, `workspace.member_added`, `workspace.member_removed`, `workspace.team_added`, `workspace.team_removed`, `environment.created`, `environment.updated`, `environment.deleted`, `role.created`, `role.updated`, `role.deleted`, `policy.granted`, `policy.revoked`, `instance_admin.added`, `instance_admin.removed`, and `instance_account.added`. `policy.granted` and `instance_admin.removed` are recorded only when a binding or admin row actually changed, so an idempotent repeat adds no event. Principal-driven events carry the request's `client_ip` in their metadata when one is known.
- Accepting an already accepted invitation is idempotent: the invitee gets `200` with the organization and no second `invitation.accepted` event; anyone else gets `401`. `GET` on an accepted invitation reports `status: "accepted"` instead of `404`.
- Nobody can create a custom role that includes `org:delete` or `org:transfer_ownership`, or add one of them to a custom role (`422`). See [Owner-Level Permissions In Custom Roles](#owner-level-permissions-in-custom-roles).
- Process log records carry `request.id` from the context when the record has no request group, so service-layer logs correlate with the HTTP request.

### Known Open Items

- SQLW-216 remains open for its hygiene items 3-12, 14, and 22, and item 24 (an extra navigator connection read), plus completion log request correlation (the service logs with the context only).
- The settings watcher retries a persistently failing applier on every 2 s poll, which logs each time.
- `Supervisor.Stop` and `jobsKind.Close` wait for in-flight jobs without a bound and ignore the close deadline.
- Applying settings is not atomic across appliers: a later applier failing leaves an earlier one applied until the next retry.
- `session_revoke` retries cannot reach database sessions in a split deployment (SQLW-164).
- Cross-process invalidation transports (PostgreSQL LISTEN/NOTIFY, Redis) are not implemented (SQLW-164).

## Implementation Invariants

Do not violate these without intentionally changing the architecture:

- `POST /api/setup` is self-sealing.
- Org membership is required before org-scoped RBAC access.
- Accounts do not carry permissions directly.
- Instance administrator status does not grant org permissions.
- Resource creation helpers must populate `resource_hierarchy`.
- Connections are leaves under environments in RBAC ancestry.
- Workspace creation must seed workspace builtin roles/policies.
- Workspace creation must create the default environment transactionally.
- Builtin roles are immutable.
- Role bindings are idempotent.
- Direct permission bindings are not part of the current API.
- Environment and connection role bindings must verify the target resource belongs to the requested workspace.
- `workspace_members` child-resource bindings must verify the child belongs to the same workspace.
- Permission scope validation must run before creating custom roles.
- Backend permission catalog remains the source of truth for scope/resource permission metadata.
- Deleting resources must invalidate ancestry cache when relevant.
- Removing memberships should revoke affected database sessions where implemented.
- RBAC cache is process-local; cross-process invalidation goes through `internal/platform/invalidate`, bounded by the 15 minute TTL until a remote transport exists.
