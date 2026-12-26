package cursor

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestNormalizeFloat(t *testing.T) {
	for _, tc := range []struct {
		value any
		text  string
	}{
		{math.NaN(), "NaN"}, {math.Inf(1), "Infinity"}, {math.Inf(-1), "-Infinity"},
		{float32(math.NaN()), "NaN"}, {float32(math.Inf(1)), "Infinity"}, {float32(math.Inf(-1)), "-Infinity"},
		{float32(1.2), "1.2"},
	} {
		if got := NormalizeValue(tc.value); got.Type != "text" || got.Text != tc.text || valueSize(got) != int64(len(tc.text)) {
			t.Errorf("NormalizeValue(%T %v) = %+v, want text %q", tc.value, tc.value, got, tc.text)
		}
	}
	if got := NormalizeValue(1.2); got.Type != "float" || got.Float != 1.2 {
		t.Errorf("NormalizeValue(1.2) = %+v", got)
	}
}

func TestScanRowsTruncatesByMaxRows(t *testing.T) {
	db := openScanTestDB(t)
	mustExecScanTest(t, db, "CREATE TABLE t (id INTEGER, name TEXT)")
	mustExecScanTest(t, db, "INSERT INTO t (id, name) VALUES (1, 'one'), (2, 'two'), (3, 'three')")

	rows, err := db.QueryContext(context.Background(), "SELECT id, name FROM t ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}

	rs, err := ScanRows(rows, ScanOptions{MaxRows: 2, MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if !rs.Truncated || rs.TruncationReason != TruncationReasonMaxRows {
		t.Fatalf("truncation = %v/%q, want max rows", rs.Truncated, rs.TruncationReason)
	}
	if rs.RowsReturned != 2 || len(rs.Rows) != 2 {
		t.Fatalf("rows returned = %d len=%d, want 2", rs.RowsReturned, len(rs.Rows))
	}
}

func TestScanRowsTruncatesByMaxBytesBeforeAddingOverflowRow(t *testing.T) {
	db := openScanTestDB(t)
	mustExecScanTest(t, db, "CREATE TABLE t (name TEXT)")
	mustExecScanTest(t, db, "INSERT INTO t (name) VALUES ('small'), ('"+strings.Repeat("x", 100)+"')")

	rows, err := db.QueryContext(context.Background(), "SELECT name FROM t ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}

	rs, err := ScanRows(rows, ScanOptions{MaxRows: 10, MaxBytes: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !rs.Truncated || rs.TruncationReason != TruncationReasonMaxBytes {
		t.Fatalf("truncation = %v/%q, want max bytes", rs.Truncated, rs.TruncationReason)
	}
	if rs.RowsReturned != 1 || len(rs.Rows) != 1 {
		t.Fatalf("rows returned = %d len=%d, want 1", rs.RowsReturned, len(rs.Rows))
	}
	if rs.BytesReturned != 5 {
		t.Fatalf("bytes returned = %d, want 5", rs.BytesReturned)
	}
}

func TestScanRowsFirstRowCanExceedMaxBytes(t *testing.T) {
	db := openScanTestDB(t)
	mustExecScanTest(t, db, "CREATE TABLE t (name TEXT)")
	mustExecScanTest(t, db, "INSERT INTO t (name) VALUES ('"+strings.Repeat("x", 100)+"')")

	rows, err := db.QueryContext(context.Background(), "SELECT name FROM t")
	if err != nil {
		t.Fatal(err)
	}

	rs, err := ScanRows(rows, ScanOptions{MaxRows: 10, MaxBytes: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !rs.Truncated || rs.TruncationReason != TruncationReasonMaxBytes {
		t.Fatalf("truncation = %v/%q, want max bytes", rs.Truncated, rs.TruncationReason)
	}
	if len(rs.Columns) != 1 {
		t.Fatalf("columns = %d, want 1", len(rs.Columns))
	}
	if rs.RowsReturned != 0 || len(rs.Rows) != 0 || rs.BytesReturned != 0 {
		t.Fatalf("result = rows_returned=%d len=%d bytes=%d, want empty rows", rs.RowsReturned, len(rs.Rows), rs.BytesReturned)
	}
}

func TestSQLRowsCursorFetchesPages(t *testing.T) {
	db := openScanTestDB(t)
	mustExecScanTest(t, db, "CREATE TABLE t (id INTEGER)")
	mustExecScanTest(t, db, "INSERT INTO t (id) VALUES (1), (2), (3)")

	rows, err := db.QueryContext(context.Background(), "SELECT id FROM t ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	cursor, err := NewSQLRowsCursor(rows)
	if err != nil {
		t.Fatal(err)
	}

	first, state, err := cursor.Fetch(context.Background(), ScanOptions{MaxRows: 2, MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if state.Exhausted || state.RowsReturned != 2 || first.RowsReturned != 2 {
		t.Fatalf("first fetch state=%+v result=%+v, want 2 non-exhausted rows", state, first)
	}
	if first.Truncated {
		t.Fatal("cursor page should not mark normal page boundaries as truncated")
	}

	second, state, err := cursor.Fetch(context.Background(), ScanOptions{MaxRows: 2, MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if !state.Exhausted || state.RowsReturned != 1 || second.RowsReturned != 1 {
		t.Fatalf("second fetch state=%+v result=%+v, want 1 exhausted row", state, second)
	}
}

func TestSQLRowsCursorRejectsFetchAfterClose(t *testing.T) {
	db := openScanTestDB(t)
	mustExecScanTest(t, db, "CREATE TABLE t (id INTEGER)")
	mustExecScanTest(t, db, "INSERT INTO t (id) VALUES (1)")

	rows, err := db.QueryContext(context.Background(), "SELECT id FROM t")
	if err != nil {
		t.Fatal(err)
	}
	cursor, err := NewSQLRowsCursor(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err = cursor.Close(); err != nil {
		t.Fatal(err)
	}

	_, state, err := cursor.Fetch(context.Background(), ScanOptions{MaxRows: 1, MaxBytes: 1024})
	if err != ErrCursorClosed {
		t.Fatalf("fetch after close err = %v, want ErrCursorClosed", err)
	}
	if !state.Exhausted {
		t.Fatal("closed cursor should report exhausted state")
	}
}

func TestSQLRowsCursorTruncatesPageByMaxBytes(t *testing.T) {
	db := openScanTestDB(t)
	mustExecScanTest(t, db, "CREATE TABLE t (name TEXT)")
	mustExecScanTest(t, db, "INSERT INTO t (name) VALUES ('small'), ('"+strings.Repeat("x", 100)+"')")

	rows, err := db.QueryContext(context.Background(), "SELECT name FROM t ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	cursor, err := NewSQLRowsCursor(rows)
	if err != nil {
		t.Fatal(err)
	}

	rs, state, err := cursor.Fetch(context.Background(), ScanOptions{MaxRows: 10, MaxBytes: 10})
	if err != nil {
		t.Fatal(err)
	}
	if state.Exhausted {
		t.Fatal("byte-truncated cursor page should not report exhausted")
	}
	if !rs.Truncated || rs.TruncationReason != TruncationReasonMaxBytes || rs.RowsReturned != 1 {
		t.Fatalf("result = %+v, want byte-truncated one-row page", rs)
	}
}

func openScanTestDB(t *testing.T) *sql.DB {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func mustExecScanTest(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), query); err != nil {
		t.Fatal(err)
	}
}
