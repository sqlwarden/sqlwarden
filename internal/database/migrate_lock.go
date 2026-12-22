package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"
)

// migrationLockID identifies the SQLWarden schema migration lock. It is an
// arbitrary but fixed value; every process that migrates the same database must
// use it, and no other advisory lock in the application may reuse it.
const migrationLockID int64 = 7238105124099001

const migrationLockPollInterval = 500 * time.Millisecond

// MigrationLock serializes migration runs across every process that shares one
// application database, so a rollout that starts several migrate runs applies
// migrations exactly once.
//
// Each database driver supplies its implementation through driverLocksFor,
// using the locking primitive that driver actually has.
type MigrationLock interface {
	// Acquire blocks until the lock is held or ctx ends. The returned release
	// function frees the lock and the resources held with it.
	Acquire(ctx context.Context) (release func(context.Context) error, err error)
}

// MigrationLockFor returns the migration lock implementation for a driver.
func MigrationLockFor(driver string, db *sql.DB) (MigrationLock, error) {
	locks, err := driverLocksFor(driver)
	if err != nil {
		return nil, err
	}
	return locks.migration(db), nil
}

// MigrateLocked runs migrate while holding the migration lock. The context
// bounds only lock acquisition. Once the lock is held, migrate runs to
// completion with a context that is not canceled when ctx ends: abandoning a
// schema change midway, or releasing the lock while it still executes, would
// leave the schema half-applied or let a second migrator interleave.
func (db *DB) MigrateLocked(ctx context.Context, migrate func(context.Context) error) error {
	lock, err := MigrationLockFor(db.driver, db.DB.DB)
	if err != nil {
		return err
	}
	release, err := lock.Acquire(ctx)
	if err != nil {
		return err
	}
	detached := context.WithoutCancel(ctx)
	defer func() {
		if releaseErr := release(detached); releaseErr != nil {
			db.logger.Warn("migration lock release failed", "error", releaseErr)
		}
	}()
	return migrate(detached)
}

// postgresMigrationLock holds a session-scoped advisory lock on a dedicated
// connection, so the lock survives for exactly as long as the migration run.
type postgresMigrationLock struct {
	db *sql.DB
}

// Acquire implements [MigrationLock]. It polls for the lock until ctx ends.
func (l *postgresMigrationLock) Acquire(ctx context.Context) (func(context.Context) error, error) {
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("open migration lock connection: %w", err)
	}
	release := func(releaseCtx context.Context) error {
		_, unlockErr := conn.ExecContext(releaseCtx, "SELECT pg_advisory_unlock($1)", migrationLockID)
		if unlockErr != nil {
			// A connection that failed to unlock may still hold the session
			// lock; ErrBadConn makes database/sql drop it instead of pooling it.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		return errors.Join(unlockErr, conn.Close())
	}

	ticker := time.NewTicker(migrationLockPollInterval)
	defer ticker.Stop()
	for {
		var acquired bool
		if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", migrationLockID).Scan(&acquired); err != nil {
			return nil, errors.Join(fmt.Errorf("acquire migration lock: %w", err), conn.Close())
		}
		if acquired {
			return release, nil
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(fmt.Errorf("wait for migration lock: %w", ctx.Err()), conn.Close())
		case <-ticker.C:
		}
	}
}

// sqliteMigrationLock is a no-op. Configuration restricts a SQLite application
// database to the all process kind, so one serving process migrates it. SQLite
// serializes individual writers on the file lock, but nothing here stops two
// separately started migrate runs against the same file from both attempting
// the same pending migration.
type sqliteMigrationLock struct{}

// Acquire implements [MigrationLock].
func (sqliteMigrationLock) Acquire(context.Context) (func(context.Context) error, error) {
	return func(context.Context) error { return nil }, nil
}
