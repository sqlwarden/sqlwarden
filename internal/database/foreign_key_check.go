package database

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// ForeignKeyViolations counts the rows of one table that reference a missing
// parent row.
type ForeignKeyViolations struct {
	Table string `bun:"table_name"`
	Rows  int64  `bun:"row_count"`
}

// foreignKeyChecks finds the rows that break a declared foreign key, for each
// driver. PostgreSQL has nothing to look for, because it cannot stop enforcing
// foreign keys for an ordinary session.
var foreignKeyChecks = map[string]func(context.Context, bun.IDB) ([]ForeignKeyViolations, error){
	"postgres": func(context.Context, bun.IDB) ([]ForeignKeyViolations, error) { return nil, nil },
	"sqlite":   sqliteForeignKeyViolations,
}

// ForeignKeyViolations returns the tables with rows that reference a missing
// parent row, ordered by name. It changes nothing. On SQLite it reads every row
// that has a foreign key and holds the only connection meanwhile, so it takes
// longer as the database grows and has no timeout of its own.
func (db *DB) ForeignKeyViolations(ctx context.Context) ([]ForeignKeyViolations, error) {
	check, ok := foreignKeyChecks[db.driver]
	if !ok {
		return nil, fmt.Errorf("unsupported database driver for foreign key check: %q", db.driver)
	}
	return check(ctx, db.DB)
}

// sqliteForeignKeyViolations counts rows, not violations: the pragma returns a
// row once for each foreign key it breaks. It has no row id for a WITHOUT ROWID
// table, so there each violation counts.
func sqliteForeignKeyViolations(ctx context.Context, idb bun.IDB) ([]ForeignKeyViolations, error) {
	var violations []ForeignKeyViolations
	err := idb.NewRaw(`
		SELECT "table" AS table_name, COUNT(DISTINCT "rowid") + SUM("rowid" IS NULL) AS row_count
		FROM pragma_foreign_key_check
		GROUP BY "table"
		ORDER BY "table"`).Scan(ctx, &violations)
	return violations, err
}
