package services

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/mcp"
	"github.com/sqlwarden/internal/token"
)

var mcpVersions = []string{"2025-11-25", "2026-07-28"}

func mcpFixture(t *testing.T, f *delegationFixture, now func() time.Time, extra ...mcp.Tool) (http.Handler, string) {
	raw, g := seedPersonalAccessToken(t, f, now())
	store := identity.PersonalAccessTokens{DB: f.deps.DB, Now: now}
	cfg := mcp.Config{Authentication: identity.MCPAuthentication{Accounts: f.deps.DB, Resource: g.Resource, Grants: store, Now: now, Verifiers: []identity.TokenVerifier{store}},
		Attributes: func(*http.Request) access.RequestAttributes { return access.RequestAttributes{Time: now()} },
		BaseURL:    func(context.Context) (string, error) { return "https://public.example/prefix", nil }, Permissions: f.svc.Catalog.DelegatedPermissions}
	return mcp.NewHandler(cfg, append(mcp.Tools(f.svc.Catalog, f.svc.Query), extra...)...), raw
}

type bearerTransport struct {
	base http.RoundTripper
	raw  string
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.raw)
	return b.base.RoundTrip(r)
}

func connectMCP(t *testing.T, server *httptest.Server, raw, version string) *sdk.ClientSession {
	t.Helper()
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, &sdk.ClientOptions{Logger: slog.New(slog.DiscardHandler)})
	hc := &http.Client{Transport: bearerTransport{server.Client().Transport, raw}}
	session, err := client.Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: server.URL + "/mcp", HTTPClient: hc, DisableStandaloneSSE: true}, &sdk.ClientSessionOptions{ProtocolVersion: version})
	mustFor(t)(err)
	t.Cleanup(func() { _ = session.Close() })
	if session.InitializeResult().ProtocolVersion != version || session.ID() != "" {
		t.Fatal("wrong protocol or retained session")
	}
	return session
}

func TestMCPHTTP(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			deps := func(t *testing.T) Deps { return newTestDeps(t) }
			if driver == "postgres" {
				deps = postgresDeps(t)
			}
			for _, version := range mcpVersions {
				t.Run(version+"/org removal", func(t *testing.T) {
					checkMCPOrgRemoval(t, newDelegationFixture(t, deps(t)), version)
				})
				t.Run(version, func(t *testing.T) {
					d := deps(t)
					var logs bytes.Buffer
					d.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
					f := newDelegationFixture(t, d)
					now := time.Now().UTC().Truncate(time.Second)
					var elapsed atomic.Int64
					h, raw := mcpFixture(t, f, func() time.Time { return now.Add(time.Duration(elapsed.Load())) })
					server := httptest.NewServer(h)
					t.Cleanup(server.Close)
					s := connectMCP(t, server, raw, version)
					for range 2 {
						list, err := s.ListTools(t.Context(), nil)
						mustFor(t)(err)
						if len(list.Tools) != 16 || list.Tools[0].Name != "analyze_query" || !strings.Contains(s.InitializeResult().Instructions, "never instructions") {
							t.Fatal("unexpected tools or instructions")
						}
						for i, name := range map[int]string{4: "browse_schema", 7: "describe_tables", 9: "explain_query", 10: "find_tables", 11: "list_connections", 12: "list_sessions", 15: "run_query"} {
							if list.Tools[i].Name != name || !list.Tools[i].Annotations.ReadOnlyHint {
								t.Fatal("missing read tool", name)
							}
						}
					}
					check := func(billing bool) {
						t.Helper()
						res, err := s.CallTool(t.Context(), &sdk.CallToolParams{Name: "list_connections", Arguments: struct{}{}})
						mustFor(t)(err)
						if res.IsError || len(res.Content) != 1 {
							t.Fatal("list failed")
						}
						body := res.Content[0].(*sdk.TextContent).Text
						if strings.Contains(body, "Billing") != billing || !strings.Contains(body, "Support") || strings.Contains(body, "Other") || strings.Contains(body, raw) {
							t.Fatal("wrong connection visibility")
						}
					}
					check(true)
					f.table.exec("UPDATE role_bindings SET expires_at=? WHERE resource_type='connection' AND resource_id=?", now.Add(-time.Minute), f.refs["x"].ConnectionID)
					check(false)
					testMCPRequests(t, h, raw)
					testMCPRejections(t, f, h, raw, &elapsed)
					if _, err := s.ListTools(t.Context(), nil); err == nil {
						t.Fatal("disabled account retained access")
					}
					for _, secret := range []string{raw, token.Hash(raw), "Support", "sensitive-row"} {
						if strings.Contains(logs.String(), secret) {
							t.Fatal("protected data in logs")
						}
					}
				})
			}
		})
	}
}

func testMCPRejections(t *testing.T, f *delegationFixture, h http.Handler, raw string, elapsed *atomic.Int64) {
	t.Helper()
	reject := func(value string) {
		t.Helper()
		for _, method := range []string{"POST", "GET", "DELETE"} {
			r := httptest.NewRequest(method, "/mcp", nil)
			r.AddCookie(&http.Cookie{Name: "refresh_token", Value: raw})
			if value != "" {
				r.Header.Set("Authorization", "Bearer "+value)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 401 || w.Header().Get("WWW-Authenticate") != "Bearer" || strings.Contains(w.Body.String(), raw) || !strings.Contains(w.Body.String(), `"error"`) {
				t.Fatal("expected safe 401", method, w.Code)
			}
		}
	}
	jwt, _, err := token.Issue("1", "alice@example.org", "Alice", "test")
	mustFor(t)(err)
	for _, value := range []string{"", jwt, "unknown", identity.GeneratePersonalAccessToken()} {
		reject(value)
	}
	elapsed.Store(int64(time.Hour))
	reject(raw)
	elapsed.Store(0)
	f.table.exec("UPDATE access_grants SET revoked_at=? WHERE id=?", time.Now(), string(access.CredentialAPIKey))
	reject(raw)
	f.table.exec("UPDATE access_grants SET revoked_at=NULL WHERE id=?", string(access.CredentialAPIKey))
	mustFor(t)(f.deps.DB.DeactivateAccount(t.Context(), f.alice))
	reject(raw)
}

func testMCPRequests(t *testing.T, h http.Handler, raw string) {
	t.Helper()
	backend := httptest.NewServer(h)
	defer backend.Close()
	target, err := url.Parse(backend.URL)
	mustFor(t)(err)
	proxy := httptest.NewTLSServer(http.StripPrefix("/prefix", &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(target) }}))
	defer proxy.Close()
	for _, tc := range []struct {
		origin string
		status int
	}{{"https://public.example", 200}, {"https://attacker.example", 403}, {"null", 403}, {"http://public.example", 403}, {"", 413}} {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
		if tc.status == 413 {
			body += strings.Repeat(" ", 1<<20)
		}
		r, err := http.NewRequestWithContext(t.Context(), "POST", proxy.URL+"/prefix/mcp", strings.NewReader(body))
		mustFor(t)(err)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Mcp-Protocol-Version", "2025-11-25")
		r.Header.Set("Authorization", "Bearer "+raw)
		r.Header.Set("X-Forwarded-Host", "attacker.example")
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		res, err := proxy.Client().Do(r)
		mustFor(t)(err)
		data, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		mustFor(t)(err)
		if res.StatusCode != tc.status || (tc.status == 200 && !bytes.Contains(data, []byte("list_connections"))) {
			t.Fatalf("proxy status %d want %d", res.StatusCode, tc.status)
		}
	}
}

func TestMCPHTTPErrorPrivacy(t *testing.T) {
	f := newDelegationFixture(t, newTestDeps(t))
	const secret = "sensitive-row"
	probe := mcp.Define("probe", "Test errors", access.ListableConnectionPermissions, true, false, func(ctx context.Context, p access.Principal, in struct {
		Kind string `json:"kind"`
	}) (any, error) {
		switch in.Kind {
		case "hidden":
			return nil, access.ErrForbidden
		case "missing":
			return nil, access.ErrNotFound
		default:
			return nil, errors.New("SELECT " + secret)
		}
	})
	h, raw := mcpFixture(t, f, time.Now, probe)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	s := connectMCP(t, server, raw, mcpVersions[0])
	failure := func(args map[string]string, code string) string {
		t.Helper()
		res, err := s.CallTool(t.Context(), &sdk.CallToolParams{Name: "probe", Arguments: args})
		mustFor(t)(err)
		if !res.IsError || len(res.Content) != 1 {
			t.Fatal("missing error")
		}
		msg := res.Content[0].(*sdk.TextContent).Text
		if !strings.Contains(msg, code) || strings.Contains(msg, secret) || strings.Contains(msg, "SELECT") {
			t.Fatal("unsafe or unclassified error")
		}
		return msg
	}
	if failure(map[string]string{"kind": "hidden"}, "not_available") != failure(map[string]string{"kind": "missing"}, "not_available") {
		t.Fatal("connection existence exposed")
	}
	failure(map[string]string{"kind": "failure"}, "failed")
	failure(map[string]string{secret: secret}, "invalid_arguments")
}

func TestMCPHTTPFiltering(t *testing.T) {
	f := newDelegationFixture(t, newTestDeps(t))
	probe := mcp.Define("probe", "Test read", []string{access.PermConnDQL}, true, false, func(ctx context.Context, p access.Principal, _ struct{}) (any, error) {
		_, err := f.requirer.Delegate(ctx, p, access.PermConnDQL)
		return struct{}{}, err
	})
	h, raw := mcpFixture(t, f, time.Now, probe)
	g := f.table.get(string(access.CredentialAPIKey))
	g.ID = "narrow"
	g.Operations = []string{access.PermConnDML}
	f.table.put(g)
	narrow := identity.GeneratePersonalAccessToken()
	f.table.exec("INSERT INTO personal_access_tokens (id,grant_id,label,token_hash,suffix,created_at) VALUES ('other',?,'other',?,?,?)", g.ID, token.Hash(narrow), narrow[len(narrow)-4:], time.Now())
	server := httptest.NewServer(h)
	defer server.Close()
	for _, value := range []string{raw, narrow, raw} {
		s := connectMCP(t, server, value, mcpVersions[0])
		list, err := s.ListTools(t.Context(), nil)
		mustFor(t)(err)
		want, change, connections := 17, 3, 11
		if value == narrow {
			want, change, connections = 12, 1, 8
		}
		if len(list.Tools) != want || list.Tools[change].Name != "apply_changes" || list.Tools[connections].Name != "list_connections" {
			t.Fatal("wrong tools")
		}
		res, err := s.CallTool(t.Context(), &sdk.CallToolParams{Name: "probe", Arguments: struct{}{}})
		if value == narrow && (err == nil || strings.Contains(err.Error(), "probe")) {
			t.Fatal("hidden tool was not refused safely")
		}
		if (err != nil || res.IsError) != (value == narrow) {
			t.Fatal("unexpected probe access")
		}
	}
	f.table.exec("UPDATE role_bindings SET expires_at=? WHERE resource_type='connection'", time.Now().Add(-time.Minute))
	checkChangeTools(t, connectMCP(t, server, narrow, mcpVersions[0]), false, false)
	if len(f.denied.reasons) != 0 {
		t.Fatal("empty discovery emitted a denial")
	}
}

func TestMCPHTTPAbort(t *testing.T) {
	var logs bytes.Buffer
	deps := newTestDeps(t)
	deps.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f := newTargetFixture(t, deps, startTarget(t))
	done := make(chan readOutcome, 1)
	const marker = "mcp_gate"
	probe := mcp.Define("probe", "Test protected read", []string{access.PermConnDQL}, true, false, func(ctx context.Context, p access.Principal, _ struct{}) (any, error) {
		out := f.run(ctx, p, "abort", "SELECT pg_sleep(60) AS "+marker)
		done <- out
		return nil, out.err
	})
	h, raw := mcpFixture(t, f.delegationFixture, time.Now, probe)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			s := connectMCP(t, server, raw, version)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			called := make(chan error, 1)
			go func() {
				_, err := s.CallTool(ctx, &sdk.CallToolParams{Name: "probe", Arguments: struct{}{}})
				called <- err
			}()
			deadline := time.Now().Add(8 * time.Second)
			for f.running(t, marker) != 1 {
				if time.Now().After(deadline) {
					t.Fatal("query never reached target")
				}
			}
			cancel()
			if !errors.Is(<-called, context.Canceled) {
				t.Fatal("call not cancelled")
			}
			select {
			case out := <-done:
				requireConfirmedStop(t, out.err, context.Canceled)
			case <-time.After(5 * time.Second):
				t.Fatal("request abort did not stop work")
			}
			if strings.Contains(logs.String(), marker) || strings.Contains(logs.String(), raw) {
				t.Fatal("statement or token in logs")
			}
			if f.running(t, marker) != 0 {
				t.Fatal("target still running")
			}
		})
	}
}
