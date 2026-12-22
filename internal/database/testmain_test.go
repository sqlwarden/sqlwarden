package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/uptrace/bun/driver/pgdriver"
)

var (
	pgTestDSN         string
	pgAdminDSN        string
	pgTemplateDBName  = "testdb"
	pgAdminDB         *sql.DB
	pgTestDBCounter   uint64
	pgTemplateCloneMu sync.Mutex
	sqliteTemplateDB  string
)

func dsnWithDatabase(connStr, dbName string) string {
	if idx := strings.LastIndex(connStr, "/"); idx != -1 {
		if q := strings.Index(connStr[idx:], "?"); q != -1 {
			return connStr[:idx+1] + dbName + connStr[idx+q:]
		}
		return connStr[:idx+1] + dbName
	}
	return connStr
}

func trimPostgresScheme(connStr string) string {
	return strings.TrimPrefix(strings.TrimPrefix(connStr, "postgres://"), "postgresql://")
}

func TestMain(m *testing.M) {
	code, err := runWithTestDatabases(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(code)
}

// runWithTestDatabases runs the tests against template databases that each test
// copies. It returns instead of exiting so that its deferred cleanup runs.
func runWithTestDatabases(m *testing.M) (int, error) {
	ctx := context.Background()

	pgContainer, err := tcpostgres.Run(ctx,
		"postgres:16-alpine",
		tcpostgres.WithDatabase("testdb"),
		tcpostgres.WithUsername("testuser"),
		tcpostgres.WithPassword("testpass"),
		testcontainers.WithCmdArgs("-c", "max_connections=200"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		return 0, fmt.Errorf("failed to start postgres container: %w", err)
	}
	defer func() { _ = pgContainer.Terminate(ctx) }()

	connStr, err := pgContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return 0, fmt.Errorf("failed to get connection string: %w", err)
	}

	pgAdminDSN = trimPostgresScheme(dsnWithDatabase(connStr, "postgres"))
	pgTestDSN = trimPostgresScheme(dsnWithDatabase(connStr, pgTemplateDBName))

	pgAdminDB = sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN("postgres://" + pgAdminDSN)))
	defer func() { _ = pgAdminDB.Close() }()
	if err := pgAdminDB.PingContext(ctx); err != nil {
		return 0, fmt.Errorf("failed to connect admin db: %w", err)
	}

	if err := createPostgresTemplate(ctx); err != nil {
		return 0, err
	}

	if err := createSQLiteTemplate(ctx); err != nil {
		return 0, err
	}
	defer func() { _ = os.Remove(sqliteTemplateDB) }()

	return m.Run(), nil
}

// createPostgresTemplate migrates and seeds the template database, then closes
// it to connections because PostgreSQL cannot copy a database in use.
func createPostgresTemplate(ctx context.Context) error {
	templateDB, err := New("postgres", pgTestDSN, nilLogger())
	if err != nil {
		return fmt.Errorf("failed to open template db: %w", err)
	}
	err = migrateAndSeedTestDB(ctx, templateDB)
	_ = templateDB.Close()
	if err != nil {
		return fmt.Errorf("failed to prepare template db: %w", err)
	}

	if _, err := pgAdminDB.ExecContext(ctx,
		"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()",
		pgTemplateDBName,
	); err != nil {
		return fmt.Errorf("failed to terminate template db connections: %w", err)
	}
	if _, err := pgAdminDB.ExecContext(ctx, fmt.Sprintf("ALTER DATABASE %s WITH ALLOW_CONNECTIONS false", pgTemplateDBName)); err != nil {
		return fmt.Errorf("failed to lock template db connections: %w", err)
	}
	return nil
}

func createSQLiteTemplate(ctx context.Context) error {
	sqliteTemplateDB = filepath.Join(os.TempDir(), fmt.Sprintf("sqlwarden-internal-database-template-%d.db", os.Getpid()))
	_ = os.Remove(sqliteTemplateDB)
	sqliteDB, err := New("sqlite", sqliteTemplateDB, nilLogger())
	if err != nil {
		return fmt.Errorf("failed to open sqlite template db: %w", err)
	}
	err = errors.Join(migrateAndSeedTestDB(ctx, sqliteDB), sqliteDB.Close())
	if err != nil {
		_ = os.Remove(sqliteTemplateDB)
		return fmt.Errorf("failed to prepare sqlite template db: %w", err)
	}
	return nil
}

func migrateAndSeedTestDB(ctx context.Context, db *DB) error {
	if err := db.MigrateUp(); err != nil {
		return err
	}
	for _, user := range testUsers {
		account, err := db.InsertAccount(ctx, user.email, user.email, &user.hashedPassword)
		if err != nil {
			return fmt.Errorf("seed account %s: %w", user.email, err)
		}
		user.id = account.ID
	}
	return nil
}

func nilLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
