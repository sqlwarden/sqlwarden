package services

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
	"github.com/testcontainers/testcontainers-go"
	tcmssql "github.com/testcontainers/testcontainers-go/modules/mssql"
)

type sqlServerBatchOutput struct {
	Code    string `json:"code"`
	Outcome string `json:"outcome"`
	Batch   struct {
		Results []struct {
			Type         string       `json:"type"`
			Rows         []result.Row `json:"rows"`
			RowsAffected *int64       `json:"rows_affected"`
		} `json:"results"`
		RowsReturned     int    `json:"rows_returned"`
		Truncated        bool   `json:"truncated"`
		TruncationReason string `json:"truncation_reason"`
	} `json:"batch"`
}

func TestMCPNativeSQLServer(t *testing.T) {
	target, err := tcmssql.Run(t.Context(), "mcr.microsoft.com/mssql/server:2022-latest", tcmssql.WithAcceptEULA(), tcmssql.WithPassword("Warden!Test123"), testcontainers.WithEnv(map[string]string{"MSSQL_MEMORY_LIMIT_MB": "2048"}))
	testcontainers.CleanupContainer(t, target)
	mustFor(t)(err)
	dsn, err := target.ConnectionString(t.Context())
	mustFor(t)(err)
	logs, err := os.CreateTemp(t.TempDir(), "application-*.log")
	mustFor(t)(err)
	t.Cleanup(func() { _ = logs.Close() })
	deps := newTestDeps(t)
	deps.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f := newActionFixture(t, deps, targetCredentials{"sqlserver", dsn}, "sqlserver")
	f.useDriver(t, "sqlserver")
	var version string
	mustFor(t)(f.admin.QueryRowContext(t.Context(), "SELECT CONVERT(varchar(30), SERVERPROPERTY('ProductVersion'))").Scan(&version))
	t.Logf("Target SQL Server %s", version)
	c := sessionClient(t, f, mcpVersions[0])
	if slices.Contains(toolNames(t, c), "execute_native") {
		t.Fatal("native tool listed without opt-in")
	}
	t.Run("managed manual", func(t *testing.T) { checkSQLServerManagedManual(t, f, c) })
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	if support, _ := listedSupport(t, c, f.refs["x"].ConnectionID); support.ExecuteNative != query.ToolConditional || support.OpenSession.Native != query.ToolConditional {
		t.Fatalf("native SQL Server support missing: %+v", support)
	}
	t.Run("authorization", func(t *testing.T) { checkSQLServerNativeAdmission(t, f, c) })
	t.Run("authorization after pin", func(t *testing.T) { checkSQLServerNativeRecheck(t, f) })
	t.Run("unchanged batch and disposal", func(t *testing.T) { checkSQLServerOneShot(t, f, c) })
	t.Run("order and counts", func(t *testing.T) { checkSQLServerNativeOrder(t, f, c) })
	t.Run("procedure results", func(t *testing.T) { checkSQLServerNativeProcedure(t, f, c) })
	t.Run("limits and late errors", func(t *testing.T) {
		checkSQLServerNativeLimits(t, f, c)
		trace, err := os.ReadFile(logs.Name())
		mustFor(t)(err)
		assertNativeBatchTelemetry(t, string(trace))
	})
	t.Run("persistent transactions", func(t *testing.T) { checkSQLServerNativeAffinity(t, f, c) })
	t.Run("persistent close", func(t *testing.T) { checkSQLServerNativeClose(t, f, c) })
	t.Run("cancellation", func(t *testing.T) { checkSQLServerNativeCancel(t, f) })
}

func sqlServerBatch(t *testing.T, c *sdk.ClientSession, args map[string]any) sqlServerBatchOutput {
	t.Helper()
	body := callRead(t, c, "execute_native", args, false)
	var out sqlServerBatchOutput
	mustFor(t)(json.Unmarshal([]byte(body), &out))
	if out.Outcome != "completed" {
		t.Fatalf("expected completed batch: %s", body)
	}
	return out
}

func checkSQLServerNativeAdmission(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	args := nativeOneShot(f, "INSERT INTO edits VALUES (71); INSERT INTO edits VALUES (72);")
	args["confirm_execute"] = false
	refuseCall(t, c, "execute_native", args, "confirmation_required")
	args["confirm_execute"] = true
	in := query.NativeInput{ConnectionID: f.refs["x"].ConnectionID, SQL: args["sql"].(string), ConfirmExecute: true}
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnDQL, access.PermConnDML, access.PermConnDDL)
	if _, err := f.svc.Query.ExecuteNative(t.Context(), p, in); !errors.Is(err, access.ErrForbidden) {
		t.Fatalf("combined permissions allowed native batch: %v", err)
	}
	setNativePolicy(t, f, settings.MCPChanges{ReadOnly: new(true)})
	defer setNativePolicy(t, f, settings.MCPChanges{ReadOnly: new(false)})
	p = f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	if _, err := f.svc.Query.ExecuteNative(t.Context(), p, in); !errors.Is(err, access.ErrForbidden) {
		t.Fatalf("read-only cap allowed native batch: %v", err)
	}
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id IN (71,72)") != 0 {
		t.Fatal("an unauthorized write reached the target")
	}
}

func checkSQLServerNativeRecheck(t *testing.T, f *targetFixture) {
	t.Helper()
	defer setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	d := f.deps
	r := &nativeOpeningGate{LocalRuntime: f.runtime, check: func() {
		f.table.exec("UPDATE organization_runtime_settings SET mcp_native_execution = FALSE WHERE org_id = ?", f.orgA)
	}}
	d.Runtime = r
	q := mcpGraph(t, d).newQuery()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	in := query.NativeInput{ConnectionID: f.refs["x"].ConnectionID, SQL: "INSERT INTO edits VALUES (73); INSERT INTO edits VALUES (74);", ConfirmExecute: true}
	if _, err := q.ExecuteNative(t.Context(), p, in); !errors.Is(err, access.ErrForbidden) || r.opens.Load() != 1 {
		t.Fatalf("native batch was not rechecked after pin: %v", err)
	}
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id IN (73,74)") != 0 {
		t.Fatal("batch ran after opt-out")
	}
}

func checkSQLServerOneShot(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	const text = " /* exact native batch */ dEcLaRe @v int = 21; INSERT INTO edits VALUES (@v);\nSeLeCt CONVERT(bigint, @@SPID), event_type, event_info FROM sys.dm_exec_input_buffer(@@SPID,NULL); "
	for range 2 {
		out := sqlServerBatch(t, c, nativeOneShot(f, text))
		row := out.Batch.Results[1].Rows[0]
		if row[1].Text != "Language Event" || row[2].Text != text {
			t.Fatalf("target did not receive the exact text as a language batch: %+v", row)
		}
		awaitSQLServerNativeSession(t, f, row[0].Integer)
	}
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=21") != 2 {
		t.Fatal("observer cannot see one-shot writes")
	}
	sqlServerBatch(t, c, nativeOneShot(f, "BEGIN TRAN; INSERT INTO edits VALUES (22);"))
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=22") != 0 {
		t.Fatal("completed one-shot batch committed its open transaction")
	}
	refuseCall(t, c, "execute_native", nativeOneShot(f, "SELECT 1;\nGO\nSELECT 2;"), "statement_error")
	refuseCall(t, c, "execute_native", nativeOneShot(f, "[fixture procedure]"), "native_unavailable")
}

func checkSQLServerNativeOrder(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	sql := "SET NOCOUNT OFF; INSERT INTO edits VALUES (31),(32); SELECT id FROM edits WHERE id=31; UPDATE edits SET id=33 WHERE id=-1; SET NOCOUNT ON; INSERT INTO edits VALUES (34); SELECT id FROM edits WHERE id=-1; SELECT id FROM edits WHERE id=34;"
	out := sqlServerBatch(t, c, nativeOneShot(f, sql))
	var tags []string
	for _, r := range out.Batch.Results {
		tags = append(tags, r.Type)
	}
	want := []string{"affected_count", "rows", "affected_count", "affected_count", "rows", "rows"}
	if !slices.Equal(tags, want) || out.Batch.RowsReturned != 2 {
		t.Fatalf("wrong result order or total: %v, %+v", tags, out)
	}
	for i, n := range map[int]int64{0: 2, 2: 1, 3: 0} {
		if got := out.Batch.Results[i].RowsAffected; got == nil || *got != n {
			t.Fatalf("wrong driver count at %d: %v (expected %d)", i, got, n)
		}
	}
	if len(out.Batch.Results[4].Rows) != 0 || out.Batch.Results[5].Rows[0][0].Integer != 34 {
		t.Fatalf("wrong rows: %+v", out)
	}
	noisy := "SELECT 1; " + strings.Repeat("PRINT 'fixture notice'; ", 40) + "SELECT 2;"
	sqlServerBatch(t, c, nativeOneShot(f, noisy))
}

func checkSQLServerNativeProcedure(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	const create = `CREATE PROCEDURE dbo.native_fixture AS BEGIN
	  SET NOCOUNT OFF;
	  SELECT CAST(1 AS int) AS first_result;
	  UPDATE edits SET id=-1 WHERE id=-1;
	  SET NOCOUNT ON;
	  SELECT CAST(2 AS int) AS second_result;
	END;`
	sqlServerBatch(t, c, nativeOneShot(f, create))
	out := sqlServerBatch(t, c, nativeOneShot(f, "EXEC dbo.native_fixture;"))
	var tags []string
	for _, r := range out.Batch.Results {
		tags = append(tags, r.Type)
	}
	if !slices.Equal(tags, []string{"rows", "affected_count", "affected_count", "rows"}) || out.Batch.RowsReturned != 2 || out.Batch.Results[2].RowsAffected == nil || *out.Batch.Results[2].RowsAffected != 0 {
		t.Fatalf("unexpected procedure output: %+v", out)
	}
	out = sqlServerBatch(t, c, nativeOneShot(f, "SET NOCOUNT ON; PRINT 'fixture notice';"))
	if out.Batch.Results == nil || len(out.Batch.Results) != 0 {
		t.Fatalf("expected an empty result array, got %+v", out)
	}
}

func checkSQLServerNativeLimits(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	checkSQLServerNativeError(t, f, c)
	defer f.table.exec("UPDATE access_grants SET max_rows=10,max_bytes=0")
	f.table.exec("UPDATE access_grants SET max_rows=1")
	out := sqlServerBatch(t, c, nativeOneShot(f, "SET NOCOUNT ON; SELECT 1; SELECT 2; INSERT INTO edits VALUES (42);"))
	if !out.Batch.Truncated || out.Batch.TruncationReason != "max_result_rows" || out.Batch.RowsReturned != 1 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=42") != 1 {
		t.Fatalf("row limit did not drain batch: %+v", out)
	}
	f.table.exec("UPDATE access_grants SET max_rows=10,max_bytes=512")
	checkSQLServerOversizeDiagnostic(t, f, c)
	args := nativeOneShot(f, "SET NOCOUNT ON; SELECT 1 AS small; SELECT REPLICATE('x', 3000); INSERT INTO edits VALUES (43);")
	body := callRead(t, c, "execute_native", args, false)
	mustFor(t)(json.Unmarshal([]byte(body), &out))
	if len(body) > 512 || !out.Batch.Truncated || out.Batch.TruncationReason != "max_result_bytes" || out.Batch.RowsReturned != 1 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=43") != 1 {
		t.Fatalf("byte limit did not drain batch: %s", body)
	}
	f.table.exec("UPDATE access_grants SET max_bytes=0")
	out = sqlServerBatch(t, c, nativeOneShot(f, strings.Repeat("UPDATE edits SET id=-1 WHERE id=-1; ", 140)+" INSERT INTO edits VALUES (44);"))
	if out.Batch.TruncationReason != "max_result_entries" || len(out.Batch.Results) != 128 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=44") != 1 {
		t.Fatalf("entry limit did not drain batch: %s (%d entries)", out.Batch.TruncationReason, len(out.Batch.Results))
	}
	f.table.exec("UPDATE access_grants SET max_bytes=200")
	refuseCall(t, c, "execute_native", nativeOneShot(f, "INSERT INTO edits VALUES (45);"), "result_too_large")
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=45") != 0 {
		t.Fatal("batch ran even though its empty response would not fit")
	}
}

func checkSQLServerNativeError(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	checkNativeMissingColumn(t, f, c)
	const diagnostic = "fixture_target_diagnostic"
	const rowValue = "fixture_row_value"
	args := nativeOneShot(f, "INSERT /* fixture_native_sql */ INTO edits VALUES (41); SELECT '"+rowValue+"' AS value; THROW 50001, '"+diagnostic+"', 1;")
	body := callRead(t, c, "execute_native", args, true)
	var out sqlServerBatchOutput
	mustFor(t)(json.Unmarshal([]byte(body), &out))
	if !strings.Contains(body, diagnostic) || !strings.Contains(body, rowValue) || out.Code != "statement_error" || out.Outcome != "failed" || out.Batch.RowsReturned != 1 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=41") != 1 {
		t.Fatalf("missing diagnostic, lost partial output or unexpected rollback: %s", body)
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	wire, err := json.Marshal(events)
	mustFor(t)(err)
	assertNativeBatchTelemetry(t, string(wire))
	if !strings.Contains(string(wire), "queries:execute_native") {
		t.Fatal("audit lacks the native action")
	}
}

func assertNativeBatchTelemetry(t *testing.T, output string) {
	t.Helper()
	for _, marker := range []string{"fixture_target_diagnostic", "fixture_row_value", "fixture_native_sql", "fixture_column_missing"} {
		if strings.Contains(output, marker) {
			t.Fatalf("application telemetry contains target data marker %q", marker)
		}
	}
}

func checkSQLServerOversizeDiagnostic(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	args := nativeOneShot(f, "SET NOCOUNT ON; SELECT 1 AS small; THROW 50001, 'fixture_over_budget"+strings.Repeat("<", 220)+"', 1;")
	body := callRead(t, c, "execute_native", args, true)
	var out sqlServerBatchOutput
	mustFor(t)(json.Unmarshal([]byte(body), &out))
	if len(body) > 512 || strings.Contains(body, "fixture_over_budget") || out.Code != "statement_error" || out.Outcome != "failed" || out.Batch.RowsReturned != 1 {
		t.Fatalf("oversized diagnostic escaped byte limit or displaced batch output: %s", body)
	}
}

func checkSQLServerNativeAffinity(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "native"}, false)), &opened))
	exec := func(q string) sqlServerBatchOutput {
		return sqlServerBatch(t, c, map[string]any{"session_id": opened.ID, "sql": q, "confirm_execute": true})
	}
	exec("BEGIN TRANSACTION; CREATE TABLE #native_affinity(id int); INSERT INTO edits VALUES (51);")
	identity := exec("SET NOCOUNT ON; SELECT CONVERT(bigint, @@SPID), CONVERT(bigint, @@TRANCOUNT) WHERE OBJECT_ID('tempdb..#native_affinity') IS NOT NULL;").Batch.Results[0].Rows[0]
	if identity[1].Integer != 1 || f.count(t, "SELECT COUNT(*) FROM edits WITH (READPAST) WHERE id=51") != 0 {
		t.Fatalf("agent transaction was not pending on the same session: %+v", identity)
	}
	callRead(t, c, "commit", map[string]any{"session_id": opened.ID}, true)
	exec("COMMIT")
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=51") != 1 {
		t.Fatal("native COMMIT not visible from observer")
	}
	exec("BEGIN TRANSACTION; INSERT INTO edits VALUES (52);")
	exec("ROLLBACK")
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=52") != 0 {
		t.Fatal("native ROLLBACK saved a pending change")
	}
	last := exec("SELECT CONVERT(bigint, @@SPID), CONVERT(bigint, @@TRANCOUNT);").Batch.Results[0].Rows[0]
	if last[0].Integer != identity[0].Integer || last[1].Integer != 0 {
		t.Fatalf("unexpected session or transaction state after COMMIT and ROLLBACK: %+v", last)
	}
	exec("BEGIN TRANSACTION; INSERT INTO edits VALUES (53);")
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(false)})
	defer setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	awaitSQLServerNativeSession(t, f, identity[0].Integer)
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=53") != 0 {
		t.Fatal("revocation saved a pending change")
	}
}

func checkSQLServerNativeClose(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "native"}, false)), &opened))
	const batch = "SET NOCOUNT ON; BEGIN TRANSACTION; INSERT INTO edits VALUES (54); SELECT CONVERT(bigint, @@SPID);"
	out := sqlServerBatch(t, c, map[string]any{"session_id": opened.ID, "sql": batch, "confirm_execute": true})
	spid := out.Batch.Results[0].Rows[0][0].Integer
	body := callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false)
	if !strings.Contains(body, `"outcome":"closed"`) || strings.Contains(body, `"open"`) || strings.Contains(body, "rollback") {
		t.Fatalf("native close made a transaction claim: %s", body)
	}
	awaitSQLServerNativeSession(t, f, spid)
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=54") != 0 {
		t.Fatal("closing the native session saved a pending change")
	}
}

func checkSQLServerNativeCancel(t *testing.T, f *targetFixture) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		const batch = "INSERT INTO edits VALUES (-@@SPID); WAITFOR DELAY '00:00:30'; INSERT INTO edits VALUES (62);"
		out, err := f.svc.Query.ExecuteNative(ctx, p, query.NativeInput{ConnectionID: f.refs["x"].ConnectionID, SQL: batch, ConfirmExecute: true})
		if out.Outcome != "unknown" {
			err = errors.New("interrupted batch did not return unknown outcome")
		}
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	var spid int
	for spid == 0 {
		spid = f.count(t, "SELECT COALESCE(-MIN(id),0) FROM edits WHERE id<0")
		if spid != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("observer did not see the first write in the batch")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	awaitNativeUnknown(t, done)
	awaitSQLServerNativeSession(t, f, int64(spid))
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=62") != 0 {
		t.Fatal("batch advanced past the cancelled wait")
	}
}

func awaitSQLServerNativeSession(t *testing.T, f *targetFixture, spid int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for f.count(t, "SELECT COUNT(*) FROM sys.dm_exec_sessions WHERE session_id=@p1", spid) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("target did not discard database session %d", spid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
