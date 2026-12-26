package query

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution"
)

func TestAgentActionSize(t *testing.T) {
	first := result.Row{cursor.NormalizeValue("é\"<\n\x00"), cursor.NormalizeValue([]byte{255, 0})}
	last := result.Row{cursor.NormalizeValue(strings.Repeat("<", 100))}
	for _, rows := range [][]result.Row{nil, {first}, {first, last}} {
		rs := result.ResultSet{Columns: []result.Column{{Name: "é<"}}, Rows: rows, RowsReturned: len(rows), DurationMs: 12, PageSize: 3, Exhausted: new(true)}
		if len(rows) > 0 {
			rs.BytesReturned = 8
		}
		if len(rows) > 1 {
			rs.BytesReturned += 100
		}
		full, err := json.Marshal(rs)
		if err != nil {
			t.Fatal(err)
		}
		for _, delta := range []int{-1, 0, 1} {
			limit := len(full) + delta
			got := rs
			got.Rows = append([]result.Row(nil), rows...)
			got.QueryCursorID = "hidden"
			err := limitAgentResult(&got, execution.Limits{MaxRows: 3, MaxBytes: int64(limit)})
			if delta < 0 && len(rows) < 2 {
				if !errors.Is(err, ErrRowTooLarge) {
					t.Fatalf("rows %d: %v", len(rows), err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(got)
			if err != nil || len(data) > limit {
				t.Fatalf("%d bytes, limit %d: %v", len(data), limit, err)
			}
			if delta >= 0 && string(data) != string(full) {
				t.Fatalf("incomplete: %s", data)
			}
			if delta < 0 && (!got.Truncated || *got.Exhausted || got.TruncationReason != cursor.TruncationReasonMaxBytes || got.RowsReturned != 1 || got.BytesReturned != 8) {
				t.Fatalf("partial: %s", data)
			}
		}
	}
}

func TestAgentActionSizePartialBoundary(t *testing.T) {
	rows := make([]result.Row, 12)
	for i := range rows {
		rows[i] = result.Row{cursor.NormalizeValue(strings.Repeat("é", 5))}
	}
	want := result.ResultSet{Rows: rows[:10], RowsReturned: 10, BytesReturned: 100, PageSize: 20, Exhausted: new(false), Truncated: true, TruncationReason: cursor.TruncationReasonMaxBytes}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	for _, delta := range []int{-1, 0, 1} {
		limit := len(encoded) + delta
		rs := result.ResultSet{Rows: append([]result.Row(nil), rows...), Exhausted: new(true)}
		if err := limitAgentResult(&rs, execution.Limits{MaxRows: 20, MaxBytes: int64(limit)}); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(rs)
		if err != nil || len(data) > limit || delta < 0 && rs.RowsReturned != 9 || delta >= 0 && string(data) != string(encoded) {
			t.Fatalf("limit %d: %s, %v", limit, data, err)
		}
	}
}

func TestAgentActionRows(t *testing.T) {
	for _, n := range []int{499, 500, 501} {
		rs := result.ResultSet{Rows: make([]result.Row, n), Exhausted: new(n < 501)}
		for i := range rs.Rows {
			rs.Rows[i] = result.Row{cursor.NormalizeValue("a")}
		}
		if err := limitAgentResult(&rs, execution.Limits{MaxRows: 500, MaxBytes: 100000}); err != nil {
			t.Fatal(err)
		}
		if rs.RowsReturned != min(n, 500) || rs.BytesReturned != int64(min(n, 500)) || *rs.Exhausted != (n <= 500) || rs.Truncated != (n > 500) || n > 500 && rs.TruncationReason != cursor.TruncationReasonMaxRows {
			t.Fatalf("%d: %d, %s", n, rs.RowsReturned, rs.TruncationReason)
		}
	}
	rs := result.ResultSet{Rows: []result.Row{{cursor.NormalizeValue(math.NaN())}}, Exhausted: new(true)}
	if err := limitAgentResult(&rs, execution.Limits{MaxRows: 500, MaxBytes: 100000}); err != nil {
		t.Fatal(err)
	}
	if cell := rs.Rows[0][0]; cell.Type != result.ValueTypeText || cell.Text != "NaN" || rs.BytesReturned != 3 {
		t.Fatalf("NaN result = %+v", rs)
	}
}
