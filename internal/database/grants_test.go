package database

import (
	"context"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/assert"
)

func TestConcurrentPostgresGrantMigration(t *testing.T) {
	first := newTestDBAtVersion(t, "postgres", 50)
	second, err := New("postgres", first.dsn, nilLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer assert.Close(t, second)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, db := range []*DB{first, second} {
		go func() {
			<-start
			results <- db.MigrateLocked(t.Context(), func(context.Context) error { return db.MigrateUp() })
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	a, err := first.MCPResource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b, err := second.MCPResource(t.Context())
	if err != nil || a != b {
		t.Fatal("processes disagree on MCP audience", err)
	}
}

func TestGrantMigration(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDBAtVersion(t, driver, 50)
			if err := db.MigrateUp(); err != nil {
				t.Fatal(err)
			}
			resource, err := db.MCPResource(t.Context())
			if err != nil || !strings.HasPrefix(resource, "urn:sqlwarden:mcp:") {
				t.Fatal("missing MCP audience", err)
			}
			assertMigrateUpChangesNothing(t, db)
			other := newTestDB(t, driver)
			second, err := other.MCPResource(t.Context())
			if err != nil || resource == second {
				t.Fatal("independent instance lacks distinct audience", err)
			}
		})
	}
}
