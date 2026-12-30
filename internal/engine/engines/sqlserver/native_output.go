package sqlserver

import (
	"database/sql"
	"encoding/json"
	"math"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
)

const (
	maxNativeEntries        = 128
	truncationReasonEntries = "max_result_entries"
)

type batchOutput struct {
	result *result.NativeBatch
	opts   cursor.ScanOptions
	bytes  int64
}

func newBatchOutput(opts cursor.ScanOptions) *batchOutput {
	empty := make([]result.NativeEntry, 0)
	// Reserve the largest JSON header before charging entries and rows. This
	// keeps the response bounded without repeatedly serializing the prefix.
	header, _ := json.Marshal(result.NativeBatch{
		Results: empty, RowsReturned: math.MaxInt, Truncated: true, TruncationReason: truncationReasonEntries,
	})
	return &batchOutput{result: &result.NativeBatch{Results: empty}, opts: opts, bytes: int64(len(header))}
}

func (b *batchOutput) truncate(reason string) {
	b.result.Truncated = true
	b.result.TruncationReason = reason
}

func (b *batchOutput) fits(n int64) bool {
	return b.opts.MaxBytes <= 0 || n <= b.opts.MaxBytes-b.bytes
}

func (b *batchOutput) add(entry result.NativeEntry) bool {
	if b.result.Truncated {
		return false
	}
	n := len(b.result.Results)
	if n == maxNativeEntries {
		b.truncate(truncationReasonEntries)
		return false
	}
	wire, _ := json.Marshal(entry)
	cost := int64(len(wire))
	if n > 0 {
		cost++ // comma between entries
	}
	if !b.fits(cost) {
		b.truncate(cursor.TruncationReasonMaxBytes)
		return false
	}
	b.bytes += cost
	b.result.Results = append(b.result.Results, entry)
	return true
}

func (b *batchOutput) scanRows(rows *sql.Rows) error {
	// Drain every set, even after the output limit: closing rows early sends
	// attention and can stop later statements or roll back a pending write.
	var entry *result.NativeEntry
	if !b.result.Truncated {
		cols, err := cursor.Columns(rows)
		if err != nil {
			return err
		}
		if b.add(result.NativeEntry{Type: "rows", Columns: cols, Rows: []result.Row{}}) {
			entry = &b.result.Results[len(b.result.Results)-1]
		}
	}
	for rows.Next() {
		if entry != nil && !b.result.Truncated {
			if err := b.addRow(rows, entry); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

func (b *batchOutput) addRow(rows *sql.Rows, entry *result.NativeEntry) error {
	if b.opts.MaxRows > 0 && b.result.RowsReturned == b.opts.MaxRows {
		b.truncate(cursor.TruncationReasonMaxRows)
		return nil
	}
	row, cellBytes, err := cursor.ScanRow(rows, len(entry.Columns))
	if err != nil {
		return err
	}
	if !b.fits(cellBytes) {
		b.truncate(cursor.TruncationReasonMaxBytes)
		return nil
	}
	wire, err := json.Marshal(row)
	if err != nil {
		return err
	}
	cost := int64(len(wire))
	if len(entry.Rows) > 0 {
		cost++ // comma between rows
	}
	if !b.fits(cost) {
		b.truncate(cursor.TruncationReasonMaxBytes)
		return nil
	}
	b.bytes += cost
	entry.Rows = append(entry.Rows, row)
	b.result.RowsReturned++
	return nil
}
