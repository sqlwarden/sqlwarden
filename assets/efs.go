package assets

import (
	"embed"
)

// EmbeddedFiles holds the Community assets compiled into the binary:
// migrations, email templates and the built frontend.
//
//go:embed "emails" "migrations_postgres" "migrations_sqlite" "all:static"
var EmbeddedFiles embed.FS
