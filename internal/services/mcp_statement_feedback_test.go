package services

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/query"
)

func TestMCPStatementFeedback(t *testing.T) {
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newSQLiteFixture(t, newTestDeps(t))
			c := sessionClient(t, f, version)
			id := f.refs["x"].ConnectionID
			t.Run("diagnostic", func(t *testing.T) { checkStatementDiagnostic(t, c, id) })
			t.Run("batch diagnostic", func(t *testing.T) { checkBatchDiagnostic(t, c, f) })
			t.Run("semicolon", func(t *testing.T) { checkSessionLiteral(t, c, id) })
			t.Run("write advice", func(t *testing.T) {
				out := callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": "UPDATE edits SET id = 2 WHERE id = 1"}, true)
				if !strings.Contains(out, `"code":"read_required"`) || !strings.Contains(out, "apply_change") || !strings.Contains(out, "apply_changes") || strings.Contains(out, "SQL editor") {
					t.Fatalf("wrong write advice: %s", out)
				}
			})
		})
	}
}

func checkNativeColumnError(t *testing.T, c *sdk.ClientSession, id int64, expected string) {
	t.Helper()
	out := callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": "SELECT missing_feedback_column FROM edits"}, true)
	if !strings.Contains(out, `"code":"statement_error"`) || !strings.Contains(out, "missing_feedback_column") || !strings.Contains(out, expected) {
		t.Fatalf("missing target diagnostic: %s", out)
	}
}

func checkStatementDiagnostic(t *testing.T, c *sdk.ClientSession, id int64) {
	t.Helper()
	const invalid = "SELECT missing_feedback_column FROM edits"
	out := callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": invalid}, true)
	assertStatementDiagnostic(t, out)
	session := openFeedbackSession(t, c, id, "read_only")
	out = callRead(t, c, "execute_in_session", map[string]any{"session_id": session, "sql": invalid}, true)
	assertStatementDiagnostic(t, out)
	callRead(t, c, "execute_in_session", map[string]any{"session_id": session, "sql": "SELECT 'text; more text'"}, false)
	callRead(t, c, "close_session", map[string]any{"session_id": session}, false)
}

func checkBatchDiagnostic(t *testing.T, c *sdk.ClientSession, f *targetFixture) {
	t.Helper()
	out := callRead(t, c, "apply_batch", map[string]any{
		"connection_id": f.refs["x"].ConnectionID,
		"statements":    []string{"INSERT INTO edits VALUES (96)", "UPDATE edits SET missing_feedback_column = 97 WHERE id = 96"},
	}, true)
	assertStatementDiagnostic(t, out)
	if !strings.Contains(out, `"outcome":"rolled_back"`) || !strings.Contains(out, `"failed_statement":2`) || f.count(t, "SELECT count(*) FROM edits WHERE id = 96") != 0 {
		t.Fatalf("diagnostic did not preserve the rollback: %s", out)
	}
}

func assertStatementDiagnostic(t *testing.T, out string) {
	t.Helper()
	if !strings.Contains(out, `"code":"statement_error"`) || !strings.Contains(out, "no such column: missing_feedback_column") {
		t.Fatalf("missing target diagnostic: %s", out)
	}
}

func checkSessionLiteral(t *testing.T, c *sdk.ClientSession, id int64) {
	t.Helper()
	session := openFeedbackSession(t, c, id, "write_auto")
	execute := func(sql string, fail bool) string {
		return callRead(t, c, "execute_in_session", map[string]any{"session_id": session, "sql": sql}, fail)
	}
	execute("CREATE TABLE feedback_notes (id INT, note TEXT)", false)
	execute("INSERT INTO feedback_notes VALUES (1, 'old')", false)
	execute("UPDATE feedback_notes SET note = 'it''s a; b' WHERE id = 1;", false)
	refused := execute("SELECT 'a; b'; SELECT 'c'", true)
	if !strings.Contains(refused, `"code":"unsupported"`) {
		t.Fatalf("wrong response for multiple statements: %s", refused)
	}
	if out := execute("SELECT note FROM feedback_notes", false); !strings.Contains(out, "it's a; b") {
		t.Fatalf("literal did not round trip: %s", out)
	}
	callRead(t, c, "close_session", map[string]any{"session_id": session}, false)
}

func openFeedbackSession(t *testing.T, c *sdk.ClientSession, id int64, mode string) string {
	t.Helper()
	var status query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": id, "mode": mode}, false)), &status))
	return status.ID
}
