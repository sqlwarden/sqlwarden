package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/sqlwarden/internal/assert"
)

func TestErrorCode(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer assert.Close(t, db)
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO t VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	_, driverErr := db.Exec("INSERT INTO t VALUES (1)")
	if driverErr == nil {
		t.Fatal("expected a constraint violation")
	}

	d := &sqliteDriver{}
	want := strconv.Itoa(1555)
	for name, err := range map[string]error{"direct": driverErr, "wrapped": fmt.Errorf("exec: %w", driverErr)} {
		if code, ok := d.ErrorCode(err); !ok || code != want {
			t.Errorf("%s: ErrorCode = %q, %v, want %s", name, code, ok, want)
		}
	}
	if code, ok := d.ErrorCode(errors.New("boom")); ok {
		t.Errorf("non-driver error returned code %q", code)
	}
}
