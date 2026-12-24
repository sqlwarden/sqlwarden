package sqlserver

import (
	"context"
	"strings"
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
	requireKind(t, "SELECT 1\x00DELETE FROM prices", classifier.KindDML)
	requireKind(t, "SELECT 1 AS n\x00INTO prices_copy", classifier.KindDDL)
	requireKind(t, "SELECT 1 AS n -- note\rINTO prices_copy", classifier.KindDDL)
	requireKind(t, "SELECT 1 -- note\rDELETE FROM prices", classifier.KindDML)
	requireKind(t, "SELECT 1 -- note\r\nFROM prices", classifier.KindDQL)
}

var (
	lockingHints = []string{"HOLDLOCK", "REPEATABLEREAD", "SERIALIZABLE", "TABLOCK", "TABLOCKX", "UPDLOCK", "XLOCK"}
	readingHints = []string{"FORCESCAN", "FORCESEEK", "FORCESEEK (ix (id))", "INDEX (1)", "INDEX (ix, 2)", "INDEX = (ix)",
		"NOEXPAND", "NOLOCK", "NOWAIT", "PAGLOCK", "READCOMMITTED", "READCOMMITTEDLOCK", "READPAST", "READUNCOMMITTED",
		"ROWLOCK", "SNAPSHOT", "SPATIAL_WINDOW_MAX_CELLS = 512"}
)

func TestClassifyTableHints(t *testing.T) {
	for _, hint := range lockingHints {
		for _, form := range []string{
			"SELECT * FROM prices WITH (%s)",
			"SELECT * FROM prices AS p WITH(NOLOCK, %s)",
			"SELECT * FROM prices WITH (INDEX(1) %s ROWLOCK)",
			"SELECT * FROM prices WITH ([%s])",
			"SELECT * FROM prices (%s)",
			"SELECT * FROM prices ((%s)) p",
			"SELECT * FROM prices ([%s]) AS p",
			"SELECT * FROM prices p (%s)",
			"SELECT * FROM prices\u3000WITH\u3000(\u3000%s\u3000)",
			"SELECT * FROM prices\x00WITH (%s)",
			"SELECT * FROM archive.dbo.prices WITH (%s)",
			"SELECT * FROM other.archive.dbo.prices WITH (%s)",
			"SELECT * FROM prices TABLESAMPLE (10 PERCENT) WITH (%s)",
			"SELECT * FROM a JOIN b WITH (%s) ON a.id = b.id",
			"SELECT * FROM a WITH (NOLOCK), b (%s)",
			"SELECT * FROM (SELECT * FROM prices WITH (%s)) AS p",
			"SELECT * FROM a CROSS APPLY (SELECT * FROM b WITH (%s)) AS p",
			"WITH p AS (SELECT * FROM prices WITH (%s)) SELECT * FROM p",
			"WITH p AS (SELECT * FROM prices) SELECT * FROM p WITH (%s)",
			"SELECT 1 UNION ALL SELECT id FROM prices WITH (%s)",
			"SELECT (SELECT MAX(id) FROM prices WITH (%s)) AS n",
			"SELECT 1 WHERE EXISTS (SELECT 1 FROM prices (%s))",
			"SELECT id FROM a ORDER BY (SELECT MAX(id) FROM prices WITH (%s))",
			"SELECT * FROM prices WITH (%s) PIVOT (SUM(price) FOR id IN ([1])) AS p",
			"SELECT * FROM prices OPTION (MAXDOP 1, TABLE HINT(prices, NOLOCK, %s))",
			"SELECT 1; SELECT * FROM prices WITH (%s)",
			"SELECT * INTO prices_copy FROM prices WITH (%s)",
		} {
			requireKind(t, strings.Replace(form, "%s", hint, 1), classifier.KindUnknown)
			requireKind(t, strings.Replace(form, "%s", strings.ToLower(hint), 1), classifier.KindUnknown)
		}
		requireKind(t, "UPDATE prices WITH ("+hint+") SET price = 1 WHERE id = 1", classifier.KindDML)
	}
	for _, hint := range readingHints {
		requireKind(t, "SELECT * FROM prices WITH ("+hint+")", classifier.KindDQL)
		requireKind(t, "SELECT * FROM prices AS p WITH (READPAST, "+hint+") JOIN b WITH (NOLOCK) ON p.id = b.id", classifier.KindDQL)
		requireKind(t, "SELECT * FROM prices OPTION (TABLE HINT(prices, "+hint+"))", classifier.KindDQL)
	}
	for sql, want := range map[string]classifier.Kind{
		"SELECT * FROM prices (NOLOCK)":                                   classifier.KindDQL,
		"SELECT updlock, [xlock] FROM holdlocks AS tablock":               classifier.KindDQL,
		"SELECT * FROM prices WHERE note = 'WITH (UPDLOCK)' -- (UPDLOCK)": classifier.KindDQL,
		"SELECT * FROM a CROSS APPLY dbo.prices_of(id) AS p":              classifier.KindDQL,
		"SELECT * FROM a CROSS APPLY dbo.prices_of(a.updlock) AS p":       classifier.KindDQL,
		"SELECT value FROM STRING_SPLIT('a,b', ',')":                      classifier.KindDQL,
		"SELECT * FROM prices WITH (NEWLOCK)":                             classifier.KindUnknown,
		"SELECT * FROM prices OPTION (TABLE HINT(prices, NEWLOCK))":       classifier.KindUnknown,
	} {
		requireKind(t, sql, want)
	}
}

func TestClassifyHiddenQueries(t *testing.T) {
	for sql, want := range map[string]classifier.Kind{
		"SELECT * FROM OPENQUERY(other, 'SELECT 1')":                                           classifier.KindUnknown,
		"select * from openquery([other], N'SELECT 1') as q":                                   classifier.KindUnknown,
		"SELECT * FROM a JOIN OPENQUERY(other, 'SELECT 1') q ON q.id = a.id":                   classifier.KindUnknown,
		"WITH q AS (SELECT * FROM OPENQUERY(other, 'SELECT 1')) SELECT * FROM q":               classifier.KindUnknown,
		"SELECT 1 WHERE EXISTS (SELECT 1 FROM OPENQUERY(other, 'SELECT 1'))":                   classifier.KindUnknown,
		"SELECT * INTO prices_copy FROM OPENQUERY(other, 'SELECT 1')":                          classifier.KindUnknown,
		"INSERT INTO prices SELECT * FROM OPENQUERY(other, 'SELECT 1')":                        classifier.KindUnknown,
		"UPDATE p SET price = 1 FROM prices p JOIN OPENQUERY(other, 'SELECT 1') q ON 1 = 1":    classifier.KindUnknown,
		"DELETE FROM prices WHERE id IN (SELECT id FROM OPENQUERY(other, 'SELECT 1'))":         classifier.KindUnknown,
		"MERGE prices USING OPENQUERY(other, 'SELECT 1') q ON 1 = 0 WHEN MATCHED THEN DELETE;": classifier.KindUnknown,
		"DELETE FROM OPENQUERY(other, 'SELECT * FROM orders')":                                 classifier.KindUnknown,
		"SELECT * FROM OPENROWSET('MSOLEDBSQL', 'Server=other', 'SELECT 1') AS q":              classifier.KindUnknown,
		"SELECT * FROM OPENROWSET('MSOLEDBSQL', 'other';'sam';'secret', 'SELECT 1') AS q":      classifier.KindUnknown,

		"SELECT [openquery] FROM prices WHERE note = 'OPENQUERY(other, ''SELECT 1'')'": classifier.KindDQL,
		"SELECT * FROM OPENJSON('[1]') WITH (n int '$')":                               classifier.KindDQL,
	} {
		requireKind(t, sql, want)
	}
}

// These reach files or other servers too. The test records how they count today,
// so that a change is a decision and not an accident.
func TestClassifyOtherRemoteReads(t *testing.T) {
	for sql, want := range map[string]classifier.Kind{
		"SELECT * FROM OPENROWSET(BULK '/tmp/prices.txt', SINGLE_CLOB) AS f":              classifier.KindUnknown,
		"SELECT * FROM OPENDATASOURCE('MSOLEDBSQL', 'Server=other').archive.dbo.prices":   classifier.KindUnknown,
		"SELECT * FROM OPENROWSET('MSOLEDBSQL', 'Server=other', archive.dbo.prices) AS p": classifier.KindDQL,
		"SELECT * FROM other.archive.dbo.prices":                                          classifier.KindDQL,
	} {
		requireKind(t, sql, want)
	}
}

// INSERT ... EXEC runs any SQL, so it needs the same permission as EXEC alone.
func TestClassifyInsertExec(t *testing.T) {
	for _, exec := range []string{
		"EXEC('DROP TABLE prices')",
		"execute ( N'DROP' + ' TABLE prices' )",
		"EXEC(@sql)",
		"EXEC @procedure",
		"EXEC dbo.drop_prices",
		"EXEC dbo.drop_prices;2",
		"EXECUTE dbo.drop_prices @id = 1, @out = @x OUTPUT WITH RECOMPILE",
		"EXEC sp_executesql N'DROP TABLE prices'",
		"EXEC other.archive.dbo.drop_prices",
		"EXEC('DROP TABLE prices') AS USER = 'sam'",
		"EXEC('DROP TABLE prices') AT other",
		"EXEC('DROP TABLE prices WHERE id = ?', 7) AS LOGIN = 'sam' AT other",
		"EXEC('DROP TABLE prices') AT DATA_SOURCE other",
	} {
		requireKind(t, exec, classifier.KindUnknown)
		for _, form := range []string{
			"INSERT INTO log %s",
			"INSERT log(line)%s",
			"INSERT[log]%s",
			"INSERT TOP (1) INTO dbo.log WITH (TABLOCK) (line) %s",
			"INSERT INTO #log %s",
			"INSERT INTO @log %s",
			"INSERT INTO log OUTPUT inserted.line %s",
			"WITH p AS (SELECT 1 AS n) INSERT INTO log %s",
			"SELECT 1; INSERT INTO log %s",
			"DELETE FROM log INSERT INTO log %s",
			"INSERT INTO log %s; SELECT 1",
			"INSERT INTO log VALUES (1)\nGO\nINSERT INTO log %s\nGO",
			"DECLARE @sql VARCHAR(99) = 'DROP TABLE prices'; INSERT INTO log %s",
			"BEGIN INSERT INTO log %s END",
			"IF 1 = 1 INSERT INTO log %s",
			"BEGIN TRY INSERT INTO log %s END TRY BEGIN CATCH END CATCH",
			"INSERT\n\tINTO/**/log/* a */%s -- done",
			"INSERT INTO log -- note\r%s",
			"INSERT\u00a0INTO\u3000log\u00a0%s",
			"INSERT INTO log\x00%s",
		} {
			requireKind(t, strings.Replace(form, "%s", exec, 1), classifier.KindUnknown)
		}
	}
	for _, sql := range []string{
		"INSERT INTO log VALUES ('EXEC(''DROP TABLE prices'')') -- EXEC('DROP TABLE prices')",
		"INSERT INTO [exec] ([execute]) SELECT [exec] FROM prices",
		"INSERT INTO log DEFAULT VALUES",
	} {
		requireKind(t, sql, classifier.KindDML)
	}
}

func TestClassifyReturnsRows(t *testing.T) {
	for sql, want := range map[string]bool{
		"SELECT 1":                                                true,
		"SELECT * FROM prices WITH (UPDLOCK)":                     true,
		"SELECT * FROM OPENQUERY(other, 'SELECT 1')":              true,
		"SELECT 1; SELECT * FROM prices WITH (UPDLOCK)":           true,
		"SELECT * INTO prices_copy FROM prices WITH (UPDLOCK)":    false,
		"SELECT * FROM prices WITH (UPDLOCK); DELETE FROM prices": false,
		"DELETE FROM prices":                                      false,
		"SELECT * FROM prices WITH (NEWLOCK)":                     false,
		"":                                                        false,
	} {
		got, err := (&Driver{}).Classify(context.Background(), classifier.Request{SQL: sql})
		if err != nil || got.ReturnsRows != want {
			t.Errorf("Classify(%q) = %+v, %v, want ReturnsRows %v", sql, got, err, want)
		}
	}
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
