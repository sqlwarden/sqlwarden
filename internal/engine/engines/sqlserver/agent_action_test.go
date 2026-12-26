package sqlserver

import (
	"database/sql"
	"net/url"
	"testing"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/execution/executiontest"
)

func TestAgentActionSequenceSurvivesRollback(t *testing.T) {
	d := newConnectedDriver(t)
	ctx, db := t.Context(), d.DB()
	if tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true}); err == nil {
		_ = tx.Rollback()
		t.Fatal("driver accepted a read-only transaction; check enforcement")
	}
	if _, err := db.ExecContext(ctx, "CREATE SEQUENCE action_seq START WITH 1"); err != nil {
		t.Fatalf("sequence setup: %T", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP SEQUENCE action_seq") }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal("begin")
	}
	defer func() { _ = tx.Rollback() }()
	const read = "SELECT NEXT VALUE FOR action_seq"
	classification, err := d.Classify(ctx, classifier.Request{SQL: read})
	if err != nil || classification.Kind != classifier.KindDQL {
		t.Fatal("expected a classified read")
	}
	stmt, err := tx.PrepareContext(ctx, read)
	if err != nil {
		t.Fatalf("prepare read: %T", err)
	}
	defer func() { _ = stmt.Close() }()
	var first, second int
	if err := stmt.QueryRowContext(ctx).Scan(&first); err != nil {
		t.Fatalf("advance sequence: %T", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal("rollback")
	}
	if err := db.QueryRowContext(ctx, "SELECT NEXT VALUE FOR action_seq").Scan(&second); err != nil || second != first+1 {
		t.Fatalf("expected sequence change to survive rollback: %T", err)
	}
}

func TestAgentAction(t *testing.T) {
	d := newConnectedDriver(t)
	ctx, db := t.Context(), d.DB()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "CREATE SEQUENCE action_seq START WITH 1"); err != nil {
		t.Fatalf("sequence setup: %T", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP SEQUENCE action_seq") }()
	executiontest.RunAgentAction(t, db, executiontest.AgentAction{
		Driver: "sqlserver", DSN: testDSN,
		Read:    "WITH nextval AS (SELECT 123 AS n) SELECT n, -4.25, 'NEXT VALUE FOR action_seq', 'OPENQUERY', NULL, 0x00FF, CAST('20250102' AS date) FROM nextval",
		Disable: "SELECT @@OPTIONS",
		Script:  "SELECT 1; COMMIT; SELECT NEXT VALUE FOR action_seq",
		Writes: []string{
			"SELECT NEXT VALUE FOR action_seq",
			"SELECT NeXt /* n */ VALUE FOR [dbo].[action_seq] OVER (ORDER BY n) FROM (SELECT 1 n) x",
			"SELECT 1 WHERE NEXT VALUE FOR action_seq > 0",
			"SELECT (SELECT NEXT VALUE FOR action_seq)",
			"WITH n AS (SELECT NEXT VALUE FOR action_seq v) SELECT * FROM n",
			"SELECT 1 ORDER BY NEXT VALUE FOR action_seq",
			"SELECT CASE WHEN 1=1 THEN NEXT VALUE FOR action_seq END",
			"SELECT ABS(NEXT VALUE FOR action_seq)",
			"SELECT * FROM (SELECT 1 n) x CROSS APPLY (SELECT NEXT VALUE FOR action_seq v) y",
			"SELECT * FROM OPENQUERY(srv,'SELECT NEXT VALUE FOR action_seq')",
			"SELECT * FROM [OPENQUERY](srv,'SELECT 1')",
			"SELECT * FROM OPENROWSET('provider','server','SELECT 1')",
			"SELECT * FROM OPENROWSET('provider','server',db.dbo.t)",
			"SELECT * FROM OPENDATASOURCE('provider','server').db.dbo.t",
			"SELECT * FROM [srv].[db].[dbo].[t]",
			"SELECT * FROM srv...t",
			"SELECT * FROM srv.db..t",
			"SELECT * FROM srv..dbo.t",
			"SELECT * FROM (SELECT 1 n) x CROSS APPLY oPeNrOwSeT /* remote */ ('p','s',db.dbo.t) y",
			"SELECT 1 WHERE EXISTS (SELECT 1 FROM srv...t)",
			"WITH n AS (SELECT * FROM srv...t) SELECT * FROM n",
			"SELECT 1 ORDER BY (SELECT n FROM srv...t)",
			"SELECT CASE WHEN 1=1 THEN (SELECT n FROM srv...t) END",
			"SELECT ABS((SELECT n FROM srv...t))",
		},
		Refused: []string{
			"SELECT 1; SELECT 2",
			"SELECT 1 SELECT 2",
			"SET XACT_ABORT ON",
			"SELECT 1 AS n INTO #action_temp",
			"BEGIN TRANSACTION",
		},
		Unchanged: func(t *testing.T) {
			var n int
			if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sys.sequences WHERE name='action_seq' AND last_used_value IS NULL").Scan(&n); err != nil || n != 1 {
				t.Fatalf("sequence changed or check failed: %T", err)
			}
		},
		Slow: slowStatement,
		Running: `SELECT COUNT(*) FROM sys.dm_exec_requests r CROSS APPLY sys.dm_exec_sql_text(r.sql_handle) t
 WHERE r.session_id<>@@SPID AND t.text LIKE '%sys.all_objects a,%'`,
		Sessions: "SELECT COUNT(*) FROM sys.dm_exec_sessions WHERE is_user_process=1 AND session_id<>@@SPID",
	})
	testAgentActionView(t, d)
}

func testAgentActionView(t *testing.T, d *Driver) {
	ctx, db := t.Context(), d.DB()
	target, err := url.Parse(testDSN)
	if err != nil {
		t.Fatal("test address")
	}
	password, _ := target.User.Password()
	if _, err = db.ExecContext(ctx, `EXEC sp_addlinkedserver @server='action_loop', @srvproduct='', @provider='MSOLEDBSQL', @datasrc='localhost', @provstr='TrustServerCertificate=yes'`); err != nil {
		t.Fatalf("linked server: %T", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "EXEC sp_dropserver 'action_loop','droplogins'") }()
	if _, err = db.ExecContext(ctx, `EXEC sp_addlinkedsrvlogin 'action_loop','false',NULL,'sa',@p1`, password); err != nil {
		t.Fatalf("loopback login: %T", err)
	}
	if _, err = db.ExecContext(ctx, `CREATE VIEW action_numbers AS SELECT n FROM OPENQUERY(action_loop,'SELECT NEXT VALUE FOR master.dbo.action_seq AS n')`); err != nil {
		t.Fatalf("view setup: %T", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP VIEW action_numbers") }()
	q, err := d.ReadOnly()
	if err != nil {
		t.Fatal("agent action unavailable")
	}
	if _, err = q.QueryWithOptions(ctx, "SELECT n FROM action_numbers", cursor.ScanOptions{}); err != nil {
		t.Fatalf("view: %T", err)
	}
	var n int
	if err = db.QueryRowContext(ctx, "SELECT CAST(last_used_value AS int) FROM sys.sequences WHERE name='action_seq'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("expected sequence change through view: %T", err)
	}
}

func TestAgentActionSession(t *testing.T) {
	d := newConnectedDriver(t)
	ctx, db := t.Context(), d.DB()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "SET XACT_ABORT ON; CREATE TABLE #action_temp(n int); BEGIN TRANSACTION"); err != nil {
		t.Fatalf("session setup: %T", err)
	}
	q, err := d.ReadOnly()
	if err != nil {
		t.Fatal("agent action unavailable")
	}
	if _, err = q.QueryWithOptions(ctx, "SELECT 1/CASE WHEN @@TRANCOUNT=1 AND @@OPTIONS & 16384=0 AND OBJECT_ID('tempdb..#action_temp') IS NULL THEN 1 ELSE 0 END", cursor.ScanOptions{}); err != nil {
		t.Fatalf("inherited session state: %T", err)
	}
	var n int
	if err = db.QueryRowContext(ctx, "SELECT @@TRANCOUNT").Scan(&n); err != nil || n != 0 {
		t.Fatalf("open transaction: %T", err)
	}
}
