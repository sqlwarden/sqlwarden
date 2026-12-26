package query

import (
	"encoding/json"
	"errors"
	"strconv"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution"
)

// ErrRowTooLarge means an agent action cannot return the columns or first row within its byte limit.
var ErrRowTooLarge = errors.New("row too large; select fewer columns")

func limitAgentResult(rs *result.ResultSet, limits execution.Limits) error {
	rs.QueryCursorID = ""
	rs.PageSize = limits.MaxRows
	if len(rs.Rows) > limits.MaxRows || len(rs.Rows) == limits.MaxRows && !*rs.Exhausted {
		clear(rs.Rows[limits.MaxRows:])
		rs.Rows = rs.Rows[:limits.MaxRows]
		rs.TruncationReason = cursor.TruncationReasonMaxRows
	} else if !*rs.Exhausted {
		rs.TruncationReason = cursor.TruncationReasonMaxBytes
	}
	rs.Truncated = rs.TruncationReason != ""
	rs.Exhausted = new(!rs.Truncated)
	if len(rs.Rows) == 0 {
		data, err := json.Marshal(rs)
		if err != nil {
			return err
		}
		if rs.Truncated || int64(len(data)) > limits.MaxBytes {
			return ErrRowTooLarge
		}
		return nil
	}
	return fitAgentRows(rs, limits.MaxBytes)
}

func fitAgentRows(rs *result.ResultSet, limit int64) error {
	rows := rs.Rows
	rs.Rows = rows[:0]
	rs.RowsReturned, rs.BytesReturned = 0, 0
	// A partial prefix needs room for the reason, even if the full result would not.
	partial := *rs
	partial.Truncated, partial.Exhausted, partial.TruncationReason = true, new(false), cursor.TruncationReasonMaxBytes
	envelope, err := json.Marshal(partial)
	if err != nil {
		return err
	}
	var values, encoded int64
	for i, row := range rows {
		data, err := json.Marshal(row)
		if err != nil {
			return err
		}
		values += cursor.RowSize(row)
		encoded += int64(len(data))
		// The empty array already includes both brackets. Add commas and replace the two zero counts.
		size := int64(len(envelope)+i+len(strconv.Itoa(i+1))+len(strconv.FormatInt(values, 10))-2) + encoded
		if size <= limit {
			partial.RowsReturned, partial.BytesReturned = i+1, values
		}
	}
	rs.RowsReturned, rs.BytesReturned = len(rows), values
	envelope, err = json.Marshal(rs)
	if err != nil {
		return err
	}
	if int64(len(envelope)+len(rows)-1)+encoded <= limit {
		rs.Rows = rows
		return nil
	}
	if partial.RowsReturned == 0 {
		return ErrRowTooLarge
	}
	clear(rows[partial.RowsReturned:])
	partial.Rows = rows[:partial.RowsReturned]
	*rs = partial
	return nil
}
