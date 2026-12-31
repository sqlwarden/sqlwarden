package query

import (
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

func TestCockroachManualCommitClassification(t *testing.T) {
	d, err := engine.New("cockroachdb")
	if err != nil {
		t.Fatal(err)
	}
	manual, ok := d.(transaction.ManualCommitSession)
	if !ok {
		t.Fatalf("%T does not support named manual commit", d)
	}
	for sql, kind := range map[string]classifier.Kind{
		"SELECT id FROM edits WHERE id=1 ORDER BY id LIMIT 50":       classifier.KindDQL,
		"SELECT count(*) FROM edits":                                 classifier.KindDQL,
		"SELECT 'a; b' AS label;":                                    classifier.KindDQL,
		"SELECT 1 UNION ALL SELECT 2":                                classifier.KindDQL,
		"INSERT INTO edits (id) VALUES (1), (2)":                     classifier.KindDML,
		"UPDATE edits SET id=id+1 WHERE id=2":                        classifier.KindDML,
		"DELETE FROM edits WHERE id=1":                               classifier.KindDML,
		"DELETE FROM edits":                                          classifier.KindDML,
		"SELECT 1; SELECT 2":                                         classifier.KindUnknown,
		"SELECT 1\x00":                                               classifier.KindUnknown,
		"SELECT id INTO copied FROM edits":                           classifier.KindUnknown,
		"SELECT id FROM edits FOR UPDATE":                            classifier.KindUnknown,
		"SELECT 1 FROM (SELECT id FROM edits FOR UPDATE) q":          classifier.KindUnknown,
		"SELECT nextval('ids')":                                      classifier.KindUnknown,
		"SELECT count(id) FROM edits":                                classifier.KindUnknown,
		"SELECT count(*) FROM otherdb.public.edits":                  classifier.KindUnknown,
		"SELECT * FROM [SHOW SESSIONS]":                              classifier.KindUnknown,
		"WITH w AS (DELETE FROM edits RETURNING id) SELECT * FROM w": classifier.KindUnknown,
		"INSERT INTO edits SELECT 1":                                 classifier.KindUnknown,
		"INSERT INTO edits VALUES (1) ON CONFLICT DO NOTHING":        classifier.KindUnknown,
		"INSERT INTO edits VALUES (1) RETURNING id":                  classifier.KindUnknown,
		"INSERT INTO edits VALUES (nextval('ids'))":                  classifier.KindUnknown,
		"UPDATE edits SET id=nextval('ids') WHERE id=1":              classifier.KindUnknown,
		"DELETE FROM edits WHERE id=nextval('ids')":                  classifier.KindUnknown,
		"UPDATE edits SET id=2 FROM other WHERE edits.id=other.id":   classifier.KindUnknown,
		"UPSERT INTO edits VALUES (1)":                               classifier.KindUnknown,
		"BEGIN":                                                      classifier.KindUnknown,
		"COMMIT":                                                     classifier.KindUnknown,
		"ROLLBACK TO SAVEPOINT a":                                    classifier.KindUnknown,
		"SET force_savepoint_restart = on":                           classifier.KindUnknown,
		"SET autocommit_before_ddl = on":                             classifier.KindUnknown,
		"ALTER TABLE edits ADD COLUMN n INT":                         classifier.KindUnknown,
	} {
		t.Run(sql, func(t *testing.T) {
			got, err := manual.ClassifyManualCommit(t.Context(), sql)
			if err != nil || got.Kind != kind {
				t.Fatalf("got %+v, %v; want %s", got, err, kind)
			}
		})
	}
}
