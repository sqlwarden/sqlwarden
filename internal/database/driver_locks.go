package database

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// driverLocks holds the coordination primitives of one application database
// driver. Supporting a new driver means adding one entry to lockDrivers.
type driverLocks struct {
	setup     SetupLock
	write     WriteLock
	migration func(*sql.DB) MigrationLock
}

var lockDrivers = map[string]driverLocks{
	"postgres": {
		setup:     postgresSetupLock{},
		write:     postgresWriteLock{},
		migration: func(db *sql.DB) MigrationLock { return &postgresMigrationLock{db: db} },
	},
	"sqlite": {
		setup:     sqliteSetupLock{},
		write:     sqliteWriteLock{},
		migration: func(*sql.DB) MigrationLock { return sqliteMigrationLock{} },
	},
}

func driverLocksFor(driver string) (driverLocks, error) {
	locks, ok := lockDrivers[driver]
	if !ok {
		names := make([]string, 0, len(lockDrivers))
		for name := range lockDrivers {
			names = append(names, name)
		}
		slices.Sort(names)
		return driverLocks{}, fmt.Errorf("unsupported database driver for locking: %q (supported: %s)", driver, strings.Join(names, ", "))
	}
	return locks, nil
}
