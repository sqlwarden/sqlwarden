package web

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/sqlwarden/internal/assert"
)

func setUpTransactionTestConnection(t *testing.T, emailPrefix string) (app *application, tok string, connURL string) {
	t.Helper()
	app = newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, emailPrefix+"@example.com", "Tx Test", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Tx WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "TxConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connURL = orgConnectionURL(slug, wsIDInt, connID)
	return app, tok, connURL
}

func TestSetTransactionMode_RequiresSessionHeader(t *testing.T) {
	t.Parallel()
	app, tok, connURL := setUpTransactionTestConnection(t, "tx-mode-missing-session")

	req := newAuthRequest(t, http.MethodPost, connURL+"/transaction/mode", map[string]any{"mode": "manual"}, tok)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusBadRequest)
}

func TestTransactionLifecycle_ModeCommitRollbackStatus(t *testing.T) {
	t.Parallel()
	app, tok, connURL := setUpTransactionTestConnection(t, "tx-lifecycle")

	connectRes := send(t, newAuthRequest(t, http.MethodPost, connURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	// Switch to manual commit mode.
	modeReq := newAuthRequest(t, http.MethodPost, connURL+"/transaction/mode", map[string]any{"mode": "manual"}, tok)
	modeReq.Header.Set("X-Warden-Session", sessionID)
	modeRes := send(t, modeReq, app.routes())
	assert.Equal(t, modeRes.StatusCode, http.StatusOK)
	assert.Equal(t, modeRes.BodyFields["mode"], any("manual"))

	// Run a statement to open a transaction.
	queryReq := newAuthRequest(t, http.MethodPost, connURL+"/query", map[string]any{"sql": "CREATE TABLE t (id INTEGER)"}, tok)
	queryReq.Header.Set("X-Warden-Session", sessionID)
	queryRes := send(t, queryReq, app.routes())
	assert.Equal(t, queryRes.StatusCode, http.StatusOK)
	txField, ok := queryRes.BodyFields["transaction"].(map[string]any)
	if !ok {
		t.Fatalf("expected transaction field on query response, got %v", queryRes.BodyFields)
	}
	assert.Equal(t, txField["open"], any(true))
	statements, ok := txField["statements"].([]any)
	if !ok || len(statements) != 1 || statements[0] != "CREATE TABLE t (id INTEGER)" {
		t.Fatalf("expected statements = [%q], got %v", "CREATE TABLE t (id INTEGER)", txField["statements"])
	}

	// Switching back to auto while open must 409.
	autoReq := newAuthRequest(t, http.MethodPost, connURL+"/transaction/mode", map[string]any{"mode": "auto"}, tok)
	autoReq.Header.Set("X-Warden-Session", sessionID)
	autoRes := send(t, autoReq, app.routes())
	assert.Equal(t, autoRes.StatusCode, http.StatusConflict)

	// Commit.
	commitReq := newAuthRequest(t, http.MethodPost, connURL+"/transaction/commit", nil, tok)
	commitReq.Header.Set("X-Warden-Session", sessionID)
	commitRes := send(t, commitReq, app.routes())
	assert.Equal(t, commitRes.StatusCode, http.StatusOK)
	assert.Equal(t, commitRes.BodyFields["open"], any(false))
	if statements, ok := commitRes.BodyFields["statements"].([]any); !ok || len(statements) != 0 {
		t.Fatalf("expected empty statements after commit, got %v", commitRes.BodyFields["statements"])
	}

	// Status reflects closed transaction.
	statusReq := newAuthRequest(t, http.MethodGet, connURL+"/transaction", nil, tok)
	statusReq.Header.Set("X-Warden-Session", sessionID)
	statusRes := send(t, statusReq, app.routes())
	assert.Equal(t, statusRes.StatusCode, http.StatusOK)
	assert.Equal(t, statusRes.BodyFields["open"], any(false))

	// No open transaction to roll back.
	rollbackReq := newAuthRequest(t, http.MethodPost, connURL+"/transaction/rollback", nil, tok)
	rollbackReq.Header.Set("X-Warden-Session", sessionID)
	rollbackRes := send(t, rollbackReq, app.routes())
	assert.Equal(t, rollbackRes.StatusCode, http.StatusConflict)
}

func TestSetTransactionMode_ValidatesMode(t *testing.T) {
	t.Parallel()
	app, tok, connURL := setUpTransactionTestConnection(t, "tx-mode-validate")

	connectRes := send(t, newAuthRequest(t, http.MethodPost, connURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	req := newAuthRequest(t, http.MethodPost, connURL+"/transaction/mode", map[string]any{"mode": "bogus"}, tok)
	req.Header.Set("X-Warden-Session", sessionID)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
}

// TestTransactionEndpoints_AfterSessionReaped exercises the connection-drop
// safety net end to end over HTTP: the database session backing an open manual
// transaction disappears (idle-reap, revocation by an administrator, or a
// dropped connection all funnel through Manager.Remove), and the client's next
// transaction call must fail cleanly rather than 5xx or resurrect stale
// state. Reconnecting afterward must start from a fresh, closed transaction
// rather than carrying over the old session's pending statements.
func TestTransactionEndpoints_AfterSessionReaped(t *testing.T) {
	t.Parallel()
	app, tok, connURL := setUpTransactionTestConnection(t, "tx-after-reap")

	connectRes := send(t, newAuthRequest(t, http.MethodPost, connURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	modeReq := newAuthRequest(t, http.MethodPost, connURL+"/transaction/mode", map[string]any{"mode": "manual"}, tok)
	modeReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, modeReq, app.routes()).StatusCode, http.StatusOK)

	queryReq := newAuthRequest(t, http.MethodPost, connURL+"/query", map[string]any{"sql": "CREATE TABLE t (id INTEGER)"}, tok)
	queryReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, queryReq, app.routes()).StatusCode, http.StatusOK)

	// Simulate the session going away out from under the client — the same
	// path idle-reap and connection-drop cleanup both take.
	testConnManager(t, app).Remove(sessionID)

	commitReq := newAuthRequest(t, http.MethodPost, connURL+"/transaction/commit", nil, tok)
	commitReq.Header.Set("X-Warden-Session", sessionID)
	commitRes := send(t, commitReq, app.routes())
	assert.Equal(t, commitRes.StatusCode, http.StatusGone)

	rollbackReq := newAuthRequest(t, http.MethodPost, connURL+"/transaction/rollback", nil, tok)
	rollbackReq.Header.Set("X-Warden-Session", sessionID)
	rollbackRes := send(t, rollbackReq, app.routes())
	assert.Equal(t, rollbackRes.StatusCode, http.StatusGone)

	// Reconnecting must not resurrect the old session's pending transaction.
	reconnectRes := send(t, newAuthRequest(t, http.MethodPost, connURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, reconnectRes.StatusCode, http.StatusOK)
	newSessionID := reconnectRes.BodyFields["session_id"].(string)
	if newSessionID == sessionID {
		t.Fatal("expected a fresh session id after the old one was reaped")
	}

	statusReq := newAuthRequest(t, http.MethodGet, connURL+"/transaction", nil, tok)
	statusReq.Header.Set("X-Warden-Session", newSessionID)
	statusRes := send(t, statusReq, app.routes())
	assert.Equal(t, statusRes.StatusCode, http.StatusOK)
	assert.Equal(t, statusRes.BodyFields["mode"], any("auto"))
	assert.Equal(t, statusRes.BodyFields["open"], any(false))
}

// TestTransactionEndpoints_RejectSessionFromDifferentConnection ensures a
// database session opened against one connection cannot be replayed against
// another connection's transaction endpoints, even for the same account — the
// X-Warden-Session header is client-supplied and must be checked against
// both the account and the connection in context, not just the account.
func TestTransactionEndpoints_RejectSessionFromDifferentConnection(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	_, tok, slug := registerAndLogin(t, app, "tx-cross-conn@example.com", "Tx Cross", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Tx WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createOne := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "ConnOne", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createOne.StatusCode, http.StatusCreated)
	connOneURL := orgConnectionURL(slug, wsIDInt, fmt.Sprintf("%v", createOne.BodyFields["id"]))

	createTwo := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "ConnTwo", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createTwo.StatusCode, http.StatusCreated)
	connTwoURL := orgConnectionURL(slug, wsIDInt, fmt.Sprintf("%v", createTwo.BodyFields["id"]))

	connectOne := send(t, newAuthRequest(t, http.MethodPost, connOneURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectOne.StatusCode, http.StatusOK)
	sessionOneID := connectOne.BodyFields["session_id"].(string)

	// Reuse connection one's session against connection two's transaction endpoint.
	statusReq := newAuthRequest(t, http.MethodGet, connTwoURL+"/transaction", nil, tok)
	statusReq.Header.Set("X-Warden-Session", sessionOneID)
	statusRes := send(t, statusReq, app.routes())
	assert.Equal(t, statusRes.StatusCode, http.StatusGone)

	commitReq := newAuthRequest(t, http.MethodPost, connTwoURL+"/transaction/commit", nil, tok)
	commitReq.Header.Set("X-Warden-Session", sessionOneID)
	commitRes := send(t, commitReq, app.routes())
	assert.Equal(t, commitRes.StatusCode, http.StatusGone)
}

func TestGetTransactionStatus_ExpiredSession(t *testing.T) {
	t.Parallel()
	app, tok, connURL := setUpTransactionTestConnection(t, "tx-status-expired")

	req := newAuthRequest(t, http.MethodGet, connURL+"/transaction", nil, tok)
	req.Header.Set("X-Warden-Session", "missing-session")
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusGone)
}

func TestStoppedCursorIsReported(t *testing.T) {
	t.Parallel()
	const manyRows = "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000000000) SELECT x FROM c"
	app, tok, connURL := setUpTransactionTestConnection(t, "tx-stopped-cursor")
	connectRes := send(t, newAuthRequest(t, http.MethodPost, connURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)
	call := func(method, path string, body map[string]any) testResponse {
		t.Helper()
		req := newAuthRequest(t, method, connURL+path, body, tok)
		req.Header.Set("X-Warden-Session", sessionID)
		return send(t, req, app.routes())
	}
	openCursor := func() string {
		t.Helper()
		res := call(http.MethodPost, "/query", map[string]any{"sql": manyRows, "page_size": 1})
		assert.Equal(t, res.StatusCode, http.StatusOK)
		return res.BodyFields["query_cursor_id"].(string)
	}
	assertStopped := func(status map[string]any, cursorID, by, message string) {
		t.Helper()
		stopped, _ := status["stopped_cursors"].([]any)
		if len(stopped) == 0 || fmt.Sprint(stopped[0]) != fmt.Sprint(map[string]any{"query_cursor_id": cursorID, "stopped_by": by}) {
			t.Fatalf("stopped_cursors = %v, want %s stopped by a %s first", stopped, cursorID, by)
		}
		res := call(http.MethodPost, "/query-cursors/"+cursorID+"/fetch", nil)
		assert.Equal(t, res.StatusCode, http.StatusGone)
		apiErr := res.BodyFields["error"].(map[string]any)
		assert.Equal(t, apiErr["code"], any(apiErrorQueryCursorUnavailable))
		assert.Equal(t, apiErr["message"], any(message))
		assert.Equal(t, fmt.Sprint(apiErr["details"]), fmt.Sprint(map[string]any{"stopped_by": by}))
	}

	assert.Equal(t, call(http.MethodPost, "/transaction/mode", map[string]any{"mode": "manual"}).StatusCode, http.StatusOK)
	first := openCursor()
	res := call(http.MethodPost, "/query", map[string]any{"sql": "CREATE TABLE t (id INTEGER)"})
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assertStopped(res.BodyFields["transaction"].(map[string]any), first, "statement", "Stopped because you ran another statement.")

	second := openCursor()
	res = call(http.MethodPost, "/transaction/commit", nil)
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assertStopped(res.BodyFields, second, "commit", "Stopped by the commit.")

	// The fetches above have told the user, so the status no longer lists them.
	if stopped, ok := call(http.MethodGet, "/transaction", nil).BodyFields["stopped_cursors"]; ok {
		t.Fatalf("stopped_cursors = %v, want none left", stopped)
	}
}

// SQLite rolls the whole transaction back when it stops a write.
func TestCancelledWriteReportsTheLostTransaction(t *testing.T) {
	t.Parallel()
	const slowWrite = "INSERT INTO t WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000000000) SELECT x FROM c WHERE x < 0"
	app, tok, connURL := setUpTransactionTestConnection(t, "tx-cancelled-write")
	connectRes := send(t, newAuthRequest(t, http.MethodPost, connURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)
	call := func(method, path string, body map[string]any) testResponse {
		req := newAuthRequest(t, method, connURL+path, body, tok)
		req.Header.Set("X-Warden-Session", sessionID)
		return send(t, req, app.routes())
	}
	assert.Equal(t, call(http.MethodPost, "/transaction/mode", map[string]any{"mode": "manual"}).StatusCode, http.StatusOK)
	assert.Equal(t, call(http.MethodPost, "/query", map[string]any{"sql": "CREATE TABLE t (id INTEGER)"}).StatusCode, http.StatusOK)

	done := make(chan testResponse, 1)
	go func() { done <- call(http.MethodPost, "/query", map[string]any{"sql": slowWrite}) }()
	var res testResponse
	for waiting := true; waiting; {
		select {
		case res = <-done:
			waiting = false
		case <-time.After(50 * time.Millisecond):
			assert.Equal(t, call(http.MethodPost, "/session/cancel", nil).StatusCode, http.StatusNoContent)
		}
	}
	assert.Equal(t, res.StatusCode, statusClientClosedRequest)
	apiErr := res.BodyFields["error"].(map[string]any)
	assert.Equal(t, apiErr["code"], any(apiErrorQueryCancelled))
	assert.Equal(t, fmt.Sprint(apiErr["details"]), fmt.Sprint(map[string]any{"transaction_rolled_back": true}))
	status := call(http.MethodGet, "/transaction", nil)
	assert.Equal(t, status.StatusCode, http.StatusOK)
	assert.Equal(t, status.BodyFields["open"], any(false))
	assert.Equal(t, status.BodyFields["mode"], any("manual"))
}
