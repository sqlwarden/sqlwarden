package sqlite

import (
	"errors"
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
)

func TestDelegatedNULIsUnclassified(t *testing.T) {
	read := classifier.Request{PlainExplainOnly: true}
	change := classifier.Request{AgentChange: true}
	for _, tc := range []struct {
		name, sql string
		req       classifier.Request
		want      classifier.Kind
	}{
		{"read literal", "SELECT 'a\x00b'", read, classifier.KindUnknown},
		{"incomplete read", "SELECT\x00", read, classifier.KindUnknown},
		{"change literal", "INSERT INTO edits VALUES ('a\x00b')", change, classifier.KindUnknown},
		{"incomplete change", "INSERT INTO\x00", change, classifier.KindUnknown},
		{"valid read", "SELECT 'ab'", read, classifier.KindDQL},
		{"escaped text", `SELECT '\x00', char(0), X'00'`, read, classifier.KindDQL},
		{"valid plan", "EXPLAIN SELECT 1", read, classifier.KindDQL},
		{"valid change", "INSERT INTO edits VALUES (X'00')", change, classifier.KindDML},
		{"valid schema change", "CREATE TABLE edits (id INTEGER)", change, classifier.KindDDL},
		{"editor", "SELECT 'a\x00b'", classifier.Request{}, classifier.KindDQL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.SQL = tc.sql
			got, err := (&sqliteDriver{}).Classify(t.Context(), tc.req)
			if err != nil || got.Kind != tc.want {
				t.Fatalf("Classify = %+v, %v, want %v", got, err, tc.want)
			}
			if tc.want == classifier.KindUnknown && got.StatementCount != 0 {
				t.Errorf("statement count = %d, want 0 because the SQL is not parsed", got.StatementCount)
			}
		})
	}
}

func TestReadOnlyRefusesNUL(t *testing.T) {
	d := &sqliteDriver{}
	if err := d.Connect(t.Context(), engine.ConnectionConfig{DSN: ":memory:"}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	q, err := d.ReadOnly()
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{"SELECT 'a\x00b'", "SELECT\x00"} {
		if _, err := q.QueryWithOptions(t.Context(), sql, cursor.ScanOptions{}); !errors.Is(err, engine.ErrReadOnlyUnsupported) {
			t.Errorf("buffered %q: error = %v, want ErrReadOnlyUnsupported", sql, err)
		}
		if _, err := q.StartQuery(t.Context(), cursor.QueryRequest{SQL: sql}); !errors.Is(err, engine.ErrReadOnlyUnsupported) {
			t.Errorf("cursor %q: error = %v, want ErrReadOnlyUnsupported", sql, err)
		}
	}
	rs, err := q.QueryWithOptions(t.Context(), "SELECT 'ab'", cursor.ScanOptions{})
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].Text != "ab" {
		t.Fatalf("valid read = %+v, %v", rs, err)
	}
}
