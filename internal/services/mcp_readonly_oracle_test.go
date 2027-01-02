//go:build integration

package services

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"testing"

	"github.com/sqlwarden/internal/query"
)

func TestMCPSessionsOracleReadOnly(t *testing.T) {
	dsn, endpoint := startMCPOracle(t)
	system, err := sql.Open("oracle", (&url.URL{Scheme: "oracle", User: url.UserPassword("sys", "warden_sys"), Host: endpoint, Path: "/FREEPDB1", RawQuery: url.Values{"DBA PRIVILEGE": {"SYSDBA"}}.Encode()}).String())
	mustFor(t)(err)
	t.Cleanup(func() { _ = system.Close() })
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newActionFixture(t, newTestDeps(t), targetCredentials{"oracle", dsn}, "oracle")
			f.useDriver(t, "oracle")
			c := sessionClient(t, f, version)
			id := f.refs["x"].ConnectionID
			support, _ := listedSupport(t, c, id)
			if support.OpenSession.ReadOnly != query.ToolConditional || support.OpenSession.WriteManual != query.ToolUnavailable {
				t.Fatalf("unexpected session modes: %+v", support.OpenSession)
			}
			open := map[string]any{"mode": "read_only", "connection_id": id}
			refuseCall(t, c, "open_session", open, "unsupported")
			_, err := system.ExecContext(t.Context(), "GRANT SELECT ON SYS.V_$LOCK TO warden")
			mustFor(t)(err)
			t.Cleanup(func() { _, _ = system.ExecContext(t.Context(), "REVOKE SELECT ON SYS.V_$LOCK FROM warden") })
			var session query.AgentStatus
			mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", open, false)), &session))
			args := map[string]any{"session_id": session.ID, "sql": `SELECT SYS_CONTEXT('USERENV','SID') FROM DUAL`}
			first := autoCommitRead(t, c, args)
			refuseCall(t, c, "execute_in_session", map[string]any{"session_id": session.ID, "sql": "INSERT INTO edits VALUES (1)"}, "not_available")
			if first != autoCommitRead(t, c, args) {
				t.Fatal("protected reads changed physical session")
			}
			if count := f.count(t, "SELECT COUNT(*) FROM edits"); count != 0 {
				t.Fatalf("refused write reached target: %d", count)
			}
			_, err = system.ExecContext(t.Context(), "REVOKE SELECT ON SYS.V_$LOCK FROM warden")
			mustFor(t)(err)
			refuseCall(t, c, "execute_in_session", args, "unknown")
			refuseCall(t, c, "execute_in_session", args, "not_available")
		})
	}
}
