# What An Agent Can Still Change

This file is the source for the user documentation about agent access and for the hints in the UI (SQLW-355). Agent access is not available yet.

SQLWarden runs every query of an agent in the read-only mode of the database and refuses SQL that is not a read. No database refuses everything in that mode. A query can call a function, and some functions can still change something.

## Use A Restricted Database Login

This is the protection that counts. Give the connection a database login that can only read what the agent needs:

- It can read only the tables and views that the agent needs.
- It owns no tables, functions, or other objects.
- It cannot run functions that change data.
- It is not an administrator.

For example, Maria's agent reports on orders. Its login can read `orders` and nothing else. If the agent calls a function that changes prices, the database refuses, whatever the function does.

## By Database

The list says what the read-only mode does not stop. The tested versions and the technical details are in the [table in the architecture document](sqlwarden-architecture.md#authorization-evaluation).

| Database | What an agent may still do | How to prevent it |
| --- | --- | --- |
| PostgreSQL | End another user's database session, hold a lock that other programs wait for, or write to another database through `dblink`. | Do not make the login a superuser. Do not give it the right to end other sessions or to use `dblink`. Everyone can take advisory locks, so check whether your programs use them. |
| MySQL | Hold a named lock that other programs wait for, or change a temporary table that already exists in its own session. | Do not let the login create temporary tables or run your functions. Everyone can take named locks, so check whether your programs use them. |
| MariaDB | Hold a named lock that other programs wait for. | Everyone can take named locks, so check whether your programs use them. |
| YugabyteDB | Change settings of its own session until the query ends. | Nothing to do. Other users do not notice it. |
| CockroachDB | Change settings of its own session. | Nothing to do. Other users do not notice it. |
| SQLite | Nothing that SQLWarden lets through. | Make the file read-only for SQLWarden if nobody has to change it. |
| Oracle | Change data through a function that saves its changes on its own, and use up numbers of a sequence. | See below. |

Agents cannot run queries on other databases yet.

## Oracle

### Functions That Save Their Changes On Their Own

An Oracle function can be written so that it saves its changes at once, separately from the query that calls it. Oracle calls this an autonomous transaction. Programs often use it to write a log. The read-only mode does not stop it, and nothing undoes the change.

For example, `sales.log_visit` adds a row to `visits` on its own. When an agent runs `SELECT sales.log_visit FROM dual`, the row is saved.

An administrator finds these functions with:

```sql
SELECT DISTINCT owner, name, type
FROM dba_source
WHERE UPPER(text) LIKE '%AUTONOMOUS_TRANSACTION%'
  AND owner IN (SELECT username FROM dba_users WHERE oracle_maintained = 'N')
ORDER BY owner, name;
```

The search does not find code that was wrapped to hide its text. A function can also call a procedure from the list. Without administrator rights, sign in with the login of the agent and search what it can see. The list then also has packages of Oracle itself:

```sql
SELECT DISTINCT owner, name, type
FROM all_source
WHERE UPPER(text) LIKE '%AUTONOMOUS_TRANSACTION%'
ORDER BY owner, name;
```

Then check who may run them. A right that is given to `PUBLIC` is given to every login. Here the login of the agent is `AGENT_READER`:

```sql
SELECT grantee, owner, table_name
FROM dba_tab_privs
WHERE privilege = 'EXECUTE'
  AND grantee IN ('PUBLIC', 'AGENT_READER')
  AND owner IN (SELECT username FROM dba_users WHERE oracle_maintained = 'N')
ORDER BY owner, table_name;
```

If the login has roles, add their names to the list. Take a right away with:

```sql
REVOKE EXECUTE ON sales.log_visit FROM PUBLIC;
```

A view can call such a function for everyone who may read the view, also without the right to run the function. Find these views with the query below, and do not let the agent read them:

```sql
SELECT owner, name
FROM dba_dependencies
WHERE type = 'VIEW'
  AND referenced_owner = 'SALES'
  AND referenced_name = 'LOG_VISIT';
```

### Sequences

A query can take the next number of a sequence, which leaves a gap. For example, the next order gets the number 1002 instead of 1001. Do not give the login any right on sequences.

### A Login For An Agent

```sql
CREATE USER agent_reader IDENTIFIED BY "choose-a-password";
GRANT CREATE SESSION TO agent_reader;
GRANT READ ON sales.orders TO agent_reader;
```

`READ` is better than `SELECT` here, because it does not allow locking rows.
