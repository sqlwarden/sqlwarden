# SQLW-260 (PK1): package ownership review

## Approval state

**All decisions are made and all approved moves have landed.** The maintainer approved every row on 2026-12-22. SQLW-268 to SQLW-272 made the changes, SQLW-273 and SQLW-274 recorded no change, and SQLW-275 checked the result (see [Landed state](#landed-state)).

- **Rows 1 to 9, 11, 12 and 14 (moves and deletions):** "for 260, i agree with all the proposed moves". This answered a summary of the recommendations below, not the original tree in the ticket.
- **Rows 10, 13 and 15 to 19 (no change), the Go SDK and guards G1 to G3:** "sqlwarden does not offer go sdk. yes leave other packages where they are. report final package structure in kaneo. yes add the three import guards."

The review was made at `main` commit `55c6969b`, which includes SQLW-249 / PR #88. Module path: `github.com/sqlwarden`. The approval table, main findings, evidence and "Not verified" sections describe that commit, so "current path" and "today" mean the paths before the moves.

## Landed state

SQLW-275 compared the tree below with `go list ./...` for the Community, `enterprise` and `integration` builds. They match.

| | Community | `enterprise` |
|---|---|---|
| Packages at `55c6969b` | 94 | 96 |
| Deleted (rows 1 and 2) | -4 | -4 |
| Added later by SQLW-266: `internal/database/databasetest` | +1 | +1 |
| Packages now | 91 | 93 |

The moves do not change the count. The `integration` tag adds no package.

| Rows | Result | Ticket |
|---|---|---|
| 1, 2 | `cache`, `env`, `cookies` and `funcs` deleted | SQLW-268 |
| 3 | `pkg/result` → `internal/engine/result`; `pkg/` is gone | SQLW-269 |
| 4, 5 | `request`, `response` and `clientip` → `internal/web/*`; guards G1 and G2 added | SQLW-270 |
| 6 to 9 | `encrypt`, `smtp` and `version` → `internal/platform/*`; `community` → `internal/edition/community`; guard G3 added | SQLW-271 |
| 11, 12, 14 | `exports` → `internal/execution/resultstream`; `exportjob` → `internal/exports`; `filestore` → `internal/files/filestore` | SQLW-272 |
| 10, 13, 15 to 18 | no change | SQLW-271 to SQLW-274 |
| 19 | no change; `pagination` is now guarded as neutral | SQLW-275 |

### Compatibility effects

- **Go imports:** all old paths are gone, without forwarding packages. SQLWarden offers no Go SDK. `docs/upgrading.md` records the removal of `pkg/result`, the only moved package outside `internal/`.
- **`internal/exports` changed meaning.** It was the CSV stream and is now the authorized export workflow. A branch from before the moves can merge without a conflict and still use the wrong package.
- **Custom builds:** a build script with its own `-X` linker flags must use `github.com/sqlwarden/internal/platform/version`. The old path does not fail the build; `--version` then prints `(devel)`.
- **Internal error text:** export errors in logs start with `exports:` instead of `exportjob:`.
- **Unchanged by the moves:** routes, JSON, stored job types, encrypted data and configuration.

## Approval table

"Prod" and "Test" list importing packages over all build tags, without the `internal/` prefix. "Test" lists packages that import only from tests. "SILENT" marks a guard or build setting that stops working after the move without a failure.

| # | Current path → proposal | Owner | Consumers | Recommendation | Cycle, API or guard risk | Required guard and test changes | Ticket | Approval |
|---|---|---|---|---|---|---|---|---|
| 1 | `cache`, `env`, `cookies` → delete | none | Prod: none. Test: only their own tests. `cookies` is only `doc.go`. | **DELETE** | None found. Config reads the environment in `config/load.go`, not through `env`. | None. Remove their own tests with them; coordinate with SQLW-259. | PK2 / SQLW-268 | approved 2026-12-22 |
| 2 | `funcs` → delete, keep `now` and `uppercase` private in `smtp` | mailer | Prod: `smtp` | **DELETE, keep 2 helpers** | Template names are strings. `now` is used by `emails/example.tmpl`, `uppercase` by `emails/testdata/test.tmpl`. No embedded template uses the other helpers. Templates are parsed only from the embedded FS. `example.tmpl` has no Go caller. | `go mod tidy` moves `golang.org/x/text` to indirect. Add render tests for all templates, plain and HTML. | PK2 / SQLW-268 | approved 2026-12-22 |
| 3 | `pkg/result` → `engine/result` | engine | Prod: `engine`, `engine/cursor`, 5 engines (mysql, oracle, postgres, sqlite, sqlserver), `connection`, `execution`, `exports`, `query`, `web`. Test: `engine/enginetest`. | **MOVE** | Web's engine deny-list rejects the new path (loud). Web uses only `ResultSet`, `Column` and `Row`, in `handlers_connections.go` and `handlers_query_cursors.go`. | Add 3 aliases in `query`, next to its existing `metadata` aliases. Remove `pkg/result` from `webAllowedImports`; do not allow engine. Pin execute and cursor JSON. Correct `doc.go`, which describes a "value-or-error" type. Drop `pkg/**` from the `ci.yml` Docker filter. | PK3 / SQLW-269 | approved 2026-12-22 |
| 4 | `request`, `response` → `web/request`, `web/response` | web | Prod: `web` only. `response` imports `pagination`. | **MOVE** | Allow-list fails (loud). SILENT: the literal in `TestServicesDoNotImportTransportResponses` goes stale. The general web ban still covers authorization services. | Update the literals. Add G1 and G2 (below). | PK4A / SQLW-270 | approved 2026-12-22 |
| 5 | `platform/clientip` → `web/clientip` | web | Prod: `web` only | **MOVE** | SILENT: the "standard library only" rule matches the old path prefix. After the move a probe import was not caught. | Update the prefix in `imports_test.go`. Prove it with a rejected sample import. | PK4A / SQLW-270 | approved 2026-12-22 |
| 6 | `encrypt` → `platform/encrypt` | platform | Prod: `app`. Test: `credentials`, `database`, `services`, `web`. | **MOVE** | SILENT: the entry in `webForbiddenImports` goes stale. The allow-list still protects top-level web files, but not web subpackages. | Update `webForbiddenImports`. The platform leaf rule then covers it. Key format unchanged. | PK4B / SQLW-271 | approved 2026-12-22 |
| 7 | `smtp` → `platform/smtp` | platform | Prod: `services`, `settings`, `web` (only `ErrDisabled`) | **MOVE, after row 2** | The leaf rule rejects it while it imports `funcs` (loud). It also imports the root `assets` package, which the rule permits. | Update the web allow-list. Run render tests. | PK4B / SQLW-271 | approved 2026-12-22 |
| 8 | `version` → `platform/version` | platform | Prod: `cmd/sqlwarden`, `platform/observability` | **MOVE** | SILENT: linker flags in `Makefile`, `.goreleaser.yml` and `Dockerfile` (3 `-X` flags each). | Update all three files and the platform exception in `imports_test.go`. Build with a test version and check `--version`. | PK4B / SQLW-271 | approved 2026-12-22 |
| 9 | `community` → `edition/community` | edition | Prod: `cmd/sqlwarden`. Test: `app`, `web`. | **MOVE** | Imports only `edition`. The `edition` tree is exempt from the "`Can` only through the Requirer" rule, so this package gains the exemption. It is 13 lines and has no authorization. | Limit the exemption to `internal/edition` itself. Build both editions. | PK4B / SQLW-271 | approved 2026-12-22 |
| 10 | `assert` → `testutil/assert` | test support | Prod: none. Test: 10 packages; 58 files change. | **NO CHANGE** | No gain: `testutil` would hold one package. The repository already keeps domain test support beside its owner (`accesstest`, `audittest`, `executiontest`). | Add G3. It is missing today, before any move. | PK4B / SQLW-271 | no change accepted 2026-12-22 |
| 11 | `exports` → `execution/resultstream` | execution | Prod: `execution`, `execution/executiontest`, `exportjob`. Test: `web`. | **MOVE, after row 3** | No cycle: it imports only engine packages and `result`. `execution.Runtime.Stream` returns its `StreamResult`. The files/jobs ban matches `execution` exactly, so it does not cover this path. It did not cover `exports` either. | Extend the files/jobs ban to the `execution` subtree. | PK4C / SQLW-272 | approved 2026-12-22 |
| 12 | `exportjob` → `exports` | export workflow | Prod: `services`, `web` | **MOVE, separate PR after row 11** | It owns the synchronous download too, so "job" is misleading. The bundle field is already `Services.Exports`. The old path gets a new meaning, so open branches can mis-merge. The stored job type `export_query_csv` is defined in `jobs` and does not change. | Update `authzServicePackages`, `authzExemptMethods` and the web allow-list (all loud). Keep job type, error codes and `JobInput` JSON. | PK4C / SQLW-272 | approved 2026-12-22 |
| 13 | `connection` → `execution/connection` | execution | Prod: `execution`, `credentials`. Test: `web`, `engine/engines/sqlserver`. | **NO CHANGE now** | SILENT and security-relevant: `imports_test.go` compares the exact path in 2 rules and 1 deny entry. After the move, probe imports from `query`, `catalog` and `files` were not caught. Also, `credentials` would import a child of `execution`, while `execution` imports `credentials`. | None. Reconsider when the SSH input types leave `connection`. It could then become `execution/internal/connection`, enforced by the compiler. | PK4C / SQLW-272 | no change accepted 2026-12-22 |
| 14 | `filestore` → `files/filestore` | files | Prod: `app`, `files`. Test: `web`. | **MOVE** | No failure and no lost rule. It gains the `files` import bans. | None required. Coordinate with SQLW-279. | PK4C / SQLW-272 | approved 2026-12-22 |
| 15 | `revocation` → `execution/revocation` | neutral contract | Prod: `catalog`, `orgs`, `rbac`, `services` | **NO CHANGE** | `execution` does not import it, and it imports only the standard library. The move would make `orgs` and `rbac` import the `execution` subtree. | None. | PK4C / SQLW-272 | no change accepted 2026-12-22 |
| 16 | `password`, `token` → `identity/*` | shared primitives | Prod: `identity`, `orgs`. Test: `web`. | **NO CHANGE** | `orgs` uses both for invitations (`invitations.go`), and `identity` imports `orgs`. The move creates two-way coupling between the two trees, although Go accepts it. | None. | PK4D / SQLW-273 | no change accepted 2026-12-22 |
| 17 | `rbac` → `access/rbac` | RBAC administration | Prod: `orgs`, `services`, `web` | **NO CHANGE** | SILENT and security-relevant: rules use the first directory, so `rbac` would count as `access`. A direct evaluator `Can` call is caught today and was not caught after the move. The ban on importing `profile` was lost too. It also puts enforcement and administration in one tree. | None. | PK4D / SQLW-273 | no change accepted 2026-12-22 |
| 18 | `keyrotation` → `instance` | key rotation | Prod: `app`, `services`, `web` | **NO CHANGE** | It is one workflow with 3 internal imports (`access`, `audit`, `credentials`) and 3 stage ports. Instance account, admin and session methods use identity's stores. Instance settings belong to `settings`. A merged service would combine unrelated dependencies. | None. | PK4E / SQLW-274 | no change accepted 2026-12-22 |
| 19 | All other packages | as named today | `access`, `app`, `architecture`, `audit`, `catalog`, `config`, `credentials`, `database`, `edition`, `engine/**`, `execution`, `files`, `identity`, `jobs`, `orgs`, `pagination`, `platform/{invalidate,observability}`, `profile/**`, `query`, `query/completion`, `schema`, `services`, `settings`, `validator`, `web`, `ee`, `assets` | **NO CHANGE** | `pagination` is used by 8 packages (stores, services and `response`), so it must stay neutral. `validator` is used by `config` and services as well as web. SQLW-249 paths are correct. Create no empty `oidc`, `oauth` or `mcp` packages. | None. | PK5 / SQLW-275 | no change accepted 2026-12-22 |

## Final package structure

**This is the landed tree on 2026-12-22.** It is a record and is not updated; the current list is [Go Packages](sqlwarden-architecture.md#go-packages). The maintainer approved it on 2026-12-22. It replaces the proposed tree in the SQLW-260 and SQLW-254 descriptions.

`MOVED from` shows the path before the move. `ADDED by` marks a package that is newer than the approval.

```text
assets/                       embedded frontend, email templates, migrations
cmd/                          (directory only)
  sqlwarden/                  server entrypoint
deploy/                       (directory only)
  experimental/               (directory only)
    helm/                     Helm chart checks
ee/                           enterprise edition (enterprise build only)
  assets/                     enterprise migrations (enterprise build only)
internal/                     (directory only)
  access/                     RBAC enforcement
    accesstest/               test support
  app/                        composition root
  architecture/               import and contract guards
  assert/                     test helpers
  audit/                      audit events
    audittest/                test support
  catalog/                    connections, workspaces, environments
  config/                     process configuration
  connection/                 database sessions
  credentials/                target secrets
    credentialstest/          test support
  database/                   metadata persistence
    databasetest/             test support  <- ADDED by SQLW-266
  edition/                    edition extension boundary
    community/                Community edition  <- MOVED from internal/community
    editiontest/              test support
  engine/                     engine contracts and registry
    cancel/
    classifier/
    completion/               completion contracts
      core/                   shared completion algorithms
        completiontest/       test support
        mssql/
        mysql/
        oracle/
        postgres/
        sqlite/
    connectionspectest/       test support
    cursor/
    ddl/
    engines/<driver>/         11 drivers: cockroachdb, mariadb, mysql, neon, oracle, postgres, sqlite, sqlserver, supabase, tidb, yugabyte
    enginetest/               test support
    errcode/
    explain/
    metadata/
      build/
      metadatatest/           test support
    parser/
    result/                   normalized results  <- MOVED from pkg/result
    rewriter/
    safety/
    statement/
    transaction/
  execution/                  runtime contract and local runtime
    executiontest/            test support
    resultstream/             CSV result streaming  <- MOVED from internal/exports
  exports/                    authorized downloads and export jobs  <- MOVED from internal/exportjob
  files/                      workspace files
    filestore/                file content storage  <- MOVED from internal/filestore
  identity/                   accounts, sign-in, setup, instance administrators
  jobs/                       background jobs
  keyrotation/                encryption key rotation
  orgs/                       organizations, members, teams, invitations
  pagination/                 neutral page type
  password/                   password hashing
  platform/                   (directory only)
    encrypt/                  encryption and keyring  <- MOVED from internal/encrypt
    invalidate/               cache invalidation
    observability/            logging and request ids
    smtp/                     mailer  <- MOVED from internal/smtp
    version/                  build version  <- MOVED from internal/version
  profile/                    product profiles
    desktop/
    server/
  query/                      authorized query operations
    completion/               completion coordinator
  rbac/                       role and policy administration
  revocation/                 neutral session revocation contract
  schema/                     schema navigation and cache
    schematest/               test support
  services/                   service graph
  settings/                   instance, org and workspace settings
  token/                      JWT and opaque tokens
  validator/                  field validation
  web/                        HTTP transport
    clientip/                 client IP resolution  <- MOVED from internal/platform/clientip
    request/                  JSON decoding  <- MOVED from internal/request
    response/                 JSON responses  <- MOVED from internal/response
```

### Deleted packages (SQLW-268)

- `internal/cache`
- `internal/env`
- `internal/cookies`
- `internal/funcs`; its `now` and `uppercase` helpers are now private to `internal/platform/smtp`

The top-level `pkg/` directory is also gone, because `pkg/result` moved (SQLW-269).

### Proposed moves that were NOT adopted

Do not follow the ticket's original tree for these. They stay at their current paths. The approval table has the full reasons.

| Stays at | Rejected path | Reason |
|---|---|---|
| `internal/assert` | `internal/testutil/assert` | `testutil` would hold one package; other test support sits beside its owner (row 10) |
| `internal/connection` | `internal/execution/connection` | `credentials` imports it, and `execution` imports `credentials` (row 13) |
| `internal/revocation` | `internal/execution/revocation` | `orgs` and `rbac` would import the `execution` tree for a neutral contract (row 15) |
| `internal/password` | `internal/identity/password` | `orgs` uses it, and `identity` imports `orgs` (row 16) |
| `internal/token` | `internal/identity/token` | same as `password` (row 16) |
| `internal/rbac` | `internal/access/rbac` | the guards would treat it as `access` and stop checking it (row 17) |
| `internal/keyrotation` | `internal/instance` | it is one workflow; a merge would join unrelated dependencies (row 18) |

The original tree also listed `identity/oidc`, `identity/oauth` and `mcp`. They do not exist and are not part of this work.

## Main findings

1. **No proposed move creates a Go import cycle.** I applied every proposed move in a throwaway copy and ran `go list -deps -test ./...` for the Community, `enterprise` and `integration` tags. The reasons to reject a move are therefore ownership and guard strength, not compile errors.
2. **Some moves weaken `internal/architecture` without failing a test.** The guards compare literal paths or the first directory under `internal/`. After a move, a rule can stop matching while the test stays green. The affected moves are marked "SILENT" in the approval table.
3. **`pkg/result` has no reachable external importers through normal module resolution.** `go list -m github.com/sqlwarden@latest` fails with `invalid github.com import path "github.com/sqlwarden"`, and pkg.go.dev returns 404 for the package. Only a fork, a vendored copy or a `replace` directive could import it.
4. **A stale `-X` linker path does not fail the build.** In a scratch tree with `version` moved, the old flag path built with exit code 0 and `--version` printed `(devel)`. The new flag path printed the injected value.
5. **`internal/connection` cannot become compiler-private to execution yet.** `internal/credentials/credentials.go` aliases its `SSHConfig` and `SSHAuthMethod`.

## New guards (approved 2026-12-22)

**All three guards are in `internal/architecture`.** SQLW-270 added G1 and G2, SQLW-271 added G3, and SQLW-275 checked them with rejected sample imports.

- **G1 (row 4, SQLW-270): outside the `internal/web` tree, only `internal/app` may import `internal/web` or its subpackages in production.** Before, only listed owners were banned. Probe imports of web from `execution` and `edition` were not caught at baseline.
- **G2 (rows 4 and 5, SQLW-270): allow-list the imports of web subpackages.** `TestWebImportsAreAllowListed` parses only the top directory, so `web/response` could otherwise import `orgs` or `platform/encrypt` unnoticed. `request` and `clientip` use only the standard library; `response` may add `pagination`.
- **G3 (row 10, SQLW-271): production code must not import `internal/assert` or the `*test` support packages**, except support packages importing each other. A probe import of `assert` from `query` was not caught at baseline.

### Guard changes in SQLW-275

- `TestImportViolations` keeps a rejected sample for each rule in `importViolations`. Every package named in a sample must exist, so a later move fails the test instead of silently disabling a rule (main finding 2).
- The `.db` ratchet and the `services.Infra` check cover every package below `internal/web`, not only the top directory. The `services.Infra` check also finds a renamed import.
- `pagination`, `password`, `revocation`, `token` and `validator` may not import anything from this module. This keeps the packages from rows 15, 16 and 19 neutral.
- The web allow-list, the web bundle checks and the service method contract also read files that compile only with a build tag. Before, a file with the `enterprise` tag was skipped, in both editions.
- `cmd/` lost its exception from the `slog.Default()` rule, because no command used it.

## PR order and dependencies

This was the plan. The changes landed as commits per ticket, with row 14 before rows 4 and 5.

| Order | PR | Rows | Depends on |
|---|---|---|---|
| 1 | PK2: delete dead packages, trim `funcs` | 1, 2 | none |
| 2 | PK3: `pkg/result` to `engine/result` | 3 | none; before order 7, because both edit `exports/csv.go` |
| 3 | PK4A: web helpers; adds G1 and G2 | 4, 5 | PK2, PK3 |
| 4 | PK4B-1: `encrypt`, then `smtp` as separate commits or PRs | 6, 7 | row 7 needs row 2 |
| 5 | PK4B-2: `version` with linker flags | 8 | PK2, PK3 |
| 6 | PK4B-3: `community`; adds G3 | 9, 10 | PK2, PK3 |
| 7 | PK4C-1: `exports` to `execution/resultstream` | 11 | PK3 |
| 8 | PK4C-2: `exportjob` to `exports` | 12 | order 7 merged; no open branch using the old `exports` |
| 9 | PK4C-3: `filestore` | 14 | PK2, PK3; agree order with SQLW-279 |
| 10 | PK4D, PK4E: record no change | 13, 15 to 18 | none; accepted |
| 11 | PK5: docs, README and guard check | all | all above |

Each PR updates its own paths in `CLAUDE.md`, `README.md` and `docs/sqlwarden-architecture.md`. `docs/adding-a-database-engine.md` mentions only `internal/connection`, which stays.

## Overlap with SQLW-248

- D, "execution imports schema/exports": row 11 makes the `exports` half an internal edge. The `schema` half remains.
- D, "`RotateSMTPPassword` is unauthorized and exported": not solved by moving `keyrotation`. It stays in SQLW-248.
- C, "TLS/SSH document shapes in catalog and credentials": solving this could remove the `credentials` → `connection` import that blocks row 13.
- D, `Infra` and transaction adapters: SQLW-278 owns these. Rows 11 and 12 change import paths in the same `services.go`.
- B, "revocation reaching only the local runtime": behavior, not package location. Row 15 leaves it open.

## Evidence and commands

These are the review results at `55c6969b`, before any move. Each ticket's handoff in Kaneo has the results for its change.

| Check | Result |
|---|---|
| `go list -deps -test ./...`, Community and `enterprise` | pass (94 and 96 packages from `go list ./...`) |
| `go build ./...`, both editions | pass |
| `go test -count=1 ./internal/architecture`, both editions | pass |
| Baseline tests: `smtp`, `version`, `revocation`, `exports`, `filestore`, `funcs`, `cache`, `env`, `pkg/result`; with `enterprise`: `cmd/sqlwarden`, `community` | pass |
| Import graph from `go list -json` for no tag, `enterprise`, `integration`, and both | source of the consumer columns |
| Scratch copy, each move alone, guards unchanged | no cycles; guard results are in the table |
| Scratch copy, rows 1 to 9, 11, 12 and 14 together, with only guard literals updated | architecture tests, `go build` and `go vet` pass for both editions; `go vet -tags integration` passes for the Oracle engine; tests of the moved packages, `files`, `edition` and `query` pass |
| Same scratch copy, `go mod tidy -diff` | one expected difference: `golang.org/x/text` becomes indirect |

To reproduce a probe: move the directory, rewrite its import paths outside `internal/architecture`, add a file with a blank import of the package to the importing package, and run `go test ./internal/architecture`.

Other places checked: there are no `go:generate` directives and no `go.work`. `scripts/` contains no package paths. `ci.yml` names the Oracle engine and completion paths, which stay, and `pkg/**` (row 3). Embedded files are in `assets` and `ee/assets`, and neither moves. `ee` imports only `audit`, `edition` and `ee/assets` in production.

## Not verified

These were open when the review was written. The full test suite has since run after the moves (SQLW-275).

- The full test suite was not run, at baseline or on the scratch copy. The `web` and `database` suites were compiled with `go vet` only.
- Oracle integration tests were compiled, not run.
- Docker and GoReleaser builds were not run. Only a direct `go build -ldflags` was checked.
- Unmerged branches were not checked for use of the moved paths.
- CodeGraph had no index in this worktree, so I built one (ignored by git). It has no `codegraph_*` tools in this session, so I used its CLI. It reported no callers for the `TemplateFuncs` variable, which `smtp/mailer.go` does use. The consumer columns therefore come from `go list`, not CodeGraph.

## Maintainer decisions

All were made on 2026-12-22.

1. **Moves and deletions (rows 1 to 9, 11, 12 and 14):** approved.
2. **No-change rows (10, 13 and 15 to 19):** accepted.
3. **Go API:** SQLWarden offers no supported Go SDK, so `pkg/` can be removed when `pkg/result` moves (SQLW-269).
4. **Guards G1 to G3:** approved.
