package sqlserver

import (
	"context"
	"testing"

	"github.com/sqlwarden/internal/engine/safety"
)

func TestCheckFlagsMissingWhere(t *testing.T) {
	d := &Driver{}
	res, err := d.Check(context.Background(), safety.Request{SQL: "UPDATE dbo.t SET a = 1; DELETE FROM dbo.t;"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Unsafe || len(res.Statements) != 2 {
		t.Fatalf("want 2 unsafe statements, got %+v", res)
	}
}

func TestCheckAllowsWhere(t *testing.T) {
	d := &Driver{}
	res, err := d.Check(context.Background(), safety.Request{SQL: "UPDATE dbo.t SET a = 1 WHERE id = 1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Unsafe {
		t.Fatalf("want safe, got %+v", res)
	}
}

func TestCheckReadsServerSpacing(t *testing.T) {
	sql := "SELECT 1;DELETE\u00a0FROM\u00a0dbo.t;UPDATE dbo.t SET a = 1"
	res, err := (&Driver{}).Check(context.Background(), safety.Request{SQL: sql})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Statements) != 2 {
		t.Fatalf("want 2 unsafe statements, got %+v", res)
	}
	if got := sql[res.Statements[0].StartOffset:res.Statements[0].EndOffset]; got != "DELETE\u00a0FROM\u00a0dbo.t" {
		t.Fatalf("first unsafe statement = %q", got)
	}
}
