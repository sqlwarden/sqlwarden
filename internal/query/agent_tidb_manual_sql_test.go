package query

import (
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

func TestTiDBManualCommitClassification(t *testing.T) {
	d, err := engine.New("tidb")
	if err != nil {
		t.Fatal(err)
	}
	manual, ok := d.(transaction.ManualCommitSession)
	if !ok {
		t.Fatalf("%T does not support named manual commit", d)
	}
	for sql, want := range map[string]classifier.Kind{
		"SELECT id FROM edits WHERE id=1 ORDER BY id LIMIT 50":        classifier.KindDQL,
		"SELECT count(*) FROM edits":                                  classifier.KindDQL,
		"SELECT 'a; b' AS label;":                                     classifier.KindDQL,
		"INSERT INTO edits (id) VALUES (1), (2)":                      classifier.KindDML,
		"UPDATE edits SET id=id+1 WHERE id=2":                         classifier.KindDML,
		"DELETE FROM edits WHERE id=1":                                classifier.KindDML,
		"DELETE FROM edits":                                           classifier.KindDML,
		"SELECT 1; SELECT 2":                                          classifier.KindUnknown,
		"SELECT id FROM edits FOR UPDATE":                             classifier.KindUnknown,
		"SELECT id FROM edits LOCK IN SHARE MODE":                     classifier.KindUnknown,
		"SELECT count(id) FROM edits":                                 classifier.KindUnknown,
		"SELECT nextval('ids')":                                       classifier.KindUnknown,
		"SELECT id FROM edits AS OF TIMESTAMP '2024-01-01 00:00:00'":  classifier.KindUnknown,
		"SELECT id FROM edits WHERE id IN (SELECT id FROM old_edits)": classifier.KindUnknown,
		"SELECT id FROM edits /* sample comment */":                   classifier.KindUnknown,
		"BATCH ON id LIMIT 100 DELETE FROM edits WHERE id=1":          classifier.KindUnknown,
		"INSERT INTO edits SELECT 1":                                  classifier.KindUnknown,
		"INSERT INTO edits VALUES (1) ON DUPLICATE KEY UPDATE id=2":   classifier.KindUnknown,
		"UPDATE edits, old_edits SET edits.id=2 WHERE edits.id=1":     classifier.KindUnknown,
		"UPDATE edits SET id=nextval('ids') WHERE id=1":               classifier.KindUnknown,
		"ALTER TABLE edits ADD COLUMN new_value INT":                  classifier.KindUnknown,
		"BEGIN PESSIMISTIC":                                           classifier.KindUnknown,
		"COMMIT":                                                      classifier.KindUnknown,
		"ROLLBACK TO SAVEPOINT a":                                     classifier.KindUnknown,
		"SET autocommit = 1":                                          classifier.KindUnknown,
	} {
		t.Run(sql, func(t *testing.T) {
			got, err := manual.ClassifyManualCommit(t.Context(), sql)
			if err != nil || got.Kind != want {
				t.Fatalf("got %+v, %v; want %s", got, err, want)
			}
		})
	}
}
