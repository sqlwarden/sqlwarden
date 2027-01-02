# SQLWarden Glossary

This is the one list of words for SQLWarden: the UI, error messages, documentation, code comments, and tests. When you need a new word, add it here in the same change.

Most words are the same everywhere. Where the product and the code differ, the entry shows both. [Words for code and developer documentation](#words-for-code-and-developer-documentation) do not belong in the UI, error messages, or user documentation. Identifiers, stored values, and API names do not change to match this list; see [Names that stay as they are](#names-that-stay-as-they-are). Go packages are listed in [the architecture document](sqlwarden-architecture.md#go-packages).

## People and membership

| Term | Definition | Example |
| --- | --- | --- |
| **Account** | One person's identity on a SQLWarden instance. | Ana signs in with the account `ana@example.com`. |
| **Member** | An account that belongs to an organization. | Ana's account is a member of Acme but not of Globex. |
| **Workspace member** | An organization member who has been added to a workspace, directly or through a team. Always write "workspace member" in full. | Ana is a member of Acme and a workspace member of Billing. |
| **Team** | A named group of members in one organization. "Team member" is always written in full. | The Data team is added to the Billing workspace. |
| **Invitation** | An offer to join an organization, sent to an email address. | Ana accepts an invitation and becomes a member of Acme. |
| **Instance administrator** | An account that manages the whole SQLWarden instance. This gives no access inside organizations. Do not shorten it to "instance admin". | Sam creates accounts, but cannot open Acme's connections. |

**Account or member?** The account is the person; membership is the person's place in one organization. Removing Ana from Acme ends her membership. Her account still exists.

## Where things live

| Term | Definition | Example |
| --- | --- | --- |
| **Instance** | One SQLWarden installation. | `sql.example.com` is an instance. |
| **Organization** | The top-level owner of workspaces, members, teams, and roles. | Acme is an organization. |
| **Workspace** | A place in an organization that contains connections and files. | Billing has six connections and a folder of reports. |
| **Environment** | A named group of connections in a workspace. Each workspace starts with one called Default; adding more is optional. | Billing groups its connections into Staging and Production. |
| **Connection** | Saved configuration for reaching one database. It exists whether or not anyone is connected. | "Billing primary" stores a host, a username, and a password. |
| **File** | Saved content in a workspace, either private to one account or shared. | `monthly-revenue.sql` is a file. |
| **Console** | A temporary editor tab for running SQL. It is not saved as a file. | Closing "Console 2" discards its text. |

## Sessions

| Term | Definition | Example |
| --- | --- | --- |
| **Sign-in session** | The period in which an account is signed in to SQLWarden on one browser or device. | Signing out on a laptop ends that sign-in session. |
| **Database session** | A live link from SQLWarden to a database, opened through a connection by one account. Do not write "live session". | Ana connects to "Billing primary", which opens a database session. |
| **Organization access session** | One sign-in session's access to one organization. It exists only while sign-in sessions can be revoked. Used in code and administration, not in everyday UI text. | An Acme administrator ends Ana's access to Acme on her laptop. She stays signed in and can still open Globex. |

**Connection or database session?** The connection is the saved configuration; the database session is what opens when you connect. Disconnecting ends the session and keeps the connection.

**Which session?** Write "sign-in session", "database session", or "organization access session" wherever "session" alone could be misread. For example, "end a member's sessions" is unclear: closing database sessions stops Ana's queries, but she stays signed in. After the first use, "session" alone is fine while the meaning stays clear.

A comment about the target database's own session, such as a PostgreSQL session or `ALTER SESSION` in Oracle, keeps the database's word.

## Transactions

| Term | Definition | Example |
| --- | --- | --- |
| **Auto-commit mode** | Each statement is saved as soon as it succeeds. This is the default. | Ana runs an `UPDATE` and the new price is saved at once. |
| **Manual commit mode** | Statements wait in one open transaction until the user commits or rolls back. Do not write "manual mode". The API value is `manual`. | Ana runs two `UPDATE` statements, checks the result, and then commits both. |

## Access

| Term | Definition | Example |
| --- | --- | --- |
| **Permission** | One allowed action. | "Run read queries" is a permission. |
| **Role** | A named set of permissions. A role does nothing until it is assigned. | "Analyst" contains "View connections" and "Run read queries". |
| **Role assignment** | Gives one role to an account, a team, or all members, on one resource. Code and developer documentation call it a **role binding**, never a "policy binding". | The Data team has Analyst on the Production environment. |
| **Policy** | A rule or limit that applies to an instance, an organization, or a connection, whoever is acting. | "Saved secrets cannot be revealed" is an organization policy. |

**Permission, role, or role assignment?** "Run read queries" is a permission. "Analyst" is a role that contains it. "Data team has Analyst on Production" is the role assignment.

**Policy or assignment?** An assignment gives access to someone. A policy limits what anyone can do. Ana can be assigned a role that reveals secrets, and an organization policy can still turn revealing off.

## Programs and credentials

A personal access token lets a client call the [MCP endpoint](configuration.md#mcp) under a grant.

| Term | Definition | Example |
| --- | --- | --- |
| **Model Context Protocol (MCP)** | A protocol a client uses to find and call tools. | An agent asks SQLWarden which tools it can use. |
| **Tool** | An operation a client can request through MCP. | The `list_connections` tool lists the connections the account and grant allow. |
| **Native execution** | An opt-in MCP mode that sends one SQL statement or, on SQL Server, one native batch using the database's transaction rules and the connection's database login. | An agent sends one `INSERT` to the database with `execute_native`. |
| **Native batch** | One block of T-SQL sent unchanged to SQL Server. It can contain multiple statements. SQLWarden does not make it atomic. | An agent sends an `UPDATE` followed by a `SELECT` in one confirmed call. |
| **One-shot native execution** | Native execution on a fresh database connection that SQLWarden discards after one call. | An agent passes `connection_id` to `execute_native`. |
| **Persistent native execution** | Native execution that keeps one database session across calls on engines that support it. | An agent sends `BEGIN`, a change, and `COMMIT` in three calls on one native database session. |
| **Client** | A program that asks to use SQLWarden for an account. | A reporting tool is a client. |
| **Grant** | One account's approval for one client, limited to selected connections and permissions. A grant uses the same permission names as a role. | Ana lets the reporting tool read from Acme. Removing that grant does not remove the client. |
| **Personal access token** | A credential an account creates so its own scripts can call SQLWarden. | Ana's nightly script sends her token to SQLWarden. |
| **Connection secret** | A password, key, or passphrase stored with a connection, used to reach the database or its SSH tunnel. | The password saved in "Billing primary" is a connection secret. |

**Client or grant?** The client is the program; the grant is what one account allowed it to do. As a verb, "grant" is still correct for roles and permissions: "This role grants 'Run read queries'."

**Token or secret?** A personal access token opens SQLWarden. A connection secret opens a database. Neither works in place of the other.

## Records

| Term | Definition | Example |
| --- | --- | --- |
| **Query history** | An account's own list of SQL it ran in the editor, kept for convenience. It can be cleared, limited, or turned off. | Ana finds yesterday's `SELECT` in History and runs it again. |
| **Favorite** | A query an account saved for reuse. | Ana saves "Overdue invoices" as a favorite. |
| **Audit event** | A record SQLWarden writes about a security, administrative, or data-changing action. It never contains SQL, and clearing query history does not remove it. | "Sam removed Ana from Acme" is an audit event. |

**Audit event or query history?** Query history helps a person find their own SQL. Audit events record who did what. For example, Ana runs an `UPDATE`: her query history keeps the SQL text, and an audit event records that she ran a data-changing statement on "Billing primary". A plain `SELECT` appears only in query history.

## Words for code and developer documentation

Use these words in comments, test names, and developer documentation. Do not use them in the UI, error messages, or user documentation, unless the entry says otherwise.

### Databases and engines

| Term | Definition | Example |
| --- | --- | --- |
| **Target database** | A customer's database that SQLWarden connects to. "Target" alone is fine when the meaning is clear. User documentation may use it too. | The Oracle database behind "Billing primary". |
| **Application database** | SQLWarden's own database, which holds accounts, roles, and connections. It is SQLite or PostgreSQL. Do not write "metadata database". The UI and user documentation may use it too. | `~/.sqlwarden/sqlwarden.db`. |
| **Engine** | SQLWarden's support for one database product. It includes a driver and everything else SQLWarden can do with that product, such as completion and schema browsing. | The PostgreSQL engine, in `internal/engine/engines/postgres`. |
| **Driver** | The part that connects and runs SQL. In Go it is the `engine.Driver` interface, or a third-party library. | go-ora is the library that connects to Oracle. |
| **Dialect** | The SQL grammar and quoting that an engine uses. Several engines can share one. | The Neon engine uses the PostgreSQL dialect, so it quotes a name as `"order"`; MySQL uses backquotes. |
| **Navigator** | The part that lists the schemas, tables, and other objects of a target database and caches them. The UI shows it as the schema tree. | Opening the "Tables" folder asks the navigator for the tables of one schema. |

**Engine or driver?** "The engine has no completion" is about SQLWarden's support. "The driver closed the connection" is about connecting and running SQL. A field or parameter named `driver`, such as the `driver` of a connection, holds the engine's registered name, for example `postgres`.

### Who makes a request

| Term | Definition | Example |
| --- | --- | --- |
| **Principal** | Who makes one request, with the limits of that request: the subject, the credential, and an optional ceiling. | Ana's request, made with her sign-in session. |
| **Delegated principal** | A principal that acts under a grant, with a personal access token or an OAuth access token. | A request from Ana's reporting tool. |
| **Agent action** | One task an agent asks SQLWarden to perform under a grant. | An agent asks for the ten most recent orders. |
| **Schema lookup** | An agent action that loads metadata which is not cached: one folder, up to 20 objects, one object's definition, or the relationships in one scope. It runs no SQL of the agent. | The reporting tool asks which tables `sales` has, and nobody has opened that folder yet. |
| **Actual plan** | A query plan with measurements from running the query. An estimated plan does not run the query. | A report returned 500 rows even though the database expected 10. |
| **Session mode** | What an agent chooses when it opens a database session for several calls: protected reads (`read_only`), changes in auto-commit mode (`write_auto`), changes in manual commit mode (`write_manual`), or native execution (`native`). User documentation may use it too. | The reporting tool opens a session in `read_only` mode. |
| **Agent session** | A database session opened under a grant, either for one agent action or for several calls by the same account, grant and client. | The reporting tool's query runs in its own agent session, separate from Ana's editor. |
| **Delegated permission** | A permission that the account, grant and any narrower token all cover. Each can cover it directly or through `conn:execute`, which covers `conn:dql`, `conn:dml` and `conn:ddl`. | Ana has `conn:execute`. Her grant allows only `conn:dql`, so the reporting tool can read but cannot change data. |
| **Subject** | Who gets access. For a role binding, it is an account, a team, or all members of an organization or workspace. | The Data team is the subject of a role binding. |
| **Matching subjects** | The subjects through which one account can receive role bindings in an organization: the account itself, its teams, and its organization and workspace memberships. The Go type is `access.Principals`. | Ana's matching subjects are her account, the Data team, and all members of Acme. |
| **Organization access rules** | All role permissions and role bindings of one organization, as the permission check loads them. Do not write "org policy" for this. The Go type is `access.OrgPolicy`. | After Ana gets a new role, SQLWarden drops the cached access rules of Acme. |
| **Ceiling** | The most a principal can do in one request, whatever its roles allow. No ceiling means no extra limit. An empty ceiling allows nothing. | A request with the ceiling `conn:read` cannot run queries, even when Ana's roles allow it. |

**Account, subject, or principal?** Ana's account is the stored identity. It is the subject of a role binding that gives her access. While she makes a request, the principal is her account together with how she signed in and the limits of that request.

### Scope

"Scope" has several meanings. Name the one you mean unless the package makes it clear.

| Term | Definition | Example |
| --- | --- | --- |
| **Role scope** | The level a role is made for: organization, workspace, environment, or connection. | A role with connection scope cannot contain "Create workspaces". |
| **Schema scope** | A place inside a target database that contains objects, such as a database or schema. | `sales.public` in PostgreSQL. |
| **Execution scope** | The account, organization, workspace, and connection a database session belongs to, and the grant when it was opened under one. | Ana's session id does not work in Ben's execution scope. |
| **Discovery scope** | The limits a list query applies so that a list shows only what the principal can open. | An expired role binding does not make a connection appear in the list. |

## Names that stay as they are

These names keep their meaning in their own context. Do not "correct" them.

| Context | Names | Reason |
| --- | --- | --- |
| Objects in the target database | User, Role, Policy, Schema, Session, `GRANT` | They belong to the database. The schema navigator shows Users (MySQL, Oracle), Roles (Oracle), and table Policies (PostgreSQL). Write "database user" or "database role" where a SQLWarden term is nearby. |
| Database sign-in fields | Username | The database defines this name. |
| TLS, SSH, and SMTP | Client certificate, client key, server name, SSH user | Protocol terms. "Client" here is not a SQLWarden client. |
| Schema navigator | System schemas | Database term, unrelated to built-in roles. |
| API fields and values | `account_id`, `subject_type`, `org_members`, `workspace_members`, `binding_id`, `resource_type`, `is_builtin`, `backend` | Stable API contract. |
| API paths | `/policies`, `/admins`, `/account/sessions`, `/session`, `/connections/{id}/session`, `/workspaces/{id}/sessions` | Stable API contract. `/account/sessions` and `/session` concern sign-in; the last two concern database sessions. |
| Headers and options | `X-Warden-Session`, `force=true` | `X-Warden-Session` carries a database session id. |
| Permission keys | `org:*`, `ws:*`, `wsfile:*`, `env:*`, `conn:*`, `policy:*` | Stored in roles. Their display labels may change. |
| Audit action names | `policy.granted`, `policy.revoked`, `instance_admin.added`, `auth.sign_in` | Stored records and export consumers depend on them. |
| Configuration | `db.driver`, `db.dsn`, `jwt.*` | Deployment contract. |
| Stored role names | Owner, Administrator, Baseline Access, Workspace Admin, Workspace Member | Stored data that the API also accepts by name. |
| Browser paths | `/orgs/{slug}/users`, `/orgs/{slug}/policies`, `/administration/users`, `/ide` | Existing bookmarks and links. |

The same holds for Go and TypeScript identifiers, database columns, and stored values. For example, `InstanceAdmin`, `AuthSession`, `ListPolicies`, `auth_sessions`, `org_access_sessions`, and the `session_revoke` job keep their names. A comment about one of them uses the name as it is written, and the glossary word for what it means: "RevokeAuthSession revokes the sign-in session".

## Decisions

Decisions 1 to 7 were approved by the maintainer on 2026-12-22, and 8 to 15 on 2026-12-23.

| # | Decision | Reason |
| --- | --- | --- |
| 1 | The UI calls a role binding a "role assignment". "Policy" is only for rules and limits. | One word was used for both giving access and limiting it. |
| 2 | Adding environments is optional, but every connection belongs to one. | Each workspace starts with Default, and `connections.environment_id` is `NOT NULL`. |
| 3 | "Member" alone means an organization member. "Workspace member" and "team member" are written in full. | The three memberships are separate. |
| 4 | "Instance administrator" is written in full. Stored role names are shown unchanged, including "Baseline Access". | "Administrator" is also an organization role, and every account in an organization is a member. |
| 5 | Browser paths such as `/orgs/{slug}/users` do not change. | Existing bookmarks and links keep working. |
| 6 | The token name is "personal access token", not "API token". | It says whose access the token carries. |
| 7 | The name is "connection secret", not "database secret". | It also covers SSH and TLS keys. |
| 8 | "Session" is written in full wherever it could be misread: sign-in, database, or organization access session. "Live session" is not used. | Ending the wrong one could leave a removed person connected to a database. |
| 9 | Code and developer documentation say "role binding", not "policy binding". | A policy is a rule or limit, not a way to give access. |
| 10 | "Instance administrator" is also written in full in comments. | It is the same person in the product and the code. |
| 11 | Engine, driver, and dialect have separate meanings. | A driver connects and runs SQL. An engine is more than its driver. |
| 12 | "Target database" is the customer's; "application database" is SQLWarden's own. | "Database" alone could mean either. |
| 13 | "Manual commit mode", not "manual mode". | It says what is manual. |
| 14 | "Organization access rules", not "org policy", for all roles and role bindings of an organization. | A policy is a rule or limit. |
| 15 | "Matching subjects", not "principals", for an account with its teams and memberships. | The principal is who makes one request. |
