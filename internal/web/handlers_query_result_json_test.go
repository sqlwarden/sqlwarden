package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/assert"
)

func TestQueryPostgresFloatResults(t *testing.T) {
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)
	target, err := url.Parse("postgres://" + pgAdminDSN)
	if err != nil {
		t.Fatal(err)
	}
	password, _ := target.User.Password()
	create := send(t, newAuthRequest(t, http.MethodPost, orgEnvConnectionsURL(org.Slug, ws.ID, envID), map[string]any{
		"name": "Readings", "driver": "postgres",
		"params":  map[string]any{"host": target.Hostname(), "port": target.Port(), "database": strings.TrimPrefix(target.Path, "/"), "username": target.User.Username()},
		"secrets": map[string]any{"password": password},
	}, tok), app.routes())
	assert.Equal(t, create.StatusCode, http.StatusCreated)
	connURL := orgConnectionURL(org.Slug, ws.ID, strconv.FormatInt(int64(create.BodyFields["id"].(float64)), 10))
	sessionID := connectCharacterizationSession(t, app, connURL, tok)
	req := newAuthRequest(t, http.MethodPost, connURL+"/query", map[string]any{
		"sql": "SELECT 'NaN'::float8, 'Infinity'::float4, '-Infinity'::float8, 1.25::float4",
	}, tok)
	req.Header.Set("X-Warden-Session", sessionID)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	rows, err := json.Marshal(res.BodyFields["rows"])
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, string(rows), `[[{"text":"NaN","type":"text"},{"text":"Infinity","type":"text"},{"text":"-Infinity","type":"text"},{"float":1.25,"type":"float"}]]`)
}

var durationFieldPattern = regexp.MustCompile(`"duration_ms":\d+`)

// TestQueryResultWireJSON pins the complete execute and cursor response bodies,
// including field order, omitted fields, and null versus empty lists. Only the
// measured duration and the generated cursor id are normalized; whitespace is
// compacted.
func TestQueryResultWireJSON(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, uniqueEmail(t, "query-wire-json"), "Query Wire JSON", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/orgs/"+slug+"/workspaces", map[string]any{"name": "Wire JSON WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := int64(wsRes.BodyFields["id"].(float64))
	envID := defaultEnvironmentID(t, app, wsID)
	conn := insertStructuredConnection(t, app, wsID, &envID, "Wire JSON", "sqlite", map[string]any{"path": ":memory:"})
	connURL := orgConnectionURL(slug, wsID, strconv.FormatInt(conn.ID, 10))
	sessionID := connectCharacterizationSession(t, app, connURL, tok)

	post := func(path string, body map[string]any) testResponse {
		t.Helper()
		req := newAuthRequest(t, http.MethodPost, connURL+path, body, tok)
		req.Header.Set("X-Warden-Session", sessionID)
		res := send(t, req, app.routes())
		if res.StatusCode != http.StatusOK {
			t.Fatalf("POST %s status = %d: %s", path, res.StatusCode, res.BodyBytes)
		}
		return res
	}
	var got strings.Builder
	record := func(name string, res testResponse) {
		t.Helper()
		var compact bytes.Buffer
		if err := json.Compact(&compact, res.BodyBytes); err != nil {
			t.Fatal(err)
		}
		body := durationFieldPattern.ReplaceAllString(compact.String(), `"duration_ms":0`)
		if id, _ := res.BodyFields["query_cursor_id"].(string); id != "" {
			body = strings.ReplaceAll(body, id, "CURSOR")
		}
		got.WriteString(name + "\n" + body + "\n")
	}

	record("DDL", post("/query", map[string]any{"sql": "CREATE TABLE t (id INTEGER, name TEXT)"}))
	record("insert", post("/query", map[string]any{"sql": "INSERT INTO t VALUES (1, 'a'), (2, NULL), (3, 'c')"}))
	record("zero affected rows", post("/query", map[string]any{"sql": "UPDATE t SET id = id WHERE id = 99"}))

	record("infinities", post("/query", map[string]any{"sql": "SELECT 9e999 AS pos, -9e999 AS neg", "use_cursor": false}))

	const selectSQL = "SELECT id, name FROM t ORDER BY id"
	record("no rows", post("/query", map[string]any{"sql": "SELECT id FROM t WHERE id = 99", "use_cursor": false}))
	paged := post("/query", map[string]any{"sql": selectSQL, "page_size": 2})
	record("execute page", paged)
	record("execute last page", post("/query-cursors/"+paged.BodyFields["query_cursor_id"].(string)+"/fetch", map[string]any{"page_size": 2}))

	started := post("/query-cursors", map[string]any{"sql": selectSQL, "page_size": 2})
	record("cursor page", started)
	record("cursor last page", post("/query-cursors/"+started.BodyFields["query_cursor_id"].(string)+"/fetch", map[string]any{"page_size": 2}))
	record("cursor no rows", post("/query-cursors", map[string]any{"sql": "SELECT id FROM t WHERE id = 99"}))

	settingsRes := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{"query_max_result_rows": 2, "query_max_result_bytes": 1024}, tok), app.routes())
	assert.Equal(t, settingsRes.StatusCode, http.StatusOK)
	record("truncated by rows", post("/query", map[string]any{"sql": selectSQL, "use_cursor": false}))
	record("cursor truncated by bytes", post("/query-cursors", map[string]any{"sql": "SELECT hex(zeroblob(400)) AS v UNION ALL SELECT hex(zeroblob(401))"}))

	assertGoldenLines(t, "testdata/query_result_wire.golden", got.String())
}

func assertGoldenLines(t *testing.T, path, got string) {
	t.Helper()
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	gotLines, wantLines := strings.Split(got, "\n"), strings.Split(string(want), "\n")
	if len(gotLines) != len(wantLines) {
		t.Fatalf("recorded %d lines, golden has %d:\n%s", len(gotLines), len(wantLines), got)
	}
	for i := range gotLines {
		if gotLines[i] != wantLines[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, gotLines[i], wantLines[i])
		}
	}
}
