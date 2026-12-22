package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/platform/encrypt"
)

func seedLegacyConnections(t *testing.T, cfg config.Config, count int) {
	t.Helper()
	db, err := database.New(cfg.DB.Driver, cfg.DB.DSN, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer assert.Close(t, db)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO accounts (id, email, name) VALUES (1, 'owner@example.com', 'Owner');
		INSERT INTO organizations (id, slug, name) VALUES (1, 'startup', 'Startup');
		INSERT INTO workspaces (id, org_id, owner_type, owner_id, name, description)
		VALUES (10, 1, 'org', 1, 'Main', '');
		INSERT INTO environments (id, workspace_id, name, description) VALUES (20, 10, 'Default', '');
	`); err != nil {
		t.Fatal(err)
	}
	for i := range count {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO connections (id, workspace_id, environment_id, name, driver, dsn_encrypted)
			VALUES (?, 10, 20, ?, 'postgres', 'legacy-dsn')`, 30+i, "legacy"+string(rune('a'+i)),
		); err != nil {
			t.Fatal(err)
		}
	}
}

func buildOnce(t *testing.T, cfg config.Config, cmd Command) (*Application, error) {
	t.Helper()
	return Build(context.Background(), Options{Config: cfg, Logger: discardLogger(), Command: cmd, Edition: testEdition()})
}

func TestStartupConvertsLegacyConnectionsWithoutBlocking(t *testing.T) {
	cfg := testConfig(t)
	first, err := buildOnce(t, cfg, CommandMigrate)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close(context.Background())
	seedLegacyConnections(t, cfg, 2)
	keyring, err := encrypt.NewKeyring(cfg.Encryption.Key, cfg.Encryption.PreviousKeys...)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := keyring.Encrypt("postgres://app:SUPERSECRETPW@db.internal:5432/app")
	if err != nil {
		t.Fatal(err)
	}
	setLegacyDSN(t, cfg, 30, sealed)

	var logs bytes.Buffer
	built, err := Build(context.Background(), Options{
		Config: cfg, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Command: CommandServe, Edition: testEdition(),
	})
	if err != nil {
		t.Fatalf("startup must not fail on legacy connections: %v", err)
	}
	_ = built.Close(context.Background())

	db, err := database.New(cfg.DB.Driver, cfg.DB.DSN, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer assert.Close(t, db)
	ids, err := db.ListLegacyConnectionIDs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != 31 {
		t.Fatalf("legacy connections after startup = %v, want only the unreadable row 31", ids)
	}
	out := logs.String()
	if !strings.Contains(out, "legacy connections converted") || !strings.Contains(out, "converted=1") {
		t.Fatalf("conversion was not logged: %s", out)
	}
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "connection_ids=[31]") {
		t.Fatalf("unconvertible connection was not reported: %s", out)
	}
	if strings.Contains(out, "SUPERSECRETPW") {
		t.Fatal("startup logs leak a DSN")
	}
}

func TestMigrateAndRotateKeysDoNotConvertAtStartup(t *testing.T) {
	cfg := testConfig(t)
	first, err := buildOnce(t, cfg, CommandMigrate)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close(context.Background())
	seedLegacyConnections(t, cfg, 1)

	for _, cmd := range []Command{CommandMigrate, CommandRotateKeys} {
		built, err := buildOnce(t, cfg, cmd)
		if err != nil {
			t.Fatalf("command %d: %v", cmd, err)
		}
		_ = built.Close(context.Background())
	}
}

func setLegacyDSN(t *testing.T, cfg config.Config, id int64, ciphertext string) {
	t.Helper()
	db, err := database.New(cfg.DB.Driver, cfg.DB.DSN, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer assert.Close(t, db)
	if _, err := db.ExecContext(context.Background(), `UPDATE connections SET dsn_encrypted = ? WHERE id = ?`, ciphertext, id); err != nil {
		t.Fatal(err)
	}
}

func TestStartupAcceptsCleanDatabase(t *testing.T) {
	built, err := buildOnce(t, testConfig(t), CommandServe)
	if err != nil {
		t.Fatal(err)
	}
	_ = built.Close(context.Background())
}

func TestStartupRequiresMigrationWhenSchemaIsOutdated(t *testing.T) {
	cfg := testConfig(t)
	cfg.DB.Automigrate = false
	_, err := buildOnce(t, cfg, CommandServe)
	if err == nil || !strings.Contains(err.Error(), "run migrate first") {
		t.Fatalf("Build error = %v, want run migrate first", err)
	}
}

func TestRotateKeysRequiresMigrationWhenSchemaIsOutdated(t *testing.T) {
	cfg := testConfig(t)
	cfg.DB.Automigrate = false
	_, err := buildOnce(t, cfg, CommandRotateKeys)
	if !errors.Is(err, credentials.ErrSchemaOutdated) {
		t.Fatalf("Build error = %v, want %v", err, credentials.ErrSchemaOutdated)
	}
	if !strings.Contains(err.Error(), "run migrate first") {
		t.Fatalf("message = %q, want run migrate first", err.Error())
	}
	if openDatabases.Load() != 0 {
		t.Fatalf("%d databases left open after the schema check failed", openDatabases.Load())
	}
}
