//go:build engine_onboarding && !enterprise

package classifier

import (
	"context"
	"testing"
)

func TestHeuristicClassifies(t *testing.T) {
	c := NewHeuristic()
	for sql, want := range map[string]Kind{
		"SELECT * FROM t":                      KindDQL,
		"select\n*\nfrom t":                    KindDQL,
		"(SELECT 1) UNION (SELECT 2)":          KindDQL,
		"WITH a AS (SELECT 1) SELECT * FROM a": KindDQL,
		"SELECT delete_flag, updated FROM t;":  KindDQL,
		"SHOW TABLES":                          KindDQL,
		"SELECT 1; SELECT 2":                   KindDQL,

		"DROP TABLE t":                         KindDDL,
		"CREATE\nTABLE t(id int)":              KindDDL,
		"TRUNCATE\tt":                          KindDDL,
		"CREATE TABLE t AS SELECT 1; SELECT 1": KindDDL,

		"DELETE FROM t WHERE id = 1":       KindDML,
		"DELETE\nFROM t":                   KindDML,
		"UPDATE\tt SET a = 1":              KindDML,
		"INSERT/**/INTO t VALUES (1)":      KindDML,
		`SELECT '\''; DELETE FROM t; -- '`: KindDML,
		"SELECT 1; DELETE\nFROM t":         KindDML,
		"EXPLAIN ANALYZE DELETE FROM t":    KindDML,
		"WITH old AS (SELECT id FROM t)\nDELETE\nFROM t WHERE id IN (SELECT id FROM old)": KindDML,
		"WITH gone AS (DELETE\tFROM t RETURNING id) SELECT * FROM gone":                   KindDML,
		"WITH x AS (UPDATE/* all */t SET a = 1 RETURNING a) SELECT * FROM x":              KindDML,
		"WITH x AS (SELECT 1) DELETE\u00a0FROM t":                                         KindDML,
		"WITH x AS (SELECT 1) MERGE(t)":                                                   KindDML,

		"":                                 KindUnknown,
		"VACUUM":                           KindUnknown,
		"CALL purge()":                     KindUnknown,
		"-- note\nSELECT 1":                KindUnknown,
		"SELECT * INTO copy FROM t":        KindUnknown,
		"SELECT * FROM t FOR UPDATE":       KindUnknown,
		"SELECT * FROM t FOR\nSHARE":       KindUnknown,
		"SELECT 1; VACUUM":                 KindUnknown,
		"DELETE FROM t; DROP TABLE t":      KindUnknown,
		"WITH x AS (SELECT 1) CREATE\n(t)": KindUnknown,
		"SELECT 1 /*! INTO OUTFILE 'f' */": KindUnknown,
	} {
		got, err := c.Classify(context.Background(), Request{SQL: sql})
		if err != nil {
			t.Fatalf("Classify(%q): %v", sql, err)
		}
		if got.Kind != want || got.Source != "heuristic" {
			t.Errorf("Classify(%q) = %+v, want kind %q from the heuristic", sql, got, want)
		}
	}
}
