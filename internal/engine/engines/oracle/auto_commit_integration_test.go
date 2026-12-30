//go:build integration

package oracle

import (
	"errors"
	"testing"
)

func TestOraclePinnedAutoCommit(t *testing.T) {
	ctx := t.Context()
	d, observer := newConnectedDriver(t), newConnectedDriver(t)
	dropQuietly(observer, "DROP TABLE autocommit_edits")
	t.Cleanup(func() { dropQuietly(observer, "DROP TABLE autocommit_edits") })
	mustExec(t, observer, "CREATE TABLE autocommit_edits (id NUMBER)")
	if err := d.PinAutoCommit(ctx); err != nil {
		t.Fatal(err)
	}
	readSID := func() string {
		out, err := d.Query(ctx, "SELECT SYS_CONTEXT('USERENV','SID') FROM DUAL")
		if err != nil {
			t.Fatal(err)
		}
		return out.Rows[0][0].Text
	}
	before := readSID()
	mustExec(t, d, "INSERT INTO autocommit_edits VALUES (1)")
	if err := d.CheckAutoCommit(ctx); err != nil {
		t.Fatal(err)
	}
	if before == "" || readSID() != before {
		t.Fatal("physical database session changed")
	}
	out, err := observer.Query(ctx, "SELECT COUNT(*) FROM autocommit_edits")
	if err != nil {
		t.Fatal(err)
	}
	value := out.Rows[0][0]
	if value.Integer != 1 && value.Text != "1" {
		t.Fatal("change is not visible from outside the session")
	}
	tx, err := d.pinned.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "INSERT INTO autocommit_edits VALUES (2)"); err != nil {
		t.Fatal(err)
	}
	if err := d.CheckAutoCommit(ctx); !errors.Is(err, errNotAutoCommit) {
		t.Fatalf("check with an open target transaction: %v", err)
	}
	out, err = observer.Query(ctx, "SELECT COUNT(*) FROM autocommit_edits")
	if err != nil {
		t.Fatal(err)
	}
	value = out.Rows[0][0]
	if value.Integer != 1 && value.Text != "1" {
		t.Fatal("the check committed the open transaction")
	}
}
