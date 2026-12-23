package sqlserver

import (
	"context"
	"testing"

	"github.com/sqlwarden/internal/engine/classifier"
)

func TestClassifySelect(t *testing.T) {
	d := &Driver{}
	res, err := d.Classify(context.Background(), classifier.Request{SQL: "SELECT * FROM dbo.t"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != classifier.KindDQL {
		t.Fatalf("want DQL, got %v", res.Kind)
	}
}

func TestClassifyInsertUpdateDelete(t *testing.T) {
	d := &Driver{}
	for _, sql := range []string{
		"INSERT INTO dbo.t (a) VALUES (1)",
		"UPDATE dbo.t SET a = 1",
		"DELETE FROM dbo.t",
		"MERGE INTO dbo.t USING dbo.s ON dbo.t.id = dbo.s.id WHEN MATCHED THEN UPDATE SET a = 1",
	} {
		res, err := d.Classify(context.Background(), classifier.Request{SQL: sql})
		if err != nil {
			t.Fatalf("%q: %v", sql, err)
		}
		if res.Kind != classifier.KindDML {
			t.Fatalf("%q: want DML, got %v", sql, res.Kind)
		}
	}
}

func TestClassifyDDL(t *testing.T) {
	d := &Driver{}
	for _, sql := range []string{
		"CREATE TABLE dbo.t (id INT)",
		"ALTER TABLE dbo.t ADD b INT",
		"DROP TABLE dbo.t",
		"TRUNCATE TABLE dbo.t",
	} {
		res, err := d.Classify(context.Background(), classifier.Request{SQL: sql})
		if err != nil {
			t.Fatalf("%q: %v", sql, err)
		}
		if res.Kind != classifier.KindDDL {
			t.Fatalf("%q: want DDL, got %v", sql, res.Kind)
		}
	}
}

func TestClassifyGoBatchIgnoredNotUnknownWhole(t *testing.T) {
	d := &Driver{}
	res, err := d.Classify(context.Background(), classifier.Request{SQL: "SELECT 1\nGO"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != classifier.KindDQL {
		t.Fatalf("want DQL (GO excluded), got %v", res.Kind)
	}
}

func TestClassifySyntaxErrorIsUnknown(t *testing.T) {
	d := &Driver{}
	res, err := d.Classify(context.Background(), classifier.Request{SQL: "SELEC 1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != classifier.KindUnknown {
		t.Fatalf("want Unknown, got %v", res.Kind)
	}
}

func TestClassifySelectInto(t *testing.T) {
	for sql, want := range map[string]classifier.Kind{
		"SELECT * INTO prices_copy FROM prices":                                  classifier.KindDDL,
		"select*into[prices_copy]from[prices]":                                   classifier.KindDDL,
		"SELECT 1 AS n\n\tINTO/* the copy */dbo.prices_copy -- done":             classifier.KindDDL,
		"SELECT 1 AS n /* /* nested */ */ INTO prices_copy":                      classifier.KindDDL,
		"SELECT * INTO archive.dbo.prices_copy FROM prices":                      classifier.KindDDL,
		"SELECT * INTO #prices_copy FROM prices":                                 classifier.KindDDL,
		"SELECT * INTO ##prices_copy FROM prices":                                classifier.KindDDL,
		"WITH p AS (SELECT 1 AS n) SELECT n INTO prices_copy FROM p":             classifier.KindDDL,
		"WITH p AS (SELECT 1 AS n INTO prices_copy) SELECT n FROM p":             classifier.KindDDL,
		"SELECT 1 AS n INTO prices_copy UNION ALL SELECT 2":                      classifier.KindDDL,
		"SELECT 1 AS n UNION ALL SELECT 2 INTO prices_copy":                      classifier.KindDDL,
		"SELECT * FROM (SELECT * INTO prices_copy FROM prices) AS p":             classifier.KindDDL,
		"SELECT 1 WHERE EXISTS (SELECT 1 AS n INTO prices_copy)":                 classifier.KindDDL,
		"SELECT * FROM prices CROSS APPLY (SELECT 1 AS n INTO prices_copy) AS p": classifier.KindDDL,
		"SELECT 1 AS n INTO prices_copy OPTION (MAXDOP 1)":                       classifier.KindDDL,
		"SELECT 1; SELECT 1 AS n INTO prices_copy; SELECT 2":                     classifier.KindDDL,
		"SELECT 1 SELECT 1 AS n INTO prices_copy":                                classifier.KindDDL,
		"SELECT 1\nGO\nSELECT 1 AS n INTO prices_copy\nGO":                       classifier.KindDDL,
		"SELECT 1 AS n INTO prices_copy; DROP TABLE prices":                      classifier.KindDDL,
		"SELECT 1 AS n INTO prices_copy; DELETE FROM prices":                     classifier.KindUnknown,
		"BEGIN SELECT 1 AS n INTO prices_copy END":                               classifier.KindUnknown,
		"IF 1 = 1 SELECT 1 AS n INTO prices_copy":                                classifier.KindUnknown,
		"BEGIN TRY SELECT 1 AS n INTO prices_copy END TRY BEGIN CATCH END CATCH": classifier.KindUnknown,

		"SELECT 'INTO prices_copy' AS n":                           classifier.KindDQL,
		"SELECT 1 AS n /* INTO prices_copy */ -- INTO prices_copy": classifier.KindDQL,
		"SELECT [into] FROM prices":                                classifier.KindDQL,
		"WITH p AS (SELECT 1 AS n) SELECT n FROM p UNION SELECT 2": classifier.KindDQL,
	} {
		requireKind(t, sql, want)
	}
}

// The omni lexer reads these characters as part of a name or a comment, while
// SQL Server reads them as spacing.
func TestClassifyServerSpacing(t *testing.T) {
	for _, space := range "\u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u200b\u2028\u2029\u202f\u205f\u3000" {
		s := string(space)
		for sql, want := range map[string]classifier.Kind{
			"SELECT 1 AS n" + s + "INTO" + s + "prices_copy": classifier.KindDDL,
			"SELECT 1 AS n" + s + "DELETE" + s + "prices":    classifier.KindDML,
			"SELECT 'a" + s + "INTO" + s + "b' AS n":         classifier.KindDQL,
		} {
			requireKind(t, sql, want)
		}
	}
	requireKind(t, "SELECT 1 AS n -- note\rINTO prices_copy", classifier.KindDDL)
	requireKind(t, "SELECT 1 -- note\rDELETE FROM prices", classifier.KindDML)
	requireKind(t, "SELECT 1 -- note\r\nFROM prices", classifier.KindDQL)
}

func requireKind(t *testing.T, sql string, want classifier.Kind) {
	t.Helper()
	got, err := (&Driver{}).Classify(context.Background(), classifier.Request{SQL: sql})
	if err != nil {
		t.Fatalf("%q: %v", sql, err)
	}
	if got.Kind != want {
		t.Errorf("Classify(%q) = %v, want %v", sql, got.Kind, want)
	}
}
