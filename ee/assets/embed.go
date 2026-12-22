//go:build enterprise

// Package assets embeds the SQL migrations of the enterprise audit module.
package assets

import "embed"

// EmbeddedFiles holds the enterprise migrations for PostgreSQL and SQLite, one
// directory per driver.
//
//go:embed migrations_postgres migrations_sqlite
var EmbeddedFiles embed.FS
