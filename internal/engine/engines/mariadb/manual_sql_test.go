package mariadb

import (
	"testing"

	"github.com/sqlwarden/internal/engine/classifier"
)

func TestManualCommitClassification(t *testing.T) {
	for sql, want := range map[string]classifier.Kind{
		"SELECT id FROM edits WHERE id IN (1, 2) ORDER BY id": classifier.KindDQL,
		"SELECT COUNT(*) FROM edits":                          classifier.KindDQL,
		"SELECT 'a; b';":                                      classifier.KindDQL,
		"INSERT INTO edits (id) VALUES (1), (2)":              classifier.KindDML,
		"UPDATE edits SET id=id+1 WHERE id=1":                 classifier.KindDML,
		"DELETE FROM edits WHERE id=1":                        classifier.KindDML,
		"SELECT id FROM edits FOR UPDATE":                     classifier.KindUnknown,
		"SELECT 1 INTO @local":                                classifier.KindUnknown,
		"SELECT sample_function()":                            classifier.KindUnknown,
		"SELECT NEXT VALUE FOR edits_sequence":                classifier.KindUnknown,
		"INSERT DELAYED INTO edits VALUES (1)":                classifier.KindUnknown,
		"INSERT INTO edits SELECT id FROM previous_edits":     classifier.KindUnknown,
		"REPLACE INTO edits VALUES (1)":                       classifier.KindUnknown,
		"CALL refresh_edits()":                                classifier.KindUnknown,
		"ALTER TABLE edits ADD COLUMN name VARCHAR(20)":       classifier.KindUnknown,
		"START TRANSACTION":                                   classifier.KindUnknown,
		"COMMIT":                                              classifier.KindUnknown,
		"DELIMITER //\nSELECT 1//":                            classifier.KindUnknown,
		"SELECT 1; SELECT 2":                                  classifier.KindUnknown,
		"SELECT /* report rows */ id FROM edits":              classifier.KindUnknown,
	} {
		got, err := (&driver{}).ClassifyManualCommit(t.Context(), sql)
		if err != nil || got.Kind != want {
			t.Errorf("%q: got %v, %v; want %v", sql, got.Kind, err, want)
		}
	}
}
