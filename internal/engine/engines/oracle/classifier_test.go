package oracle

import (
	"context"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/engine/classifier"
)

func TestOracleClassify(t *testing.T) {
	d := &oracleDriver{}
	cases := []struct {
		name string
		sql  string
		want classifier.Kind
	}{
		{"select", "SELECT * FROM employees", classifier.KindDQL},
		{"select from dual", "SELECT 1 FROM dual", classifier.KindDQL},
		{"select for update", "SELECT * FROM employees FOR UPDATE", classifier.KindUnknown},
		{"insert", "INSERT INTO t (a) VALUES (1)", classifier.KindDML},
		{"update", "UPDATE t SET a = 1", classifier.KindDML},
		{"delete", "DELETE FROM t", classifier.KindDML},
		{"merge", "MERGE INTO t USING s ON (t.id = s.id) WHEN MATCHED THEN UPDATE SET t.a = s.a", classifier.KindDML},
		{"create table", "CREATE TABLE t (a NUMBER)", classifier.KindDDL},
		{"alter table", "ALTER TABLE t ADD (b NUMBER)", classifier.KindDDL},
		{"drop", "DROP TABLE t", classifier.KindDDL},
		{"truncate", "TRUNCATE TABLE t", classifier.KindDDL},
		{"comment", "COMMENT ON TABLE t IS 'x'", classifier.KindDDL},
		{"grant", "GRANT SELECT ON t TO hr", classifier.KindDDL},
		{"anonymous block", "BEGIN NULL; END;", classifier.KindUnknown},
		// Such a function can save changes of its own, also in read-only mode.
		{"select with its own function", "WITH FUNCTION f RETURN NUMBER IS BEGIN RETURN 1; END; SELECT f FROM dual", classifier.KindUnknown},
		{"syntax error", "SELECT FROM ( WHERE", classifier.KindUnknown},
		{"dql then ddl", "SELECT 1 FROM dual;\nDROP TABLE t", classifier.KindDDL},
		{"ddl then dml", "CREATE TABLE t (a NUMBER);\nINSERT INTO t VALUES (1)", classifier.KindUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := d.Classify(context.Background(), classifier.Request{SQL: tc.sql})
			if err != nil {
				t.Fatalf("Classify: %v", err)
			}
			if got.Kind != tc.want {
				t.Fatalf("Classify(%q).Kind = %v, want %v", tc.sql, got.Kind, tc.want)
			}
			if got.Source != "omni" {
				t.Errorf("Source = %q, want omni", got.Source)
			}
		})
	}
}

func TestOracleClassifyLockingReads(t *testing.T) {
	for _, sql := range []string{
		"SELECT * FROM prices FOR UPDATE",
		"SELECT * FROM prices FOR UPDATE OF price SKIP LOCKED",
		"SELECT * FROM prices FOR UPDATE NOWAIT",
		"SELECT * FROM prices FOR UPDATE WAIT 3",
		"WITH p AS (SELECT 1 AS n FROM dual) SELECT * FROM prices FOR UPDATE",
		"SELECT * FROM prices/**/FOR/**/UPDATE",
		"SELECT 1 FROM dual; SELECT * FROM prices FOR UPDATE",
	} {
		requireOracleKind(t, sql, classifier.KindUnknown)
	}
	requireOracleKind(t, "SELECT 'FOR UPDATE' FROM prices -- FOR UPDATE", classifier.KindDQL)
}

// Oracle reads these characters as spacing. The omni lexer reads them as part of
// a name, as the end of the script, or not at all.
func TestOracleClassifyServerSpacing(t *testing.T) {
	for _, space := range []string{"\u3000", "\x00", "\v"} {
		for _, tt := range []struct {
			sql  string
			want classifier.Kind
		}{
			{"SELECT * FROM prices FOR_UPDATE", classifier.KindUnknown},
			{"SELECT * FROM prices_FOR_UPDATE", classifier.KindUnknown},
			{"SELECT * FROM prices p_FOR_UPDATE_OF_price_WAIT_3", classifier.KindUnknown},
			{"SELECT id FROM prices ORDER BY id_FOR_UPDATE", classifier.KindUnknown},
			{"SELECT 'it''s' n FROM prices_/* it's */_FOR_UPDATE", classifier.KindUnknown},
			{"SELECT q'[ ' ]' n FROM prices_FOR_UPDATE", classifier.KindUnknown},
			// After the space, q' starts quoted text that contains the FOR UPDATE
			// only up to the bracket.
			{"SELECT 1 a,_q'[ ' ]' b FROM prices FOR_UPDATE -- '", classifier.KindUnknown},
			{"SELECT :a_FROM prices FOR_UPDATE", classifier.KindUnknown},
			{"SELECT 1 FROM dual;_DELETE_FROM_prices", classifier.KindDML},
			{"_SELECT_1_n_FROM_dual_", classifier.KindDQL},
			{"SELECT 'a_b' FROM dual", classifier.KindDQL},
			{"SELECT 1 AS \"a_FOR_UPDATE\" FROM dual", classifier.KindDQL},
			{"SELECT 1 /*_FOR_UPDATE */ FROM dual --_FOR_UPDATE", classifier.KindDQL},
		} {
			requireOracleKind(t, strings.ReplaceAll(tt.sql, "_", space), tt.want)
		}
	}

	// A wide space after q' is the delimiter, so the text ends at the second one.
	requireOracleKind(t, "SELECT q'\u3000 ' || \u3000' n FROM prices FOR UPDATE -- '", classifier.KindUnknown)

	// Oracle reads a full-width symbol like the ASCII one.
	requireOracleKind(t, "SELECT id，price FROM prices WHERE id＞＝1", classifier.KindDQL)
	requireOracleKind(t, "SELECT * FROM prices WHERE id＝ABS（1）FOR UPDATE", classifier.KindUnknown)
	requireOracleKind(t, "SELECT * FROM prices SAMPLE（99）FOR\u3000UPDATE", classifier.KindUnknown)
}

func requireOracleKind(t *testing.T, sql string, want classifier.Kind) {
	t.Helper()
	got, err := (&oracleDriver{}).Classify(context.Background(), classifier.Request{SQL: sql})
	if err != nil {
		t.Fatalf("%q: %v", sql, err)
	}
	if got.Kind != want {
		t.Errorf("Classify(%q) = %v, want %v", sql, got.Kind, want)
	}
}

// Only a statement that is nothing but a locking read shows its rows. The other
// statements stay as they were.
func TestOracleClassifyReturnsRows(t *testing.T) {
	for sql, want := range map[string]bool{
		"SELECT * FROM prices WHERE id = 7 FOR UPDATE;":        true,
		"SELECT * FROM prices FOR UPDATE OF price SKIP LOCKED": true,
		"SELECT * FROM prices ORDER BY id FOR UPDATE NOWAIT":   true,
		"SELECT * FROM prices FOR UPDATE WAIT 3":               true,
		"SELECT * FROM prices\u3000FOR\u3000UPDATE":            true,

		"SELECT id INTO v FROM prices FOR UPDATE":             false,
		"EXPLAIN PLAN FOR SELECT * FROM prices FOR UPDATE":    false,
		"SELECT 1 FROM dual; SELECT * FROM prices FOR UPDATE": false,
		"SELECT * FROM prices FOR UPDATE; DELETE FROM prices": false,
		"BEGIN NULL; END;":                false,
		"LOCK TABLE prices IN SHARE MODE": false,
	} {
		got, err := (&oracleDriver{}).Classify(context.Background(), classifier.Request{SQL: sql})
		if err != nil || got.ReturnsRows != want || got.Kind != classifier.KindUnknown {
			t.Errorf("Classify(%q) = %+v, %v, want unknown and ReturnsRows %v", sql, got, err, want)
		}
	}
}
