package oracle

import (
	"testing"

	"github.com/sqlwarden/internal/engine/classifier"
)

func TestClassifyManualCommit(t *testing.T) {
	for _, tc := range []struct {
		sql  string
		kind classifier.Kind
	}{
		{"SELECT id FROM edits WHERE id > 4 ORDER BY id", classifier.KindDQL},
		{"SELECT 'a; b' FROM DUAL;", classifier.KindDQL},
		{"SELECT COUNT(*) FROM edits", classifier.KindDQL},
		{"INSERT INTO edits (id) VALUES (3)", classifier.KindDML},
		{"UPDATE edits SET id = id + 1 WHERE id = 7", classifier.KindDML},
		{"DELETE FROM edits WHERE id = 8", classifier.KindDML},
		{"CREATE TABLE next_table (id NUMBER)", classifier.KindUnknown},
		{"TRUNCATE TABLE edits", classifier.KindUnknown},
		{"COMMIT", classifier.KindUnknown},
		{"ROLLBACK", classifier.KindUnknown},
		{"SET TRANSACTION READ ONLY", classifier.KindUnknown},
		{"SAVEPOINT draft", classifier.KindUnknown},
		{"BEGIN NULL; END;", classifier.KindUnknown},
		{"CALL log_bookkeeping()", classifier.KindUnknown},
		{"SELECT report_value(id) FROM edits", classifier.KindUnknown},
		{"WITH FUNCTION sample RETURN NUMBER IS BEGIN RETURN 1; END; SELECT sample() FROM DUAL", classifier.KindUnknown},
		{"SELECT invoices_seq.NEXTVAL FROM DUAL", classifier.KindUnknown},
		{"SELECT id FROM edits@warehouse", classifier.KindUnknown},
		{"UPDATE edits@warehouse SET id = 4", classifier.KindUnknown},
		{"SELECT id FROM edits FOR UPDATE", classifier.KindUnknown},
		{"INSERT /*+ APPEND */ INTO edits VALUES (4)", classifier.KindUnknown},
		{"INSERT INTO edits SELECT id FROM archive", classifier.KindUnknown},
		{"UPDATE edits SET id = 4 RETURNING id INTO :result", classifier.KindUnknown},
		{"DELETE FROM edits LOG ERRORS", classifier.KindUnknown},
		{"SELECT 1 FROM DUAL; SELECT 2 FROM DUAL", classifier.KindUnknown},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			got, err := new(oracleDriver).ClassifyManualCommit(t.Context(), tc.sql)
			if err != nil || got.Kind != tc.kind || tc.kind != classifier.KindUnknown && (got.StatementCount != 1 || got.ReturnsRows) {
				t.Fatalf("classify = %+v, %v; want %s", got, err, tc.kind)
			}
		})
	}
}
