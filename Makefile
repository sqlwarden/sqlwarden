# ==================================================================================== #
# HELPERS
# ==================================================================================== #

## help: print this help message
.PHONY: help
help:
	@echo 'Usage:'
	@sed -n 's/^##//p' ${MAKEFILE_LIST} | column -t -s ':' |  sed -e 's/^/ /'


# ==================================================================================== #
# QUALITY CONTROL
# ==================================================================================== #

# `go run` builds these versions with the Go toolchain selected by go.mod, so a
# globally installed copy is never used.
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
GOVULNCHECK := go run golang.org/x/vuln/cmd/govulncheck@v1.11.0

# Together with the untagged Community build, these tags compile every Go file
# except the engine_onboarding development aids, which enterprise builds exclude.
LINT_TAGS := enterprise,integration
ONBOARDING_PACKAGES := ./internal/engine/classifier ./internal/query
# The services package exercises several container-backed engines under the race detector.
GO_TEST_TIMEOUT ?= 30m

## audit: run quality control checks
.PHONY: audit
audit: test
	go mod tidy -diff
	go mod verify
	$(MAKE) lint/go
	$(MAKE) vuln/go

## lint/go: check Go formatting, vet and mandatory lint rules without changing files
.PHONY: lint/go
lint/go:
	@echo 'gofmt -l'
	@files="$$(find . \( -path './.*' -o -path ./frontend/node_modules \) -prune -o \
		-type f -name '*.go' -exec "$$(go env GOROOT)/bin/gofmt" -l {} +)" || exit 1; \
	if [ -n "$$files" ]; then \
		printf 'These files need gofmt:\n%s\n' "$$files" >&2; \
		exit 1; \
	fi
	go vet ./...
	go vet -tags $(LINT_TAGS) ./...
	go vet -tags engine_onboarding $(ONBOARDING_PACKAGES)
	$(GOLANGCI_LINT) run ./...
	$(GOLANGCI_LINT) run --build-tags $(LINT_TAGS) ./...
	$(GOLANGCI_LINT) run --build-tags engine_onboarding $(ONBOARDING_PACKAGES)
	SQLWARDEN_GOLANGCI_LINT='$(GOLANGCI_LINT)' go test -count=1 ./internal/architecture

## vuln/go: check Go dependencies for known vulnerabilities
.PHONY: vuln/go
vuln/go:
	$(GOVULNCHECK) ./...

## vuln/frontend: check frontend packages for known vulnerabilities; fails only for packages in the shipped web app
.PHONY: vuln/frontend
vuln/frontend:
	cd frontend && bun run audit:shipped

## test: run all tests (use VERBOSE=1 for verbose output)
.PHONY: test
test: test/community
	go test $(if $(VERBOSE),-v) -race -tags engine_onboarding $(ONBOARDING_PACKAGES)

.PHONY: test/community
test/community:
	go test $(if $(VERBOSE),-v) -race -buildvcs -timeout=$(GO_TEST_TIMEOUT) ./...

## test/enterprise: run the tests that differ in the enterprise build; `make test` covers the rest
.PHONY: test/enterprise
test/enterprise:
	packages=$$(./scripts/enterprise-test-packages.sh) && go test $(if $(VERBOSE),-v) -tags enterprise -race -buildvcs -timeout=$(GO_TEST_TIMEOUT) $$packages

## test/cover: run all tests and display coverage (use VERBOSE=1 for verbose output)
.PHONY: test/cover
test/cover:
	go test $(if $(VERBOSE),-v) -race -buildvcs -coverprofile=/tmp/coverage.out ./...
	go tool cover -html=/tmp/coverage.out

## upgradeable: list direct dependencies that have upgrades available
.PHONY: upgradeable
upgradeable:
	@go run github.com/oligot/go-mod-upgrade@latest

# ==================================================================================== #
# DEVELOPMENT
# ==================================================================================== #

## tidy: tidy modfiles and format .go files
.PHONY: tidy
tidy:
	go mod tidy -v
	go fmt ./...

## hooks/install: install repository-managed git hooks
.PHONY: hooks/install
hooks/install:
	./scripts/install-git-hooks.sh

## frontend/install: install frontend dependencies
.PHONY: frontend/install
frontend/install:
	cd frontend && bun install

## frontend/build: build the frontend and output to assets/static
.PHONY: frontend/build
frontend/build:
	cd frontend && bun run build
	@touch assets/static/.gitkeep

## frontend/lint: lint frontend source files
.PHONY: frontend/lint
frontend/lint:
	cd frontend && bun run lint

## frontend/format: format frontend source files
.PHONY: frontend/format
frontend/format:
	cd frontend && bun run format

## frontend/format/check: verify frontend source formatting
.PHONY: frontend/format/check
frontend/format/check:
	cd frontend && bun run format:check

## frontend/typecheck: type-check frontend source files
.PHONY: frontend/typecheck
frontend/typecheck:
	cd frontend && bun run typecheck

## frontend/test: run the frontend tests, as CI does
.PHONY: frontend/test
frontend/test:
	cd frontend && bun run test

## frontend/dev: run the frontend dev server with API proxy to the backend
.PHONY: frontend/dev
frontend/dev:
	cd frontend && bun run dev

## frontend/dev-expose: run the frontend dev server with API proxy to the backend and expose on 0.0.0.0
.PHONY: frontend/dev-expose
frontend/dev-expose:
	cd frontend && bun run dev-expose

## build: build the cmd/sqlwarden application (builds frontend first)
.PHONY: build
build: frontend/build
	@echo "Building sqlwarden..."
	@mkdir -p dist
	go build -ldflags="-s -w -X github.com/sqlwarden/internal/platform/version.version=dev -X github.com/sqlwarden/internal/platform/version.commit=$$(git rev-parse --short HEAD 2>/dev/null || echo unknown) -X github.com/sqlwarden/internal/platform/version.date=$$(date -u +%Y-%m-%dT%H:%M:%SZ)" -o=dist/sqlwarden ./cmd/sqlwarden

## build/release: build the application for release (requires goreleaser)
.PHONY: build/release
build/release:
	@if ! command -v goreleaser &> /dev/null; then \
		echo "goreleaser is not installed. Install it with: go install github.com/goreleaser/goreleaser@latest"; \
		exit 1; \
	fi
	goreleaser build --snapshot --clean
	
## run: run the cmd/sqlwarden application
.PHONY: run
run: build
	LOG_FORMAT=text ./dist/sqlwarden

## run/live: run the application with reloading on file changes
.PHONY: run/live
run/live:
	go run github.com/cosmtrek/air@v1.43.0 \
		--build.cmd "make build" --build.bin "make run" --build.delay "100" \
		--build.exclude_dir "assets/static,frontend" \
		--build.include_ext "go, tpl, tmpl, html, css, scss, js, ts, sql, jpeg, jpg, gif, png, bmp, svg, webp, ico" \
		--misc.clean_on_exit "true"


# ==================================================================================== #
# SQL MIGRATIONS
# ==================================================================================== #

## migrations/new name=$1: create a new database migration for both postgres and sqlite
.PHONY: migrations/new
migrations/new:
	go run -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@latest create -seq -ext=.sql -dir=./assets/migrations_postgres ${name}
	go run -tags 'sqlite' github.com/golang-migrate/migrate/v4/cmd/migrate@latest create -seq -ext=.sql -dir=./assets/migrations_sqlite ${name}

## migrations/up: apply all up database migrations (use DB_DRIVER=postgres or DB_DRIVER=sqlite)
.PHONY: migrations/up
migrations/up:
	@if [ -z "$(DB_DSN)" ]; then \
		echo "Error: DB_DSN is required. Example: make migrations/up DB_DRIVER=sqlite DB_DSN=sqlwarden.db"; \
		exit 1; \
	fi
	@if [ -z "$(DB_DRIVER)" ]; then \
		echo "Error: DB_DRIVER is required. Use DB_DRIVER=postgres or DB_DRIVER=sqlite"; \
		exit 1; \
	fi
	@if [ "$(DB_DRIVER)" != "postgres" ] && [ "$(DB_DRIVER)" != "sqlite" ]; then \
		echo "Error: DB_DRIVER must be either 'postgres' or 'sqlite'"; \
		exit 1; \
	fi
	@if [ "$(DB_DRIVER)" = "postgres" ]; then \
		go run -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@latest -path=./assets/migrations_postgres -database="postgres://${DB_DSN}" up; \
	else \
		go run -tags 'sqlite' github.com/golang-migrate/migrate/v4/cmd/migrate@latest -path=./assets/migrations_sqlite -database="sqlite://${DB_DSN}" up; \
	fi

## migrations/down: apply all down database migrations (use DB_DRIVER=postgres or DB_DRIVER=sqlite)
.PHONY: migrations/down
migrations/down:
	@if [ -z "$(DB_DSN)" ]; then \
		echo "Error: DB_DSN is required. Example: make migrations/down DB_DRIVER=sqlite DB_DSN=sqlwarden.db"; \
		exit 1; \
	fi
	@if [ -z "$(DB_DRIVER)" ]; then \
		echo "Error: DB_DRIVER is required. Use DB_DRIVER=postgres or DB_DRIVER=sqlite"; \
		exit 1; \
	fi
	@if [ "$(DB_DRIVER)" != "postgres" ] && [ "$(DB_DRIVER)" != "sqlite" ]; then \
		echo "Error: DB_DRIVER must be either 'postgres' or 'sqlite'"; \
		exit 1; \
	fi
	@if [ "$(DB_DRIVER)" = "postgres" ]; then \
		go run -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@latest -path=./assets/migrations_postgres -database="postgres://${DB_DSN}" down; \
	else \
		go run -tags 'sqlite' github.com/golang-migrate/migrate/v4/cmd/migrate@latest -path=./assets/migrations_sqlite -database="sqlite://${DB_DSN}" down; \
	fi

## migrations/goto version=$1: migrate to a specific version number (use DB_DRIVER=postgres or DB_DRIVER=sqlite)
.PHONY: migrations/goto
migrations/goto:
	@if [ -z "$(DB_DSN)" ]; then \
		echo "Error: DB_DSN is required. Example: make migrations/goto version=1 DB_DRIVER=sqlite DB_DSN=sqlwarden.db"; \
		exit 1; \
	fi
	@if [ -z "$(DB_DRIVER)" ]; then \
		echo "Error: DB_DRIVER is required. Use DB_DRIVER=postgres or DB_DRIVER=sqlite"; \
		exit 1; \
	fi
	@if [ "$(DB_DRIVER)" != "postgres" ] && [ "$(DB_DRIVER)" != "sqlite" ]; then \
		echo "Error: DB_DRIVER must be either 'postgres' or 'sqlite'"; \
		exit 1; \
	fi
	@if [ "$(DB_DRIVER)" = "postgres" ]; then \
		go run -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@latest -path=./assets/migrations_postgres -database="postgres://${DB_DSN}" goto ${version}; \
	else \
		go run -tags 'sqlite' github.com/golang-migrate/migrate/v4/cmd/migrate@latest -path=./assets/migrations_sqlite -database="sqlite://${DB_DSN}" goto ${version}; \
	fi

## migrations/force version=$1: force database migration (use DB_DRIVER=postgres or DB_DRIVER=sqlite)
.PHONY: migrations/force
migrations/force:
	@if [ -z "$(DB_DSN)" ]; then \
		echo "Error: DB_DSN is required. Example: make migrations/force version=1 DB_DRIVER=sqlite DB_DSN=sqlwarden.db"; \
		exit 1; \
	fi
	@if [ -z "$(DB_DRIVER)" ]; then \
		echo "Error: DB_DRIVER is required. Use DB_DRIVER=postgres or DB_DRIVER=sqlite"; \
		exit 1; \
	fi
	@if [ "$(DB_DRIVER)" != "postgres" ] && [ "$(DB_DRIVER)" != "sqlite" ]; then \
		echo "Error: DB_DRIVER must be either 'postgres' or 'sqlite'"; \
		exit 1; \
	fi
	@if [ "$(DB_DRIVER)" = "postgres" ]; then \
		go run -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@latest -path=./assets/migrations_postgres -database="postgres://${DB_DSN}" force ${version}; \
	else \
		go run -tags 'sqlite' github.com/golang-migrate/migrate/v4/cmd/migrate@latest -path=./assets/migrations_sqlite -database="sqlite://${DB_DSN}" force ${version}; \
	fi

## migrations/version: print the current in-use migration version (use DB_DRIVER=postgres or DB_DRIVER=sqlite)
.PHONY: migrations/version
migrations/version:
	@if [ -z "$(DB_DSN)" ]; then \
		echo "Error: DB_DSN is required. Example: make migrations/version DB_DRIVER=sqlite DB_DSN=sqlwarden.db"; \
		exit 1; \
	fi
	@if [ -z "$(DB_DRIVER)" ]; then \
		echo "Error: DB_DRIVER is required. Use DB_DRIVER=postgres or DB_DRIVER=sqlite"; \
		exit 1; \
	fi
	@if [ "$(DB_DRIVER)" != "postgres" ] && [ "$(DB_DRIVER)" != "sqlite" ]; then \
		echo "Error: DB_DRIVER must be either 'postgres' or 'sqlite'"; \
		exit 1; \
	fi
	@if [ "$(DB_DRIVER)" = "postgres" ]; then \
		go run -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@latest -path=./assets/migrations_postgres -database="postgres://${DB_DSN}" version; \
	else \
		go run -tags 'sqlite' github.com/golang-migrate/migrate/v4/cmd/migrate@latest -path=./assets/migrations_sqlite -database="sqlite://${DB_DSN}" version; \
	fi
