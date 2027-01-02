# Configuration

This reference applies to the SQLWarden server.

SQLWarden separates deployment-managed bootstrap configuration from database-backed runtime settings.

Bootstrap configuration is read from defaults, config files, environment variables, and CLI flags. It is validated before listeners and workers start, and changes require a restart. Runtime settings are stored in the application database and changed through the administration API. They are read directly from the database for each request or background operation.

Bootstrap loading is implemented in `internal/config`. Runtime ownership and inheritance are implemented by the runtime settings service and typed database models.

## Configuration Lifecycle

The following settings remain bootstrap-only:

- HTTP listener, product profile, process kinds, trusted proxies, shutdown timeout, and log format.
- Application database driver, DSN, and startup migration behavior.
- Cookie, JWT-signing, and encryption keys.
- TLS certificate configuration.
- File-storage mode, active backend, backend definitions, and filesystem roots.
- Desktop application directory and backend selection.
- Secrets directory.

Changing a bootstrap setting requires a restart. Changing the application database DSN selects another SQLWarden instance database; changing storage configuration does not move stored files. Secret rotation must use the documented key/session rotation behavior. SQLWarden does not perform these migrations automatically.

The following settings are database-backed at runtime:

- Instance name, description, public URL, and support email.
- SQLite target connection policy (local file and in-memory sources).
- JWT access-token lifetime and sign-in session revocation.
- Interactive query and export limits.
- File revision policy.
- Query history and favorites policy.
- Error-notification recipient.
- Log level, access logs, and application database query tracing.
- Job worker count, polling, claim lease, and completed-job retention.
- SMTP enablement, connection details, sender, and encrypted password.

Query/export limits, file revision policy, and query history and favorites policy have nullable organization overrides. An organization may only tighten the instance policy: lower limits, fewer revisions or history entries, or a feature turned off. It cannot enable a feature the instance has disabled. If the instance policy becomes stricter, the organization keeps its saved overrides. Only settings sent in an update are checked. A saved override applies again when the instance policy permits it.

Operational settings are applied immediately on the process that accepts the update and are reconciled by every other replica from the shared application database.

## Bootstrap Sources

Configuration is applied in this order:

1. Built-in defaults.
2. `sqlwarden.*` and `.sqlwarden.*` files from the current directory or `./config`.
3. Mounted secret files, read from the path in `<ENV>_FILE` or, when `secrets.dir` is set, from `<secrets.dir>/<key>` with dots and dashes in the key replaced by underscores.
4. Environment variables (non-empty).
5. CLI flags.

You can pass an explicit config file:

```sh
sqlwarden --config /etc/sqlwarden/sqlwarden.yaml
```

Supported config file formats are YAML, JSON, and TOML.

Environment variables use uppercase snake case. Nested config keys replace dots with underscores. For example, `db.dsn` becomes `DB_DSN`. List values such as `process_kinds` are comma-separated.

CLI flags use kebab case. For example, `db.dsn` becomes `--db-dsn`.

To print available flags:

```sh
sqlwarden --help
```

The binary has three subcommands: `serve`, `migrate`, and `rotate-keys`. `serve` is the default: running `sqlwarden` with no arguments, or with flags first, serves. A subcommand may lead the arguments (`sqlwarden migrate --config x.yaml`) or follow the flags (`sqlwarden --config x.yaml migrate`). `migrate` applies database migrations and exits. `sqlwarden --version` prints the version.

## Minimal Config File

```yaml
base_url: http://localhost:6020
http_port: 6020
log:
  format: json

db:
  driver: sqlite
  dsn: ~/.sqlwarden/sqlwarden.db
  automigrate: true

cookie:
  secret_key: replace-with-a-random-secret

jwt:
  secret_key: replace-with-a-random-secret

encryption:
  key: replace-with-a-random-secret

files:
  root_dir: ~/.sqlwarden/files
```

Log level and job worker settings are instance runtime settings managed through the administration API, not the config file — see [Configuration Lifecycle](#configuration-lifecycle).

## Docker Example

Released images are published to GitHub Container Registry.

```sh
docker run -d \
  --name sqlwarden \
  -p 6020:6020 \
  -v sqlwarden-data:/var/lib/sqlwarden \
  -e BASE_URL=http://localhost:6020 \
  -e DB_DSN=/var/lib/sqlwarden/sqlwarden.db \
  -e FILES_ROOT_DIR=/var/lib/sqlwarden/files \
  -e COOKIE_SECRET_KEY=replace-with-a-random-secret \
  -e JWT_SECRET_KEY=replace-with-a-random-secret \
  -e ENCRYPTION_KEY=replace-with-a-random-secret \
  ghcr.io/sqlwarden/sqlwarden:latest
```

The default image runs as the `sqlwarden` user. The volume path above persists the SQLite database and file storage directory.

## Server

| Config key | Environment | CLI flag | Default | Notes |
| --- | --- | --- | --- | --- |
| `base_url` | `BASE_URL` | `--base-url` | `http://localhost:6020` | Initial public URL used when bootstrapping database-backed instance settings. |
| `http_port` | `HTTP_PORT` | `--http-port` | `6020` | HTTP server port. |
| `profile` | `PROFILE` | `--profile` | `server` | Product profile. Supported values: `server`, `desktop`. |
| `process_kinds` | `PROCESS_KINDS` | `--process-kinds` | `all` | Comma-separated runtime responsibilities of this process. Supported values: `all`, `api`, `jobs`. `all` cannot be combined with other kinds. |
| `server.trusted_proxies` | `SERVER_TRUSTED_PROXIES` | `--server-trusted-proxies` | Empty | Comma-separated CIDRs or IPs whose `X-Forwarded-For` header is trusted when resolving the client IP. |
| `shutdown_timeout` | `SHUTDOWN_TIMEOUT` | `--shutdown-timeout` | `30s` | Maximum time graceful shutdown may take after a termination signal. Must be greater than zero. |
| `secrets.dir` | `SECRETS_DIR` | `--secrets-dir` | Empty | Directory of mounted secret files, one file per configuration key. |

### Profiles And Process Kinds

The `server` profile is the multi-user deployment. The `desktop` profile is single-machine: it requires `db.driver` `sqlite`, `process_kinds` `all`, and `db.automigrate` `true`.

`all` runs the API and background jobs in one process. `api` serves HTTP without job workers, and `jobs` runs job workers without the API. Processes that select `api` or `jobs` require `db.automigrate` `false`; run `sqlwarden migrate` once before starting them. A SQLite application database requires `process_kinds` `all`.

Desktop settings:

| Config key | Environment | CLI flag | Default | Notes |
| --- | --- | --- | --- | --- |
| `desktop.app_dir` | `DESKTOP_APP_DIR` | `--desktop-app-dir` | Empty | Desktop data directory. When `db.dsn` is left at its default, the database is `<app_dir>/sqlwarden.db`. |
| `desktop.active_backend` | `DESKTOP_ACTIVE_BACKEND` | `--desktop-active-backend` | `local` | Backend selected at startup. Must reference a configured backend. |
| `desktop.allow_user_backends` | `DESKTOP_ALLOW_USER_BACKENDS` | `--desktop-allow-user-backends` | `true` | Allows desktop users to add backend definitions. |

## Logging

| Config key | Environment | CLI flag | Default | Notes |
| --- | --- | --- | --- | --- |
| `log.format` | `LOG_FORMAT` | `--log-format` | `json` | Server log format. Supported values: `json`, `text`. |

JSON logs are the default for production and log aggregation systems. Text logs are intended for local development.
The log level is an instance runtime setting and changes live without restarting the server.

Every HTTP response includes `X-Request-ID`. If the request provides a valid bounded `X-Request-ID`, SQLWarden preserves it; otherwise it generates one. Access logs include request ID, route, path, response status, duration, remote IP, user agent, and resolved account/resource identifiers when available.

Server logs include request-aware operational events for authentication, authorization failures, resource mutation, database engine capability lookup, schema inspection, database sessions, and query cursor lifecycle. `debug` enables lower-level diagnostics such as capability resolution and schema response summaries.

Server logs do not include request bodies, authorization headers, DSNs, SQL text, bind parameters, raw query strings, or row values by default.

## Database

| Config key | Environment | CLI flag | Default | Notes |
| --- | --- | --- | --- | --- |
| `db.driver` | `DB_DRIVER` | `--db-driver` | `sqlite` | Application database driver. Supported values: `sqlite`, `postgres`. |
| `db.dsn` | `DB_DSN` | `--db-dsn` | `~/.sqlwarden/sqlwarden.db` | SQLite path or PostgreSQL DSN. `~` is expanded for SQLite. |
| `db.automigrate` | `DB_AUTOMIGRATE` | `--db-automigrate` | `true` | Runs embedded migrations at startup. Must be `false` when `process_kinds` selects `api` or `jobs`. |
| `db.migration_timeout` | `DB_MIGRATION_TIMEOUT` | `--db-migration-timeout` | `5m` | Maximum time to wait for the migration lock. A migration that holds the lock runs to completion. |

PostgreSQL DSNs are passed without a `postgres://` prefix in the existing compose setup:

```sh
DB_DRIVER=postgres
DB_DSN=sqlwarden:sqlwarden_password@localhost:5432/sqlwarden?sslmode=disable
```

SQLite is the default because it gives local and small self-hosted deployments a zero-dependency start:

```sh
DB_DRIVER=sqlite
DB_DSN=~/.sqlwarden/sqlwarden.db
```

SQLWarden enforces foreign keys on every connection to its SQLite application database, whatever the DSN says. A statement waits up to 5 seconds for a lock held by another process. To change that time, add `?_pragma=busy_timeout(<milliseconds>)` to the DSN; `0` selects the default.

At startup, the server checks this database for rows that reference a missing record. If it finds any, it logs one warning, `metadata rows reference missing records; nothing was changed`, with the number of rows by table. It changes nothing and starts normally. The check delays startup. In a test it took one to two seconds for a 1 GB database; slow storage takes longer.

At startup, the server also names custom roles that include "Delete organization" or "Transfer ownership", which only the built-in Owner role can have. See [Custom Roles With Owner Permissions](upgrading.md#custom-roles-with-owner-permissions).

Use PostgreSQL for larger deployments, separate API and jobs processes, or environments where operational policy requires a managed database. Run only one serving API process per instance, including during upgrades. A second API process cannot stop actions running in the first.

## Secrets And Sessions

| Config key | Environment | CLI flag | Default | Notes |
| --- | --- | --- | --- | --- |
| `cookie.secret_key` | `COOKIE_SECRET_KEY` | `--cookie-secret-key` | Development-only secret | Cookie signing secret. Replace in every real deployment. |
| `jwt.secret_key` | `JWT_SECRET_KEY` | `--jwt-secret-key` | Development-only secret | JWT signing secret. Replace in every real deployment. |
| `encryption.key` | `ENCRYPTION_KEY` | `--encryption-key` | Development-only secret | Application encryption key for encrypted values such as connection secrets and SMTP credentials. Replace in every real deployment. |
| `encryption.previous_keys` | `ENCRYPTION_PREVIOUS_KEYS` | `--encryption-previous-keys` | Empty | Comma-separated retired encryption keys retained for decrypting old ciphertext during rotation. |
| `license` | `LICENSE` | `--license` | Empty | Enterprise license material. Only the enterprise build accepts it. The community build refuses to start when it is set. |

Do not use the default secrets outside local development.

### Connection Secret Re-entry

Actors who can reveal connection secrets keep saved secrets across every connection edit, including database host or port corrections, enabling or repointing SSH, and TLS changes. An Update preserves those values without opening them. A connection test that uses `connection_id` may reuse them; reuse against a changed target emits a `connection.secret_revealed` audit event per secret with `via: test`, while reuse against the unchanged stored target is not audited.

For actors who cannot reveal secrets, any canonical target change requires every omitted stored secret to be entered again or explicitly cleared with `null`. The target includes driver-defined network parameters; TLS mode, server name, CA PEM, client certificate, and port-relevant parameters; and SSH enabled state, host, port, user, authentication method, known-hosts entry, fingerprint, and insecure host-key verification. Name, description, and non-network parameters such as database name do not trigger re-entry. Empty TLS mode, SSH port `0`, and empty SSH authentication method are normalized to `disable`, `22`, and `password` before comparison. Reference-sourced secrets cannot be changed, and a target cannot be changed while leaving one in place.

### Rotating Encryption Keys And Upgrading Connections

`sqlwarden rotate-keys` re-encrypts stored connection secrets, file content, and the SMTP password with the primary `encryption.key`. It runs with the deployment's config and database and needs no sign-in. To rotate, set the new key as `encryption.key`, list the old key in `encryption.previous_keys`, run `sqlwarden rotate-keys`, then remove the retired key. The command is idempotent.

Connections stored in the legacy single-DSN format are converted to the structured format automatically each time `serve` starts; `rotate-keys` runs the same conversion. A connection that cannot be converted, for example because the key that sealed it is no longer configured, does not block startup: it is logged by id, marked "Needs re-entry" in the UI, and refuses to connect until its settings are entered again. Adding the missing key to `encryption.previous_keys` converts it on the next start.

## Interactive Queries

Interactive query limits are runtime settings managed at instance or organization scope through the administration API.

The same limits apply to HTTP query cursors. Direct `/query` responses are capped once per response. Query-cursor start and fetch responses are capped per page; clients can continue fetching while the response has `exhausted=false`.

For DQL/select-style queries, the editor can request cursor-backed results through `/query`. When the selected target engine supports cursor-backed results, the first response includes the first page plus cursor metadata. Engines that do not support cursor-backed results fall back to the bounded direct query path. Cursor state is process-local and tied to the authenticated database session; it is not durable query history.

## MCP

The Model Context Protocol (MCP) endpoint is `/mcp` on API processes. MCP is off by default in each organization. Only a valid personal access token for an organization with MCP enabled works. Browser sign-ins and cookies do not work on `/mcp`. The [read tools](agent-access.md#read-tools) list connections, search and describe tables, and run one read or estimate one plan at a time. The same page lists [the tools for each database](agent-access.md#read-tools).

The transport uses stateless Streamable HTTP (2025-11-25 and 2026-07-28). Each POST needs its own bearer token and may contain at most 1 MiB. A client may omit `Origin`. If present, it must match the scheme, host and port of the instance base URL. For example, with `https://example.org/warden`, forward `/warden/mcp` to `/mcp` and keep the origin `https://example.org`. Forward the authorization header and client disconnects. For a loopback backend, set the upstream Host to the loopback address.

To stop a call in either version, abort the original HTTP request. A separate 2025-11-25 `notifications/cancelled` message does not stop it. Cancellation does not undo completed work.

### Enable MCP and try a personal access token

Use one serving API process. Jobs can run separately. Only the API process that owns a database session can confirm it stopped. A retry in a jobs process cannot confirm this, and cancellation does not reach other API replicas.

The [internal management routes](api-support.md#current-account) require a sign-in access token, not a personal access token or a refresh cookie. The organization routes below require `org:write`, including for reads. The example uses one account with that permission and `conn:read` on the selected connection. Change the URL, organization slug, organization ID and connection ID to match your installation. Use Bash, curl and jq on a trusted machine. Do not enable tracing, verbose HTTP output or request logging.

```bash
(
  set +x
  set -euo pipefail
  base=https://sql.example.com
  org=acme
  org_id=12
  connection_id=34
  read -rp 'Email: ' email
  read -rsp 'Password: ' password; echo
  access=$(printf '%s' "$password" | jq -Rs --arg email "$email" '{email:$email,password:.}' |
    curl -qfsS --json @- "$base/api/v1/auth/login" | jq -er .access_token)
  unset password
  api() {
    printf 'Authorization: Bearer %s\n' "$access" |
      curl -qfsS -H @- "$base/api/v1/$1" "${@:2}"
  }
  api "orgs/$org/mcp-settings"
  api "orgs/$org/mcp-settings" -X PATCH --json '{"enabled":true}'
  input=$(jq -n --argjson org "$org_id" --argjson conn "$connection_id" \
    '{label:"Reports",org_id:$org,connection_ids:[$conn],permissions:["conn:read"],lifetime_days:1}')
  created=$(api account/tokens --json "$input")
  id=$(printf '%s' "$created" | jq -er .id)
  pat=$(printf '%s' "$created" | jq -er .token)
  unset created
  trap 'api "account/tokens/$id" -X DELETE' EXIT
  api account/tokens | jq '.items[] | {id,state}'
  api "orgs/$org/tokens" | jq '.items[] | {id,account_id,state}'
  printf 'Authorization: Bearer %s\n' "$pat" |
    curl -qfsS -H @- -H 'Accept: application/json, text/event-stream' \
      -H 'MCP-Protocol-Version: 2025-11-25' "$base/mcp" \
      --json '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_connections","arguments":{}}}'
)
```

The subshell revokes the token on exit. MCP stays enabled. If cleanup fails, list tokens again and revoke by ID. An administrator can use `DELETE /api/v1/orgs/{org_slug}/tokens/{token_id}` for any token in that organization. Revocation is permanent. Creation returns the secret once. Lists include expired and revoked tokens, never the secret, digest or suffix. An account can have 50 active tokens across organizations. At that limit, creation returns 409.

`PATCH` accepts any subset of `enabled`, `read_only`, `native_execution` and `max_lifetime_days`. The three switches default to false. `native_execution` opts in to [native execution](agent-access.md#native-execution). It has no effect while MCP is off or read-only. Turning it off stops only native actions and database sessions. The maximum is 1–366 days, initially 366. A token defaults to 30 days. The maximum applies to the original lifetime, not the time left. Turning MCP off blocks creation and use and stops agent sessions. The read-only cap permits metadata and reads and stops change-capable agent sessions. Removing a restriction restores access only for otherwise valid tokens. It does not restart stopped work.

A 202 with `session_revocation.status` set to `pending` means the change is saved but cleanup is not confirmed. Repeat the restriction or revocation to check again. A completed update returns 200 with the saved controls. A completed revocation returns 204.

## Agent Actions

The instance administrator sets these positive limits with `PATCH /api/v1/instance/settings`:

- `agent_max_action_seconds`: 60 seconds, including authorization and connecting.
- `agent_max_result_rows`: 500 rows.
- `agent_max_result_bytes`: 10485760 bytes (10 MiB) for the whole JSON result, including column names.
- `agent_max_actions_per_minute`: 500 actions per grant across all its connections.

An upgrade keeps stored limits, including 15 seconds and 30 actions per minute, and all organization overrides. To use the defaults for a new installation, set the instance limits to 60 and 500. Clear an organization override only if that organization should inherit the instance limit.

An organization can lower a limit with `PATCH /api/v1/orgs/{slug}/runtime-settings` or set it to `null` to inherit the instance value. A stored override above the instance limit has no effect. Changes apply to the next action. The grant can lower the time, row and byte limits. The workspace's editor row and byte limits also apply if lower.

The driver loads a row into memory before it can measure it. The result includes only whole rows. If the columns or the first row cannot fit, select fewer columns.

Each API process counts actions separately. The first action starts a one-minute window. Refreshing a token does not reset the count. Each read or change counts once regardless of its statement count, even if it fails or is refused. At the limit, SQLWarden refuses the request before authorization without writing an audit event. Schema lookups do not count, but the time limit applies to them.

## Agent Schema Lookups

These are positive integers in the bootstrap configuration. Restart the API process to change them. They are separate from the agent action limit and have no organization overrides.

| Key | Environment | CLI flag | Default | What counts |
| --- | --- | --- | --- | --- |
| `mcp.schema_requests_per_minute` | `MCP_SCHEMA_REQUESTS_PER_MINUTE` | `--mcp-schema-requests-per-minute` | 120 | Each schema request, including cache hits and permission denials. |
| `mcp.schema_live_loads_per_minute` | `MCP_SCHEMA_LIVE_LOADS_PER_MINUTE` | `--mcp-schema-live-loads-per-minute` | 30 | Each authorized load that needs an agent session: one folder, one batch of up to 20 objects, one definition or one relationship lookup. A failed connection still counts. |
| `mcp.search_live_loads` | `MCP_SEARCH_LIVE_LOADS` | `--mcp-search-live-loads` | 8 | Database loads for one `find_tables` call. Cached folders are free. |

The CLI flag takes precedence over the environment variable, then the configuration file, then the default. Each search returns at most 20 matches, visits at most 3,000 entries and queues at most 3,000 folders. It reports partial coverage if a limit leaves work undone.

Use a single serving API process. Each process keeps its own counts in memory. Each per-minute limit has a separate window per grant, starting with the first use. All connections share the grant's counts. Refreshing a token does not reset them.

At the load limit, authorized requests can still read cached answers. At the request limit, even cache hits must wait. Neither refusal opens the target. The service reports how long to wait before retrying.

## Agent Sessions

Each API process counts agent sessions separately on each connection. The instance administrator sets these positive limits through the runtime settings API:

- `agent_max_sessions_per_grant`: 2 by default.
- `agent_max_sessions_per_account`: 4 across the account's grants by default.
- `agent_max_sessions_per_connection`: 20 across all accounts by default.

An organization can lower a limit or set it to `null` to inherit the instance value. A stored override above the instance limit has no effect. Changes apply to the next open and do not end existing sessions. Opening and closing sessions count. Editor and export sessions do not. At a limit an agent action is refused at once and can be retried.

Reusable sessions count even while idle. Use `list_sessions` and `close_session` to release a slot. The same settings endpoints accept two positive idle limits. Organizations can only lower them or inherit them:

- `agent_transaction_idle_seconds`: 120 by default. Roll back the transaction but keep the session.
- `agent_session_idle_seconds`: 600 by default. Close the session and roll back pending work.

Idle time starts when an action finishes. Listing sessions does not refresh it. Changes to idle limits apply at the next session check.

## Schema Snapshots

Persistent schema snapshots are enabled by default per organization and can be
disabled in organization settings. A connection may inherit that setting or
tighten it to `disabled`; a connection cannot override a disabled organization.
Disabling snapshots immediately deletes stored schema metadata. In that mode,
schema inspection uses only the process-local cache associated with a live
database session.

## Exports

Export limits are runtime settings managed at instance or organization scope through the administration API. Synchronous exports use the caller's existing database session and stop if the HTTP request is cancelled. Background exports run as user-visible jobs, open their own short-lived target database connection, and write output to private workspace files.

## Background Jobs

Worker count, polling interval, claim lease, and completed-job retention are instance runtime settings. Updates restart only the in-process job runner; the API process stays available.

Jobs are persisted in the application database. Workers run in every process whose `process_kinds` selects `all` or `jobs`, and use database claim leases so several processes can share the job table safely. Job scheduling is best effort: due jobs run when a worker is available, with higher-priority due jobs claimed before lower-priority due jobs. Internal maintenance such as stale file-content cleanup uses this framework.

Maintenance jobs that must have only one active instance use a database-enforced singleton key, so multiple API processes can safely race to schedule the same maintenance work in distributed deployments.

User-facing jobs can also persist progress events. Events are read through the scoped job API with an `after_id` marker so clients can poll only for new events. Events follow the parent job retention period; there is no separate event retention setting.

The claim lease is stale-worker recovery time, not a maximum job runtime. Running jobs heartbeat to extend the lease while the worker is healthy.

## TLS

| Config key | Environment | CLI flag | Default | Notes |
| --- | --- | --- | --- | --- |
| `tls.enabled` | `TLS_ENABLED` | `--tls-enabled` | `false` | Serves HTTPS directly from SQLWarden. |
| `tls.cert_file` | `TLS_CERT_FILE` | `--tls-cert-file` | Empty | PEM certificate path. Required when TLS is enabled. |
| `tls.key_file` | `TLS_KEY_FILE` | `--tls-key-file` | Empty | PEM private key path. Required when TLS is enabled. |

Many deployments should terminate TLS at a reverse proxy. Built-in TLS is available when direct HTTPS serving is preferred.

## Files

| Config key | Environment | CLI flag | Default | Notes |
| --- | --- | --- | --- | --- |
| `files.root_dir` | `FILES_ROOT_DIR` | `--files-root-dir` | `~/.sqlwarden/files` | Filesystem root directory for file content. `~` is expanded. |
| `files.storage_mode` | `FILES_STORAGE_MODE` | `--files-storage-mode` | `object` | Workspace file storage mode. Supported values: `file`, `object`. |
| `files.active_storage_backend` | `FILES_ACTIVE_STORAGE_BACKEND` | `--files-active-storage-backend` | `local` | Backend ID used for new file content. Required in `object` mode and must name a configured backend. |

The server stores workspace file content on the local filesystem. The only configurable backend is the filesystem backend `local`, rooted at `files.root_dir`. Revision policy is a database-backed runtime setting.

## Target SQLite Connections

SQLite target connections (as opposed to the SQLite application database) are gated by instance runtime settings, not bootstrap configuration:

| Setting | Default | Notes |
| --- | --- | --- |
| `sqlite_local_targets_enabled` | `true` | Allows connections to local SQLite files. |
| `sqlite_memory_targets_enabled` | `false` | Allows connections to in-memory SQLite sources (`:memory:`, `file::memory:`). |

These are managed through the administration API, not a config file, environment variable, or CLI flag.

SQLite target connections are explicitly gated because local SQLite paths can expose host-local files. Disable local targets for deployments that should not allow access to files on the server's filesystem.

All other registered engines — PostgreSQL, MySQL, SQL Server, Oracle, and their wire-compatible variants — are available through the normal connection flow without a gating setting.

## Email

SMTP is optional and configured in instance runtime settings. The password is write-only through the API and encrypted with `ENCRYPTION_KEY` at rest. Configure and enable SMTP to deliver organization invitations and error notifications.

## Production Checklist

- Set `BASE_URL` to the public URL users will access.
- Replace `COOKIE_SECRET_KEY`, `JWT_SECRET_KEY`, and `ENCRYPTION_KEY`.
- Decide whether to use SQLite or PostgreSQL for the application database.
- Persist `~/.sqlwarden` or explicitly configure database and file storage paths.
- Keep `LOG_FORMAT=json` for production log collection.
- Leave database query tracing disabled unless actively debugging.
- Review `sqlite_local_targets_enabled` and `sqlite_memory_targets_enabled` before allowing SQLite target connections.
- Use HTTPS through a reverse proxy or SQLWarden built-in TLS.
