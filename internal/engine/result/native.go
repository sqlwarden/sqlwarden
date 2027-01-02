package result

// NativeExecution carries either a single-statement result or an ordered batch.
type NativeExecution struct {
	Statement *ResultSet
	Batch     *NativeBatch
}

// NativeBatch is a bounded prefix of a target's native batch output. Truncation
// does not stop execution, and there is no cursor or next page.
type NativeBatch struct {
	Results          []NativeEntry `json:"results"`
	RowsReturned     int           `json:"rows_returned"`
	Truncated        bool          `json:"truncated"`
	TruncationReason string        `json:"truncation_reason,omitempty"`
}

// NativeEntry is either a set of rows (type rows) or an observed count
// (type affected_count). A pointer distinguishes zero from no count.
type NativeEntry struct {
	Type         string   `json:"type"`
	Columns      []Column `json:"columns,omitzero"`
	Rows         []Row    `json:"rows,omitzero"`
	RowsAffected *int64   `json:"rows_affected,omitempty"`
}
