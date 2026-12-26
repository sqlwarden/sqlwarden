# Upgrading From v0.9.5 Or v0.9.6

This guide covers what changes for operators and API clients when you move a v0.9.5 or v0.9.6 installation to this release. From v0.9.6, start with [Already On v0.9.6](#already-on-v096): most sections below describe changes you already have. Back up the application database and the file storage directory before you start. The database migrations are not reversible without data loss.

## Already On v0.9.6

These changes are new since v0.9.6. Everything else in this guide already applies to your installation.

**Operators**

- Migration 000048 is the only new migration. It rewords two built-in role descriptions.
- SQLWarden refuses to create a role if its name is already in use in that organization or workspace. To check whether a duplicate added permissions to a built-in role, compare its permissions with the [built-in definitions](../internal/access/permissions.go) in `OrgBuiltinRoles` or `WorkspaceBuiltinRoles`.
- A server on SQLite now enforces foreign keys on every connection to the application database, and checks for rows that reference a missing record at startup. See [Database Migrations](#database-migrations).
- Only the built-in Owner role can have "Delete organization" and "Transfer ownership". The startup log names custom roles that have one of them. They keep working; clean them up when you can. See [Custom Roles With Owner Permissions](#custom-roles-with-owner-permissions).
- `/readyz` names the application database, not the metadata database, when it cannot be reached. Check alerts that match this text.

**API clients**

- Query results use the cell type `text` for `NaN`, `Infinity`, and `-Infinity`, even in numeric columns. CSV exports use the same spellings.
- **Breaking:** `GET /api/v1/me` is removed. Use `GET /api/v1/account`.
- **Breaking:** routes for one connection no longer exist under `.../environments/{env_id}/connections/{conn_id}`. See [Connections](#connections-1).
- **Breaking:** a connection update refused with `409` uses `connection_active_sessions` or `connection_changed` instead of `conflict`. See [Connections](#connections-1).
- **Breaking:** updates return the updated record. See [Update Responses](#update-responses).
- **Breaking:** file search returns `items` instead of `results`, and `GET /api/v1/engines` returns `items` instead of `engines`. `GET /api/v1/session` no longer returns `feature_flags`.
- **Breaking:** several failures have named error codes instead of `http_<status>`. See [Error Codes](#error-codes).
- **Breaking:** closing a result early stops its query and can undo changes that its `SELECT` made through a function. See [Closing A Result Early](#closing-a-result-early).
- On SQL Server, a cancel stops only the running statement and keeps the database session. See [Other Routes](#other-routes) for the exceptions.
- **Breaking:** `SELECT ... INTO` on SQL Server needs "Run schema-change queries" (`conn:ddl`). Reads with locking hints, `OPENQUERY`, and `INSERT ... EXEC` on SQL Server need `conn:execute`. On PostgreSQL, `COPY` with a program or a server file also needs `conn:execute`. On MySQL, MariaDB, and TiDB, every statement with an executable comment needs `conn:execute`. A few other statements on SQL Server, Oracle, MySQL, and TiDB no longer count as reads. See [Statements That Are No Longer Reads](#statements-that-are-no-longer-reads).
- **Breaking:** an Administrator can no longer remove an Owner from the organization or from a team, or delete a team that makes its members owners. See [Authorization Responses](#authorization-responses).
- **Breaking:** a request that puts `org:delete` or `org:transfer_ownership` in a custom role, or assigns a custom role that has one, gets `422`, also from an owner. See [Custom Roles With Owner Permissions](#custom-roles-with-owner-permissions).
- An `UPDATE` or `DELETE` without `WHERE` asks for confirmation (`confirm_unsafe`) also in a SQLite script that contains a statement such as `VACUUM`.

**Editor users**

- The editor asks before you leave an open transaction. See [Open Transactions In The Editor](#open-transactions-in-the-editor).

**Go code outside this repository** can no longer import `pkg/result`. See [Go Packages](#go-packages).

## Before You Upgrade

1. Stop every SQLWarden process that uses the application database.
2. Back up the application database (the SQLite file, or a PostgreSQL dump) and the file storage root (`files.root_dir`, default `~/.sqlwarden/files`).
3. Keep the same `ENCRYPTION_KEY`, `JWT_SECRET_KEY`, and `COOKIE_SECRET_KEY` values. Connection secrets are encrypted with `ENCRYPTION_KEY`; a different key makes every stored connection unreadable. To change the key, upgrade first, then follow the key rotation steps below.

## Binary And Entrypoint

- The server binary is now `sqlwarden`, built from `./cmd/sqlwarden`. It replaces the v0.9.5 `./cmd/api` binary. The Docker image runs `./sqlwarden`.
- Running `sqlwarden` with no subcommand, or with flags only, starts the server, as before. Existing flags and environment variables keep working.
- New subcommands:
  - `sqlwarden serve` starts the server explicitly.
  - `sqlwarden migrate` applies database migrations and exits.
  - `sqlwarden rotate-keys` re-encrypts stored secrets with the current encryption key.
- See [configuration.md](configuration.md) for new settings such as `process_kinds`, `server.trusted_proxies`, `shutdown_timeout`, `db.migration_timeout`, and mounted secret files.

## Database Migrations

With `db.automigrate` true (the default), the server applies migrations 000043 through 000048 at startup. To run them as a separate step, set `db.automigrate=false` and run `sqlwarden migrate` before you start the server.

| Migration | Effect |
| --- | --- |
| 000043 | Drop the personal spaces instance setting. |
| 000044 | Create the audit event table. |
| 000045 | Record the sign-in method on sign-in sessions. |
| 000046 | Add structured connection parameters, TLS and SSH configuration, and individually encrypted secrets. Legacy DSN columns are kept until each row is converted. |
| 000047 | Delete personal spaces and all of their data. |
| 000048 | Reword the descriptions of the built-in Owner and Workspace Admin roles. Access does not change, and custom roles are not touched. |

After the migrations, a server on SQLite checks the application database for rows that reference a missing record. Earlier versions could leave such rows behind, because SQLite stopped enforcing foreign keys after a cancelled query. The server logs one warning, `metadata rows reference missing records; nothing was changed`, with the number of rows by table. It does not repair or delete them, and it starts normally.

## Custom Roles With Owner Permissions

"Delete organization" (`org:delete`) and "Transfer ownership" (`org:transfer_ownership`) now belong to the built-in Owner role alone. Earlier versions let an owner add them to a custom role.

For example, Ana owns Acme and made the custom role "HR helper" with "Transfer ownership" for Kim. After the upgrade, Kim keeps this permission. Ana can still edit the role, but she cannot assign it to Ben. If Ben needs the permission, Ana makes him an owner.

The upgrade takes no permission away from anyone. These requests get `422`, also from an owner:

- creating a custom role with one of these permissions, or adding one to a custom role;
- assigning a custom role that has one. Sending an assignment that already exists again still succeeds and changes nothing. An assignment that has expired cannot be renewed;
- adding someone to a team that has such a role.

If such a role is assigned to all members, people who join the organization later still get its permissions. Clean up such a role first.

**Find these roles.** Each time the server starts, it logs one warning, `custom roles can delete their organization or transfer its ownership; they keep working but cannot be assigned to anyone else`. The field `roles` lists the id, the name, and the organization's slug of each role. There is no warning when there are none. You can also ask the application database, before or after the upgrade:

```sql
SELECT DISTINCT r.id, r.name, o.slug AS organization
FROM roles r
JOIN organizations o ON o.id = r.org_id
JOIN role_permissions p ON p.role_id = r.id
WHERE NOT r.is_builtin AND p.permission IN ('org:delete', 'org:transfer_ownership');
```

**Clean them up.** An owner of the organization does this in the web app:

1. Open **Role assignments** and look for the role to see who has it.
2. Assign the built-in Owner role to everyone who needs these permissions. An owner can do everything in the organization, so do this only for people you trust with that.
3. Open the role under **Roles**, choose **Edit**, and remove the permissions. The role can then be assigned again. To remove the role instead, revoke its role assignments and delete it.

## Connections

v0.9.5 stored each connection as a DSN string. This release stores structured parameters and separate encrypted secrets.

- On each `serve` start, legacy connections are converted automatically. Every connection string the v0.9.5 connection form could produce converts without change.
- A connection that cannot be converted is not deleted and does not block startup. It is flagged **needs re-entry**: the connections page shows a badge, and connecting to it returns `409` with error code `connection_needs_reentry`. Edit the connection and enter its details again to clear the flag. Strings that fall into this group include:
  - DSNs with options the connection form does not model (for example, arbitrary query parameters). PostgreSQL DSNs convert only `host`, `port`, `dbname`, `user`, `password`, and `sslmode`, so options such as `application_name`, `connect_timeout`, or `sslrootcert` require re-entry;
  - PostgreSQL Unix socket and multi-host DSNs;
  - SQLite paths without the `file:` prefix, and SQLite paths containing `?`.
- The startup log reports how many connections were converted and lists the ids of connections that need re-entry. It never logs connection strings or secrets. If you rotated the encryption key out before upgrading, set the old key in `ENCRYPTION_PREVIOUS_KEYS` so those rows can be decrypted and converted.
- PostgreSQL TLS modes are `disable`, `prefer`, `require`, `verify-ca`, and `verify-full`. The legacy `allow` mode maps to `prefer`.

## Personal Spaces Removed

Personal spaces are gone. Every workspace now belongs to an organization.

- Migration 000047 deletes every personal-space workspace with its environments, connections, saved files, query history, favorites, roles, and jobs. Move anything you need into an organization workspace while still on v0.9.5.
- The `/api/v1/me/workspaces` routes and `GET /api/v1/me` are removed. Use `GET /api/v1/account`, which returns the same account object.
- File content blobs of deleted personal-space files are not removed. They are stored under `objects/<workspace_id>/` in the file storage root. Before upgrading, record the personal-space workspace ids with `SELECT id FROM workspaces WHERE owner_type = 'space'`; after the upgrade, a directory under `objects/` whose workspace id no longer exists in `workspaces` is a leftover and can be removed once you confirm nothing there is needed. Workspace ids are never reused.

## API Changes

### Connections

- Create and update bodies take `params`, `tls_config`, `ssh_config`, and `secrets` instead of `dsn`. They also accept `access_mode`, `default_scope`, `show_system_schemas`, and `show_all_databases`; update also accepts `schema_snapshot_policy` and `force`.
- `GET /api/v1/engines/{driver}/connection-fields` describes the parameters and secrets each driver accepts.
- The `/dsn`, `/tls`, and `/ssh` connection sub-routes are removed.
- Routes for one connection exist only under `/api/v1/orgs/{org_slug}/workspaces/{ws_id}/connections/{conn_id}`. The duplicates under `.../environments/{env_id}/connections/{conn_id}` are removed. Listing, creating, and testing connections still work under both paths.
- `POST .../secrets/{name}/reveal` returns one stored secret value. Reveal is authorized and audited.
- An update that changes the connection target (parameters, TLS or SSH configuration, or a secret) while database sessions are open is refused unless `force` is true. The check includes running background exports when the API and jobs run in the same process. With `force`, the open sessions in that process are revoked.
- Connection details include a `version`. Send it back as `expected_version` in an update to be refused when someone else changed the connection or one of its secrets in the meantime. `force` does not bypass this. Without `expected_version`, an update overwrites newer changes, as before.
- **Breaking:** a connection update refused with `409` no longer uses the error code `conflict`. It uses `connection_active_sessions` (retry with `force: true` to end the sessions) or `connection_changed` (load the connection again first). Update clients that compare the code with `conflict`.

### Update Responses

- **Breaking:** `PATCH` on a team, workspace, environment, connection, or organization member role returns `200` with the updated record. It returned an empty `204`. Update clients that accept only `204`.
- **Breaking:** when database sessions are still being ended after a connection or member role update, the `202` response contains the updated record instead of `session_revocation`. Use the status `202`, not the body, to detect this.
- A caller who may update a record but not read it still gets an empty `204`, or `202` with `session_revocation`.
- The connection in the response includes its new `version`, so a client can make a second edit without loading the connection again.

### Workspace Files

- The shared, private, and recent file list responses return the list under `items` instead of `files`.
- File search returns its matches under `items` instead of `results`.

### Error Codes

These failures have named codes. Earlier versions returned `http_<status>`, such as `http_410`, for a status without a name. Statuses are unchanged.

| Status | New code | Cause |
| --- | --- | --- |
| 410 | `database_session_unavailable` | The database session expired or does not exist. |
| 410 | `transaction_unavailable` | The open transaction ended with its database session. |
| 409 | `too_many_closing_sessions` | See [Other Routes](#other-routes). |
| 410 | `invitation_expired` | The invitation expired. |
| 413 | `request_too_large` | File content or completion SQL is over its limit. |
| 428 | `precondition_required` | An update of existing file content has no `If-Match` header. |
| 499 | `query_cancelled` | The statement was cancelled, and the database confirmed that it stopped. |
| 499 | `query_cancel_unconfirmed` | The statement was cancelled, but the database did not confirm that it stopped. |
| 501 | `not_supported` | The database does not support the operation. |
| 503 | `file_storage_unavailable` | The file storage backend is unavailable. |

### Other Routes

- `GET /api/v1/engines` returns the list under `items` instead of `engines`.
- `GET /api/v1/session` no longer returns `feature_flags`, which was always empty.
- `POST .../session/cancel` cancels the statement that is running. The database session and its open transaction are kept. There are two exceptions:
  - Oracle normally stops the running statement and keeps the database session and transaction. If Oracle does not respond within 5 seconds, for example while waiting for a row lock, the open transaction is lost, but the database session stays usable. Oracle rolls the transaction back and releases its locks when the query ends.
  - SQL Server, if you turned `XACT_ABORT` on: the session is kept, but SQL Server rolls the open transaction back. Closing a half-read result, running another statement, and committing do not roll it back; they wait until the query has finished.
- While 3 of an account's editor sessions on one connection are still ending, connecting there again is refused with `409` `too_many_closing_sessions`.
- The `499` answer of a cancelled query says in `details` what else ended. Both fields are left out when false, and `details` when both are:
  - `session_closed`: the database session is gone. Connect again; the new session is in auto-commit mode.
  - `transaction_rolled_back`: a transaction that was open before the query is gone.
- A transaction status has the new field `cancel_discards_changes` when cancelling a query can roll back uncommitted changes. Ask the user before you cancel. The editor does the same.
- `GET /api/v1/instance/capabilities` reports instance capabilities to the UI.
- Enterprise routes live under `/api/v1/ee` and exist only in the enterprise build.

### Closing A Result Early

`DELETE .../query-cursors/{query_cursor_id}`, which the editor calls when you close a result, now stops the query on the database if it has not finished. Earlier versions let the database send all remaining rows first, which could keep it busy for minutes. On Oracle, the database works on a result only while rows are being loaded. Closing a result ends its query at once, except while rows are being loaded; the close then waits for them.

**Side effect:** a `SELECT` can call a function that changes data. If you close its result before the query has finished, the database undoes the changes, also for the rows you have already seen. For example, with 10 million orders:

```sql
SELECT archive_order(id) FROM orders;
```

The editor shows the first 200 rows. In v0.9.6 and earlier, closing the result at that point still archived all 10 million orders. Now no order is archived. A small result can finish on the database before you close it; its changes then stay. To keep the changes, read the result to the end, or run the function in a statement that returns one row, such as `SELECT count(archive_order(id)) FROM orders`.

- The editor also closes the results of an editor tab when you close the tab, and a result when it removes the oldest run from a tab's history, and the server closes a result in auto-commit mode when it has not been read for 30 minutes. All of these stop the query in the same way.
- In manual commit mode, closing the result undoes only that `SELECT`. The transaction stays open and keeps its earlier changes.
- In manual commit mode, running another statement and committing stop a half-read result too. In v0.9.6 and earlier they waited until all rows were read. For example, you raise a price, run the `SELECT` above, look at the first 200 rows, and commit. The new price is saved, but no order is archived. The result keeps its rows and shows "Stopped by the commit" or "Stopped because you ran another statement".
- A transaction status, including `transaction` in a query response, can list the stopped results in the new field `stopped_cursors`.
- An `INSERT`, `UPDATE`, or `DELETE` that returns rows is never undone by closing its result.

### Statements That Are No Longer Reads

Some statements look like a read but create a table, write a file, lock data, or run a hidden query. Earlier versions ran them for anyone with "Run read queries" (`conn:dql`). They now need another permission, and they cannot be exported or opened as a query cursor. `conn:execute` still covers all of them.

The table also lists data-changing statements that can run other SQL, start a program, or access a server file. Earlier versions ran them for anyone with "Run data-change queries" (`conn:dml`).

| Database | Statement | Permission |
| --- | --- | --- |
| SQL Server | `SELECT ... INTO`, also into a temporary table (`#name` or `##name`) | `conn:ddl` |
| SQL Server | A `SELECT` with the table hint `UPDLOCK`, `XLOCK`, `TABLOCK`, `TABLOCKX`, `HOLDLOCK`, `SERIALIZABLE`, or `REPEATABLEREAD`, with or without `WITH` | `conn:execute` |
| SQL Server | `OPENQUERY`, or `OPENROWSET` with a query, also inside an `INSERT`, `UPDATE`, `DELETE`, or `MERGE` | `conn:execute` |
| SQL Server | `INSERT ... EXEC` or `INSERT ... EXECUTE`, with SQL text, a variable, a stored procedure, or a linked server | `conn:execute` |
| PostgreSQL and engines based on it | `COPY` to or from a program (`PROGRAM`) or a file on the database server | `conn:execute` |
| Oracle | `FOR UPDATE` written with the wide space U+3000 or a NUL character, which SQLWarden did not recognize before | `conn:execute` |
| MySQL, TiDB | `TABLE ... INTO OUTFILE`, `INTO DUMPFILE`, or `INTO @variable` | `conn:execute` |
| MySQL, MariaDB, TiDB | Any statement with an executable comment: `/*! ... */`, `/*M! ... */`, or `/*T! ... */` | `conn:execute` |

For example, Ana may only run read queries. `SELECT * INTO prices_copy FROM prices` created a table for her. Now she gets `403`, and someone with `conn:ddl` can run it. In the same way, `SELECT * FROM prices WITH (UPDLOCK)` in an open transaction kept everyone else from changing those prices. Now it needs `conn:execute`.

- Before you upgrade, check who runs such statements on SQL Server and give them a role with `conn:ddl` or `conn:execute`. Reports that use `WITH (TABLOCK)` or `OPENQUERY` are the most likely ones, and scripts that store the result of a procedure with `INSERT ... EXEC`.
- On SQL Server, `INSERT ... EXEC` can run any SQL. For example, Ben may change data but not tables. `INSERT INTO log EXEC('DROP TABLE prices')` dropped the table for him. Now he gets `403`, as for `EXEC` alone. Someone with `conn:execute` can run it, but no longer sees the number of inserted rows.
- On PostgreSQL, `COPY ... FROM STDIN` and `COPY ... TO STDOUT` still need only `conn:dml`.
- Hints that do not keep others from changing the data stay reads, for example `NOLOCK`, `READPAST`, `ROWLOCK`, `INDEX`, and `FORCESEEK`. `TABLOCK` is not one of them: while its result is only partly read, nobody can change the table.
- **Locking reads show their rows.** On PostgreSQL, MySQL, MariaDB, TiDB, Oracle, and the engines based on them, `SELECT ... FOR UPDATE` and its variants, such as `FOR SHARE` and `LOCK IN SHARE MODE`, showed no rows before. For example, Tom runs `SELECT * FROM prices WHERE id = 7 FOR UPDATE` and now sees the row he locks. He still needs `conn:execute`. In manual commit mode, the row stays locked until he commits or rolls back. In auto-commit mode, the lock ends with the statement.
  - This applies to a request with one statement that only reads and locks. A script, a `SELECT` that also writes (`INTO`, `INTO OUTFILE`, or a `WITH` query that deletes rows), a read with an executable comment, and `EXPLAIN` of a locking read still show no rows.
  - A few forms that the database accepts but SQLWarden's parser does not know still show no rows: `TABLE ... FOR UPDATE` on MySQL, and `FOR UPDATE WAIT 5` or `LOCK IN SHARE MODE NOWAIT` on MariaDB and TiDB.
- A locking read, or `OPENQUERY` on SQL Server, shows its rows up to the active result limits, which the organization can lower from the instance defaults. It is not a query cursor, so there are no further pages to load, and it cannot be exported. When the result is larger than the limit, SQLWarden reads the rest and discards it instead of stopping the query, except on Oracle. Add `TOP`, `LIMIT`, or a `WHERE` clause to a large one, or remove the lock. All rows of the result are locked, not only the ones you see. On Oracle with `SKIP LOCKED`, only the rows that were read are locked.
- On SQL Server, a script that contains `SELECT ... INTO` no longer returns rows, like any other script that creates a table. This affects `SELECT * INTO #t FROM prices; SELECT * FROM #t` sent as one request. The editor sends statements separated by `;` one at a time. To see the rows, use manual commit mode and send the two statements separately. In auto-commit mode, the temporary table is gone after its own request, as before.
- Even harmless executable comments need `conn:execute`. This includes lines from `mysqldump` files such as `CREATE TABLE prices (id int) /*!50100 ENGINE=InnoDB */`. To run `SELECT /*!40001 SQL_NO_CACHE */ * FROM prices` as a read, remove the comment.
- On SQL Server, a no-break space, which often comes with SQL copied from a web page, and other Unicode spaces now count as spaces when SQLWarden checks a statement. A NUL character does too; before, it hid the rest of the script from the check. Some reads that needed `conn:execute` for this reason now need only `conn:dql`.

### Open Transactions In The Editor

- Closing the last editor tab of a connection with an open transaction asks you to commit, roll back, or cancel. A tab on the same connection in another pane or browser window counts, so there is no question then.
- Switching that last tab to another connection asks the same question. If you cancel, the tab stays on its connection.
- Closing or reloading the browser page while a transaction is open shows the browser's own warning. After a reload the transaction is still open, and you can commit or roll it back.

### Authorization Responses

- Callers outside the organization, or with a credential bound to another organization, get `404`. Organization members without the needed permission get `403`.
- Routes that remove access can answer `202` with `{"session_revocation":{"status":"pending"}}` instead of `204` when database sessions are still being revoked. Updates keep the record in the body; see [Update Responses](#update-responses).
- **Breaking:** taking `org:delete` or `org:transfer_ownership` from someone else needs the same permission. Without it, these requests get `403`, and nothing changes:
  - `DELETE /api/v1/orgs/{org_slug}/members/{account_id}` for a member who holds one of them, directly or through a team;
  - `DELETE /api/v1/orgs/{org_slug}/teams/{team_slug}/members/{account_id}` and `DELETE /api/v1/orgs/{org_slug}/teams/{team_slug}` for a team with a role that grants one of them;
  - `PATCH /api/v1/orgs/{org_slug}/members/{account_id}` when the new role takes one of them away. This affects only custom roles with `org:transfer_ownership` but not `org:delete`.

  For example, Ana owns Acme and Ben is an Administrator. Ben could remove Ana from Acme while another owner remained. Now only someone with Ana's owner-level permissions can. Leaving the organization or a team yourself works as before. If a script removes owners, run it with an owner's account.

## Go Packages

SQLWarden does not offer a supported Go SDK. The `pkg/result` package moved to `internal/engine/result`, and the `pkg/` directory is removed. Go code outside this repository that imported `github.com/sqlwarden/pkg/result`, for example from a fork or a vendored copy, no longer compiles. There is no replacement package; use the HTTP API. The result JSON is unchanged.

## Encryption Key Rotation

1. Set `ENCRYPTION_KEY` to the new key and `ENCRYPTION_PREVIOUS_KEYS` to the old key.
2. Run `sqlwarden rotate-keys`. It re-encrypts every stored secret with the new key and converts any remaining legacy connections.
3. After the command reports success, remove the old key from `ENCRYPTION_PREVIOUS_KEYS`.

`POST /api/v1/instance/encryption/rotate` does the same rotation for an instance administrator while the server runs.

## Deployment Topology

- `process_kinds` selects what a process runs: `all` (default), or `api` and `jobs` as separate processes. Split topologies require PostgreSQL and `db.automigrate=false`; run `sqlwarden migrate` once per release.
- An experimental Helm chart lives in `deploy/experimental/helm`. It is not published and its values may change.

## Verify The Upgrade

After the server starts:

1. Sign in with an existing account.
2. Open each organization workspace and confirm that connections, saved files, and role assignments are present.
3. Connect to a few connections. Re-enter any connection flagged **needs re-entry**.
