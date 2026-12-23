# Contributing to SQLWarden

Thank you for contributing to SQLWarden! This document provides guidelines for contributing to the project.

## License and contributions

SQLWarden is licensed under the [GNU Affero General Public License v3.0 only](LICENSE) (`AGPL-3.0-only`).

External contributions require acceptance of the [Contributor License Agreement](CLA.md). The CLA lets the project distribute your contribution under the AGPL and under other licenses, including commercial ones, while you keep ownership of your work. To accept it, comment `I have read the CLA Document and I hereby sign the CLA` on your pull request. Pull requests cannot be merged until the CLA is accepted.

Open an issue before investing substantial effort in a change.

## Conventional Commits

This project uses [Conventional Commits](https://www.conventionalcommits.org/) for commit messages. This enables automatic changelog generation and semantic versioning.

### Commit Message Format

Each commit message should follow this format:

```
<type>(<scope>): <subject>

<body>

<footer>
```

#### Type

Must be one of the following:

- **feat**: A new feature
- **fix**: A bug fix
- **docs**: Documentation only changes
- **style**: Changes that do not affect the meaning of the code (white-space, formatting, etc)
- **refactor**: A code change that neither fixes a bug nor adds a feature
- **perf**: A code change that improves performance
- **test**: Adding missing tests or correcting existing tests
- **build**: Changes that affect the build system or external dependencies
- **ci**: Changes to CI configuration files and scripts
- **chore**: Other changes that don't modify src or test files
- **revert**: Reverts a previous commit

#### Scope (Optional)

The scope should be the name of the package affected (e.g., `database`, `api`, `auth`, etc.)

#### Subject

The subject contains a succinct description of the change:

- Use the imperative, present tense: "change" not "changed" nor "changes"
- Don't capitalize the first letter
- No period (.) at the end

#### Examples

```
feat(auth): add JWT token validation

This implements JWT token validation middleware to ensure
all authenticated requests have valid tokens.

Closes #123
```

```
fix(database): prevent SQL injection in user queries

Updates the user query builder to use parameterized queries
instead of string concatenation.
```

```
docs: update installation instructions in README
```

```
perf(api): improve response time for /users endpoint
```

### Breaking Changes

Breaking changes should be indicated by an exclamation mark `!` before the colon:

```
feat(api)!: remove deprecated /v1/users endpoint

BREAKING CHANGE: The /v1/users endpoint has been removed.
Use /v2/users instead.
```

### Pull Request Title

Pull request titles must also follow the conventional commits format. For squash-merged PRs the title becomes the resulting commit message on `main`, so keep it conventional. For rebase-merged PRs, each individual commit must follow conventional commits as well — see [Merge Strategy](#merge-strategy).

## Development Workflow

1. Fork the repository
2. Create a feature branch (`git checkout -b feat/amazing-feature`)
3. Make your changes
4. Write tests for your changes
5. Ensure all tests pass (`make test`, and `make frontend/test` for frontend changes)
6. For Go changes, run the [Go quality check](#go-quality-check) (`make lint/go`)
7. Commit your changes using conventional commits
8. Push to your fork
9. Open a pull request with a conventional commit title and complete the repository's pull request template

## Go Quality Check

`make lint/go` checks Go formatting, `go vet` and the rules in `.golangci.yml` on the Community and Enterprise builds. It changes no files and downloads the pinned linter itself. The **Go Quality** job on every pull request runs the same command, after `go mod tidy -diff` and `go mod verify`. If a pull request changes nothing the check reads, the job passes without running it.

Fix a finding instead of suppressing it. If a fix would make the code worse, for example splitting one declarative test table, add an exception:

- Put `//nolint:<linter> // <reason>` on the smallest declaration or line that needs it. The reason must say why the code is better as it is.
- Do not use a bare `//nolint`, a directive for a whole file, or a directive that suppresses nothing. CI rejects them.
- List each new exception in the pull request description, so that a reviewer can accept or reject it.
- To disable a rule or add an exclusion in `.golangci.yml`, explain the reason in a comment there and in the pull request. Do not lower a rule to make one change pass.

## Frontend Tests

Install these first:

- Node.js 24. `.nvmrc` holds the exact version that CI uses; `nvm install` reads it. Node.js 26 also works.
- Bun 1.3.10, which installs the packages and starts the scripts.

Then run:

```sh
make frontend/install
make frontend/test
```

The **Frontend** job on every pull request that changes the frontend runs `make frontend/test` too. The result must not depend on your time zone, language or computer speed. When you write a test:

- Build dates from local calendar days, and compute expected dates and numbers with the same `Intl` options as the product. To test a time zone, set it in the test, as `relativeTime.test.ts` does.
- Wait for a condition with `findBy*` or `waitFor`, not for a fixed time. Use fake timers for a delay such as a debounce.

If your computer is low on memory, use fewer workers: `cd frontend && bun run test --maxWorkers=2`.

## Dependency Vulnerability Checks

The **Security** workflow runs two checks every week. You can also run them yourself:

- `make vuln/go` runs `govulncheck` on the Go code.
- `make vuln/frontend` runs `bun audit` and builds the web app in both editions. It fails only if a vulnerable package version is part of a build, and lists the vulnerable development and test tools without failing. Run `make frontend/install` first.

Prefer an update over an entry in `overrides`. If an override is the only way, say in the pull request why it is needed and when it can go.

## Merge Strategy

`main` is kept linear. A PR must be rebased onto the latest `main` before it merges. If another PR merges first, rebase onto the new `main` rather than merging `main` into your branch.

Whether a PR is squash merged or rebase merged depends on what its commit history represents:

- **Squash merge** — the PR is a single feature or fix, even if the branch has many small, incremental commits made for review convenience. Those commits are collapsed into one commit on `main`, using the PR title as the message.
- **Rebase merge** — the PR is a list of independent changes, where each commit is a complete feature or fix in its own right and should remain visible as its own commit in `main`'s history. Every commit in the branch must independently follow conventional commits.

A PR must not mix both patterns: a list of independently meaningful commits alongside a separate run of small commits that only make sense squashed together as one feature. Split that PR in two instead:

1. One PR with only the independently meaningful commits, rebase merged.
2. One PR with the feature's full incremental history, squash merged.

## Release Process

Releases are automated using release-please:

1. Commit messages following conventional commits determine version bumps:
   - `feat:` commits trigger a minor version bump
   - `fix:` commits trigger a patch version bump
   - `BREAKING CHANGE:` or `!` triggers a major version bump

2. When commits are pushed to `main`, release-please creates/updates a release PR

3. When the release PR is merged:
   - A new tag is created
   - A GitHub release is created with changelog
   - GoReleaser builds and uploads binaries for multiple platforms
   - The Docker workflow publishes a multi-architecture image to GHCR

Release candidates are created manually through the **Release Candidate**
GitHub Actions workflow after Release Please has opened the stable release PR.
Use a version such as `0.10.0-rc.1`. Candidates are GitHub prereleases with
downloadable archives, checksums, and a version-specific GHCR image.

Release candidates do not modify `CHANGELOG.md` or the Release Please manifest.
Their GitHub release notes are cumulative from the previous stable release. The
eventual stable release therefore retains one complete changelog covering the
previous stable version through the new stable version. Never reuse an RC
number; fixes require a new candidate.

See [the release process](.github/RELEASE_PROCESS.md) for operator instructions.

## Questions?

If you have questions about contributing, please open an issue for discussion.
