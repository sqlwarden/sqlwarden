# SQLWarden Glossary

Use these words in the UI, error messages, and user documentation. Names used only in code, storage, and the API are in [Names that stay as they are](#names-that-stay-as-they-are).

## People and membership

| Term | Definition | Example |
| --- | --- | --- |
| **Account** | One person's identity on a SQLWarden instance. | Ana signs in with the account `ana@example.com`. |
| **Member** | An account that belongs to an organization. | Ana's account is a member of Acme but not of Globex. |
| **Workspace member** | An organization member who has been added to a workspace, directly or through a team. Always write "workspace member" in full. | Ana is a member of Acme and a workspace member of Billing. |
| **Team** | A named group of members in one organization. "Team member" is always written in full. | The Data team is added to the Billing workspace. |
| **Invitation** | An offer to join an organization, sent to an email address. | Ana accepts an invitation and becomes a member of Acme. |
| **Instance administrator** | An account that manages the whole SQLWarden instance. This gives no access inside organizations. | Sam creates accounts, but cannot open Acme's connections. |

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
| **Database session** | A live link from SQLWarden to a database, opened through a connection by one account. | Ana connects to "Billing primary", which opens a database session. |

**Connection or database session?** The connection is the saved configuration; the database session is what opens when you connect. Disconnecting ends the session and keeps the connection.

**Which session?** Never write "session" alone where both could apply. Write "sign-in session" or "database session".

## Access

| Term | Definition | Example |
| --- | --- | --- |
| **Permission** | One allowed action. | "Run read queries" is a permission. |
| **Role** | A named set of permissions. A role does nothing until it is assigned. | "Analyst" contains "View connections" and "Run read queries". |
| **Role assignment** | Gives one role to an account, a team, or all members, on one resource. Developer documentation calls this a role binding. | The Data team has Analyst on the Production environment. |
| **Policy** | A rule or limit that applies to an instance, an organization, or a connection, whoever is acting. | "Saved secrets cannot be revealed" is an organization policy. |

**Permission, role, or role assignment?** "Run read queries" is a permission. "Analyst" is a role that contains it. "Data team has Analyst on Production" is the role assignment.

**Policy or assignment?** An assignment gives access to someone. A policy limits what anyone can do. Ana can be assigned a role that reveals secrets, and an organization policy can still turn revealing off.

## Programs and credentials

SQLWarden does not offer clients, grants, or personal access tokens yet. These definitions reserve the words.

| Term | Definition | Example |
| --- | --- | --- |
| **Client** (not available yet) | A program that asks to use SQLWarden for an account. | A reporting tool is a client. |
| **Grant** (not available yet) | One account's approval for one client, with stated limits. | Ana lets the reporting tool read from Acme. Removing that grant does not remove the client. |
| **Personal access token** (not available yet) | A credential an account creates so its own scripts can call SQLWarden. | Ana's nightly script sends her token to SQLWarden. |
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

Terms such as principal, subject, role binding, ceiling, org access session, runtime, navigator, driver, and DSN belong in [the architecture document](sqlwarden-architecture.md), not in the UI or user documentation.

## Wording changes to apply

The product does not follow this glossary everywhere yet. This section lists what remains and can be deleted once the changes are made. Line numbers are from commit `55c6969b`. UI paths are relative to `frontend/src/`; `W/` means `routes/orgs.$org_slug.workspaces.$workspace_id`.

| # | Old | Preferred | Where | Exceptions |
| --- | --- | --- | --- | --- |
| 1 | User, for a person on the instance | Account | `routes/administration.tsx:29`; `routes/administration.index.tsx:22,51`; `routes/administration.users.tsx:57-316`; `routes/administration.instance.tsx:644,661,679` | Path `/administration/users` |
| 2 | User, for a person in an organization | Member | `routes/orgs.$org_slug.users.tsx:78-304`; `routes/orgs.$org_slug.users.$account_id.tsx:123-566`; `routes/orgs.$org_slug.teams.tsx:171`; `routes/orgs.$org_slug.teams.$team_slug.tsx:152-542`; `routes/orgs.$org_slug.policies.tsx:88-421`; `routes/orgs.$org_slug.policies.$binding_id.tsx:372,376`; `components/access-control/PolicyTablePrimitives.tsx:13,15` | Wire value `account`. The navigation already says "Members" (`routes/orgs.$org_slug.tsx:252,356`) while the page title says "Users". |
| 3 | User, for a person in a workspace | Workspace member | `W.users.tsx:136-517`; `W.teams.tsx:164`; `W.policies.tsx:99-799`; `W.policies.$binding_id.tsx:390-396`; `components/access-control/PolicyTablePrimitives.tsx:16` | Wire value `workspace_members` |
| 4 | "Only users who already have…" | "Only members who already have…" | `internal/web/handlers_policy.go:26,28`; `lib/permissions.ts:103` | None |
| 5 | All users, All org users, all members | All members | `routes/orgs.$org_slug.policies.tsx:90,324,344,370`; `routes/orgs.$org_slug.policies.$binding_id.tsx:376`; `W.policies.tsx:101,408,728,798`; `W.policies.$binding_id.tsx:394` | Wire value `org_members` |
| 6 | Policy binding, policy, binding, for access given to someone | Role assignment | `routes/orgs.$org_slug.policies.tsx:106-657`; `routes/orgs.$org_slug.policies.$binding_id.tsx:105-339`; `W.policies.tsx:106-772`; `W.policies.$binding_id.tsx:109-357`; `routes/orgs.$org_slug.roles.tsx:212,213,265,287,309,598`; `routes/orgs.$org_slug.roles.$role_id.tsx:375`; `W.roles.tsx:229,230,290,312,334,660`; `W.roles.$role_id.tsx:395`; `W.settings.tsx:209`; `W.tsx:88,89`; `routes/orgs.$org_slug.settings.general.tsx:371`; `routes/orgs.$org_slug.tsx:262,366`; `lib/permissions.ts:162`; `internal/web/handlers_policy.go:23,28,204`; `internal/access/permissions.go:116,117` (labels and descriptions) | API paths, `policy:*`, audit actions, PostgreSQL table policies. Decision 1. |
| 7 | Bind a role | Assign a role | `routes/orgs.$org_slug.policies.tsx:344`; `W.policies.tsx:387` | The button and dialog title already say "Assign role". |
| 8 | Subject, Subject type | "Assigned to" (column), "Assign to" (field) | `routes/orgs.$org_slug.policies.tsx:350,478`; `W.policies.tsx:387,393,580`; messages in `internal/rbac/policies.go:106,109` and `internal/rbac/workspace.go:329,332` | Field keys `subject_type`, `subject_id` |
| 9 | Capabilities, for what a role contains | Permissions | `routes/orgs.$org_slug.roles.tsx:353`; `routes/orgs.$org_slug.roles.$role_id.tsx:339`; `W.roles.tsx:415`; `W.roles.$role_id.tsx:359` | Engine and edition capabilities in developer docs |
| 10 | System role | Built-in role | `routes/orgs.$org_slug.roles.tsx:557,578`; `routes/orgs.$org_slug.roles.$role_id.tsx:267`; `W.roles.tsx:619,640`; `W.roles.$role_id.tsx:287` | `is_builtin`; "System" theme; system schemas |
| 11 | "Member" shown for the role Baseline Access | Baseline Access | `routes/orgs.$org_slug.users.$account_id.tsx:262,657` | Decision 4. The member list shows the stored name (`routes/orgs.$org_slug.users.tsx:388,538`), so the two pages disagree. |
| 12 | Administrator, admin, instance admin, for the instance | Instance administrator | `routes/administration.tsx:30`; `routes/administration.index.tsx:28,29`; `routes/administration.administrators.tsx:52-245`; `routes/setup.tsx:353`; `internal/web/handlers_auth.go:33` | `/admins`, `instance_admin.*`. `routes/login.tsx:116` is already correct. |
| 13 | "You will own this organization as its first admin." | "You will be this organization's first owner." | `routes/setup.tsx:357` | None. Setup assigns Owner, not Administrator. |
| 14 | Active session, connection session, session, for a database | Database session | `W.connections.tsx:341`; `components/ide/DatabasePanel.tsx:1115`; `components/ide/sessionErrors.ts:26`; `components/ide/useTransactionMode.ts:47,64,82`; `routes/orgs.$org_slug.settings.general.tsx:290,303`; `internal/web/handlers_connections.go:112`; `internal/web/execution_runtime.go:15,16` | `X-Warden-Session`; "live session" in developer docs; the Connect and Disconnect commands |
| 15 | Auth session, org access session, session, for sign-in | Sign-in session | `routes/administration.instance.tsx:406,408,450,453`; `docs/configuration.md:29` | `auth_sessions`, `org_access_sessions`, developer docs |
| 16 | Login, as a noun or page title | Sign in | `routes/login.tsx:24` | Paths `/login`, `/auth/login` |
| 17 | DSN, in permission descriptions | Connection secrets, connection settings | `internal/access/permissions.go:106,107` | `db.dsn`; developer docs |
| 18 | API token, personal API token | Personal access token | `routes/settings.tsx:28`; `routes/settings.api-tokens.tsx:12,16,17` | Path `/settings/api-tokens`; `CredentialAPIKey`. Decision 6. |
| 19 | "Deployment targets for this workspace.", "Group connections by deployment environment." | "Groups of connections in this workspace." | `W.tsx:64`; `W.environments.tsx:241` | Decision 2. The `env:deploy` permission keeps its name. |
| 20 | Driver, in user-facing text | Database type, or "this database" | `W.connections.tsx:169`; `routes/administration.instance.tsx:642`; `components/ide/navigator/SchemaNavigator.tsx:102`; `components/ide/object-detail/ObjectDetailView.tsx:274`; `components/ide/schemaEditCapability.ts:9`; `internal/web/handlers_schema.go:90-108`; `internal/web/execution_runtime.go:67-79`; `internal/exportjob/errors.go:93` | `driver` field; `db.driver` |
| 21 | Backend, for where history and favorites are kept | Server | `routes/orgs.$org_slug.settings.runtime.tsx:85,91,523,609,671,695` | Setting value `backend`; storage backend in `docs/configuration.md` |
| 22 | Org, orgs | Organization | `routes/administration.index.tsx:51`; `routes/administration.tsx:24`; `W.policies.tsx:728`; `W.policies.$binding_id.tsx:394` | `/orgs`, `org_id`, `org:*` |
| 23 | IDE | Editor | `components/ide/EditorGroup.tsx:321` | Path `/ide`; code names |
| 24 | Roles and policies | Roles and role assignments | `README.md:34` | Decision 1 |

## Decisions

Approved by the maintainer on 2026-12-22.

| # | Decision | Reason |
| --- | --- | --- |
| 1 | The UI calls a role binding a "role assignment". "Policy" is only for rules and limits. | One word was used for both giving access and limiting it. |
| 2 | Adding environments is optional, but every connection belongs to one. | Each workspace starts with Default, and `connections.environment_id` is `NOT NULL`. |
| 3 | "Member" alone means an organization member. "Workspace member" and "team member" are written in full. | The three memberships are separate. |
| 4 | "Instance administrator" is written in full. Stored role names are shown unchanged, including "Baseline Access". | "Administrator" is also an organization role, and every account in an organization is a member. |
| 5 | Browser paths such as `/orgs/{slug}/users` do not change. | Existing bookmarks and links keep working. |
| 6 | The token name is "personal access token", not "API token". | It says whose access the token carries. |
| 7 | The name is "connection secret", not "database secret". | It also covers SSH and TLS keys. |
