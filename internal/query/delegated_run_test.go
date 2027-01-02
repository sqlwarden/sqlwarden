package query

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution"
)

// blockingTarget is a target database whose connects and statements run the
// hooks that the test sets.
type blockingTarget struct {
	engine                    string
	mu                        sync.Mutex
	connects, closes, queries int
	cursorCloses              int
	moreRows, unconfirmed     bool
	config                    engine.ConnectionConfig
	limits                    cursor.ScanOptions
	onConnect, onQuery        func(ctx context.Context) error
	onClassify, onCursorClose func()
	onDriverClose             func()
	// lookups counts the catalog queries, and onLookup gets the number of its query.
	lookups  int
	onLookup func(ctx context.Context, n int) error
}

func (b *blockingTarget) lookUp(ctx context.Context) error {
	var n int
	b.count(&b.lookups, func() { n = b.lookups })
	if b.onLookup != nil {
		return b.onLookup(ctx, n)
	}
	return nil
}

func untilDone(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func (b *blockingTarget) count(n *int, record func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	*n++
	record()
}

type blockingDriver struct {
	engine.Driver
	target *blockingTarget
}

func (d *blockingDriver) Connect(ctx context.Context, cfg engine.ConnectionConfig) error {
	if d.target.onConnect != nil {
		if err := d.target.onConnect(ctx); err != nil {
			return err
		}
	}
	d.target.count(&d.target.connects, func() { d.target.config = cfg })
	return nil
}

func (d *blockingDriver) Close() error {
	d.target.count(&d.target.closes, func() {})
	if d.target.onDriverClose != nil {
		d.target.onDriverClose()
	}
	return nil
}

func (d *blockingDriver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	return ctx, func() bool { return !d.target.unconfirmed }
}

func (d *blockingDriver) ReadOnly() (engine.ReadOnlyQueries, error) { return d, nil }

func (*blockingDriver) QueryWithOptions(context.Context, string, cursor.ScanOptions, ...any) (*result.ResultSet, error) {
	panic("delegated action used buffered execution")
}

func (d *blockingDriver) StartQuery(context.Context, cursor.QueryRequest) (cursor.QueryCursor, error) {
	return &blockingCursor{target: d.target}, nil
}

func (d *blockingDriver) Classify(context.Context, classifier.Request) (classifier.Result, error) {
	if d.target.onClassify != nil {
		d.target.onClassify()
	}
	return classifier.Result{Kind: classifier.KindDQL, StatementCount: 1}, nil
}

var triggerRef = metadata.ObjectRef{Scope: mainScope, Kind: "trigger", Name: "audit"}

type blockingQuerier struct {
	metadata.Querier
	target *blockingTarget
}

func (*blockingDriver) Tree() metadata.Tree {
	list := func(ctx context.Context, q metadata.Querier, parents []metadata.ScopePath) (map[metadata.ScopePath][]metadata.Child, error) {
		err := q.(blockingQuerier).target.lookUp(ctx)
		return map[metadata.ScopePath][]metadata.Child{parents[0]: {{Kind: "database", Name: "main"}}}, err
	}
	return metadata.Tree{
		Root:  metadata.Node{Folders: []metadata.Folder{{Kind: "databases", Child: "database", List: list}}},
		Nodes: map[string]metadata.Node{"database": {Scope: true}},
	}
}

func (d *blockingDriver) Querier(context.Context, string) (metadata.Querier, error) {
	return blockingQuerier{target: d.target}, nil
}

func (d *blockingDriver) InspectObjects(ctx context.Context, refs []metadata.ObjectRef) ([]metadata.Object, error) {
	objects := make([]metadata.Object, 0, len(refs))
	for _, ref := range refs {
		objects = append(objects, metadata.Object{Ref: ref, Descriptors: []metadata.Descriptor{
			{Kind: "source", Source: &metadata.Source{Body: "source-marker"}}, {Kind: "fields", Title: "Trigger"},
		}})
	}
	return objects, d.target.lookUp(ctx)
}

type blockingCursor struct{ target *blockingTarget }

func (*blockingCursor) Columns() []result.Column { return nil }

func (c *blockingCursor) Fetch(ctx context.Context, opts cursor.ScanOptions) (*result.ResultSet, cursor.QueryCursorState, error) {
	c.target.count(&c.target.queries, func() { c.target.limits = opts })
	if c.target.onQuery != nil {
		if err := c.target.onQuery(ctx); err != nil {
			return nil, cursor.QueryCursorState{}, err
		}
	}
	return &result.ResultSet{RowsReturned: 1, Rows: []result.Row{{{Text: "row-marker"}}}}, cursor.QueryCursorState{Exhausted: !c.target.moreRows}, nil
}

func (c *blockingCursor) Close() error {
	c.target.count(&c.target.cursorCloses, func() {})
	if c.target.onCursorClose != nil {
		c.target.onCursorClose()
	}
	return nil
}

// uncancelableDriver has no cancel.StatementCanceler.
type uncancelableDriver struct {
	engine.Driver
	cursor.QueryCursorDriver
	engine.ReadOnlyDriver
	metadata.SchemaInspector
}

// currentTarget is what the engines of these tests connect to. The tests that use it
// do not run in parallel.
var currentTarget *blockingTarget

func init() {
	engine.Register(engine.Registration{
		ID: "unsupported", DisplayName: "Unsupported", Dialect: engine.DialectSQLite,
		New: func() engine.Driver { return struct{ engine.Driver }{&blockingDriver{target: currentTarget}} },
	})
	engine.Register(engine.Registration{
		ID: "blocking", DisplayName: "Blocking", Dialect: engine.DialectSQLite,
		New: func() engine.Driver { return &blockingDriver{target: currentTarget} },
	})
	engine.Register(engine.Registration{
		ID: "uncancelable", DisplayName: "Uncancelable", Dialect: engine.DialectSQLite,
		New: func() engine.Driver {
			d := &blockingDriver{target: currentTarget}
			return uncancelableDriver{d, d, d, d}
		},
	})
}

type blockingDirectory struct{ fakeDirectory }

func (blockingDirectory) GetConnection(ctx context.Context, id int64) (access.Connection, bool, error) {
	conn, ok, err := (fakeDirectory{}).GetConnection(ctx, id)
	conn.Driver = currentTarget.engine
	return conn, ok, err
}

type blockingCredentials struct{}

func (blockingCredentials) Resolve(context.Context, credentials.ConnectionRef) (credentials.Credentials, error) {
	if currentTarget.engine == "unsupported" {
		panic("resolved credentials for an unsupported action")
	}
	return credentials.Credentials{Driver: currentTarget.engine, DSN: "x"}, nil
}

type openPolicy struct{}

func (openPolicy) Check(context.Context, string, string) error { return nil }

type memoryGrants map[string]access.Grant

func (g memoryGrants) GetGrant(_ context.Context, id string) (access.Grant, bool, error) {
	grant, ok := g[id]
	return grant, ok, nil
}

// delegatedHarness runs delegated reads of dqlUser on a real runtime over a
// blockingTarget. Grants g and h are for the same connection.
type delegatedHarness struct {
	svc     *Service
	runtime *execution.LocalRuntime
	target  *blockingTarget
	grants  memoryGrants
	policy  *fakeSettings
	logs    *bytes.Buffer
}

// delegatedTest runs test on a fake clock, and then checks that every session was
// closed once and that no read is still registered.
func delegatedTest(t *testing.T, test func(t *testing.T, h *delegatedHarness)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		h := &delegatedHarness{target: &blockingTarget{engine: "blocking"}, grants: memoryGrants{}, logs: &bytes.Buffer{}}
		h.policy = &fakeSettings{policy: Policy{
			MaxRows: 200, MaxBytes: 1000, AgentMaxRows: 500, AgentMaxBytes: 10485760,
			AgentMaxDuration: time.Minute, AgentMaxActionsPerMinute: 30,
		}}
		h.policy.policy.AgentLimits = execution.AgentSessionLimits{PerGrant: 2, PerAccount: 4, PerConnection: 20}
		currentTarget = h.target
		for _, id := range []string{"g", "h"} {
			h.grants[id] = access.Grant{
				CreatedAt: time.Now().Add(-time.Hour), Policy: access.MCPPolicy{Enabled: true, MaxLifetimeDays: 366},
				ID: id, AccountID: dqlUser, Resource: "mcp", OrgID: testOrg, ConnectionIDs: []int64{testConn},
				Operations: []string{access.PermConnDQL}, ExpiresAt: time.Now().Add(2 * time.Hour),
			}
		}
		h.runtime = execution.NewLocal(execution.LocalConfig{Credentials: blockingCredentials{}, Policy: openPolicy{}, IdleTimeout: time.Hour, Logger: slog.New(slog.NewTextHandler(h.logs, nil))})
		defer h.runtime.Shutdown()
		h.svc = New(Deps{
			Settings: h.policy, Runtime: h.runtime, Analyzers: &fakeAnalyzers{}, SchemaStore: fakeSchemaStore{},
			Requirer: access.NewRequirer(blockingDirectory{}, fakePolicy{}, access.WithGrants(h.grants)),
		})
		test(t, h)
		synctest.Wait()
		if h.target.closes != h.target.connects {
			t.Errorf("connects = %d, closes = %d, want every session closed once", h.target.connects, h.target.closes)
		}
		h.svc.reads.Range(func(key, _ any) bool {
			t.Errorf("read %+v is still registered", key)
			return true
		})
		if n, err := h.runtime.RevokeOrgAccount(t.Context(), "1", "40"); n != 0 || err != nil {
			t.Errorf("sessions left = %d, %v", n, err)
		}
	})
}

func delegatedPrincipal(grant, credential string) access.Principal {
	p := principal(dqlUser)
	p.Credential = access.CredentialInfo{Kind: access.CredentialAPIKey, ID: credential, GrantID: grant, Resource: "mcp", ExpiresAt: time.Now().Add(time.Hour)}
	return p
}

func delegatedRead(requestID string) RunDelegatedReadInput {
	return RunDelegatedReadInput{RequestID: requestID, ConnectionID: testConn, SQL: "SELECT 1"}
}

type countedReadPolicy struct {
	fakePolicy
	reads int
}

func (p *countedReadPolicy) Can(ctx context.Context, accountID, orgID int64, owner, resource string, id int64, permission string) bool {
	if permission == access.PermConnDQL {
		p.reads++
	}
	return p.fakePolicy.Can(ctx, accountID, orgID, owner, resource, id, permission)
}

func TestAuthorizeDelegatedReadChecksAccountPermissionOnce(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		policy := &countedReadPolicy{}
		h.svc.deps.Requirer = access.NewRequirer(blockingDirectory{}, policy, access.WithGrants(h.grants))
		p := delegatedPrincipal("g", "token")
		if _, err := h.svc.AuthorizeDelegatedRead(t.Context(), p, AuthorizeDelegatedReadInput{
			Ref: access.ConnRef{ConnectionID: testConn}, SQL: "SELECT 1",
		}); err != nil {
			t.Fatal(err)
		}
		if policy.reads != 1 {
			t.Errorf("read permission checks = %d, want 1", policy.reads)
		}
	})
}

// start runs a read in the background and returns once it blocks or has ended.
func (h *delegatedHarness) start(ctx context.Context, p access.Principal, in RunDelegatedReadInput) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := h.svc.RunDelegatedRead(ctx, p, in)
		done <- err
	}()
	synctest.Wait()
	return done
}

func requireRunning(t *testing.T, what string, done <-chan error) {
	t.Helper()
	synctest.Wait()
	select {
	case err := <-done:
		t.Fatalf("%s: the read ended with %v", what, err)
	default:
	}
}

func requireEnded(t *testing.T, what string, done <-chan error, want error) {
	t.Helper()
	synctest.Wait()
	select {
	case err := <-done:
		if !errors.Is(err, want) {
			t.Fatalf("%s: error = %v, want %v", what, err, want)
		}
	default:
		t.Fatalf("%s: the read is still running", what)
	}
}

func TestAgentActionCountsWithoutAReadID(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		p := delegatedPrincipal("g", "cred")
		var events []audit.Event
		h.svc.deps.Audit = audit.WriterFunc(func(_ context.Context, e audit.Event) error {
			events = append(events, e)
			return nil
		})
		var refs []access.ConnRef
		action := agentAction{operation: "test:count", ref: access.ConnRef{ConnectionID: testConn}}
		action.authorize = func(_ context.Context, p access.Principal, ref access.ConnRef) (agentAuthorization, error) {
			refs = append(refs, ref)
			return agentAuthorization{
				Ref: connRef(), driver: h.target.engine, agentLimits: h.policy.policy.AgentLimits,
				AccountID: p.Subject.ID, CredentialID: p.Credential.ID, GrantID: p.Credential.GrantID,
				Deadline: h.grants[p.Credential.GrantID].ExpiresAt,
			}, nil
		}
		err := h.svc.runAgentAction(t.Context(), p, action, time.Now(), func(ctx context.Context, _ agentSession) (int, bool, error) {
			h.svc.CancelDelegatedRead(ctx, p, "")
			return 7, false, ctx.Err()
		})
		if err != nil || len(events) != 1 || events[0].Metadata["rows"] != "7" || events[0].Metadata["truncated"] != "false" {
			t.Fatalf("count-only action = %v, events = %+v", err, events)
		}
		if !reflect.DeepEqual(refs, []access.ConnRef{action.ref, connRef()}) {
			t.Errorf("authorization refs = %+v, want connection id then resolved connection", refs)
		}
	})
}

func TestAgentActionBeforeExecution(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		p := delegatedPrincipal("g", "cred")
		h.svc.deps.Logger = slog.New(slog.NewTextHandler(h.logs, nil))
		var events []audit.Event
		writer := audit.WriterFunc(func(_ context.Context, e audit.Event) error { events = append(events, e); return nil })
		h.svc.deps.Audit = writer
		h.svc.deps.Requirer = access.NewRequirer(blockingDirectory{}, fakePolicy{}, access.WithGrants(h.grants), access.WithDenialRecorder(audit.NewDenialRecorder(writer, nil)))
		h.target.onConnect = func(context.Context) error { return errors.New("connect-marker") }
		if _, err := h.svc.RunDelegatedRead(t.Context(), p, delegatedRead("1")); err == nil || len(events) != 0 {
			t.Fatalf("connect error = %v, events = %+v", err, events)
		}
		logs := h.logs.String()
		if strings.Contains(logs, "connect-marker") || !strings.Contains(logs, "code=connect_failed") ||
			!strings.Contains(logs, "credential_id=cred") || !strings.Contains(logs, "grant_id=g") || !strings.Contains(logs, "connection_id=30") {
			t.Errorf("connect log = %s", logs)
		}
		h.target.onConnect = func(context.Context) error { delete(h.grants, "g"); return nil }
		_, err := h.svc.RunDelegatedRead(t.Context(), p, delegatedRead("2"))
		if !errors.Is(err, ErrForbidden) || len(events) != 1 || events[0].Action != audit.ActionAccessDenied || events[0].Metadata["grant_id"] != "g" {
			t.Fatalf("second authorization = %v, events = %+v", err, events)
		}
	})
}

func TestAgentActionAudit(t *testing.T) {
	for _, kind := range []access.CredentialKind{access.CredentialAPIKey, access.CredentialOAuthToken} {
		for _, tc := range []struct {
			name, reason      string
			fail              error
			more, unconfirmed bool
		}{
			{"complete", "", nil, false, false},
			{"partial", "", nil, true, false},
			{"error", "failed", errors.New("target-marker"), false, false},
			{"write", "read_only_violation", execution.ErrReadOnlyViolation, false, false},
			{"cancel", "cancelled", context.Canceled, false, false},
			{"deadline", "timed_out", context.DeadlineExceeded, false, false},
			{"unknown cancel", "stop_unconfirmed", context.Canceled, false, true},
			{"unknown timeout", "stop_unconfirmed", context.DeadlineExceeded, false, true},
		} {
			t.Run(string(kind)+"/"+tc.name, func(t *testing.T) {
				delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
					p := delegatedPrincipal("g", "cred")
					p.Request.ClientIP = netip.MustParseAddr("192.0.2.1")
					if kind == access.CredentialOAuthToken {
						p.Credential.Kind, p.Credential.ClientID = kind, "client"
						g := h.grants["g"]
						g.ClientID = "client"
						h.grants["g"] = g
					}
					h.target.moreRows, h.target.unconfirmed = tc.more, tc.unconfirmed
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					in := delegatedRead("1")
					in.SQL = "SELECT 'sql-marker'"
					if tc.fail == context.DeadlineExceeded {
						h.policy.policy.AgentMaxDuration = time.Second
					}
					h.target.onQuery = func(ctx context.Context) error {
						if tc.fail == context.Canceled {
							cancel()
						}
						if tc.fail == context.DeadlineExceeded {
							return untilDone(ctx)
						}
						return tc.fail
					}
					checkAgentAction(ctx, t, h, p, in, tc.reason, tc.fail)
				})
			})
		}
	}
}

func checkAgentAction(ctx context.Context, t *testing.T, h *delegatedHarness, p access.Principal, in RunDelegatedReadInput, reason string, fail error) {
	h.svc.deps.Logger = slog.New(slog.NewTextHandler(h.logs, nil))
	var events []audit.Event
	h.svc.deps.Audit = audit.WriterFunc(func(ctx context.Context, e audit.Event) error {
		if ctx.Err() != nil || h.target.closes != 1 {
			t.Errorf("audit context = %v, closes = %d", ctx.Err(), h.target.closes)
		}
		events = append(events, e)
		return errors.New("writer-marker")
	})
	start := time.Now()
	rs, err := h.svc.RunDelegatedRead(ctx, p, in)
	if !errors.Is(err, fail) || (fail == nil && (rs == nil || rs.RowsReturned != 1)) || (fail != nil && rs != nil) {
		t.Fatalf("result = %v, error = %v", rs, err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want one agent action", len(events))
	}
	e := events[0]
	outcome, rows := audit.OutcomeSuccess, "1"
	if fail != nil {
		outcome, rows = audit.OutcomeFailure, "0"
	}
	metadata := map[string]string{
		"operation": "queries:read", "grant_id": "g", "workspace_id": "10", "driver": "blocking",
		"duration_ms": fmt.Sprint(time.Since(start).Milliseconds()),
		"rows":        rows, "truncated": fmt.Sprint(h.target.moreRows), "client_ip": "192.0.2.1",
	}
	if e.Action != "agent.action" || e.OrgID == nil || *e.OrgID != testOrg || e.Resource != "connection" || e.ResourceID != "30" ||
		e.Outcome != outcome || e.DecisionReason != reason ||
		!reflect.DeepEqual(e.Actor, audit.ActorFromPrincipal(p)) || !reflect.DeepEqual(e.Metadata, metadata) {
		t.Errorf("agent action = %+v", e)
	}
	if strings.Contains(fmt.Sprint(events, h.logs.String()), "-marker") || !strings.Contains(h.logs.String(), "agent action audit event failed") {
		t.Errorf("events = %+v, log = %s", events, h.logs)
	}
}

func TestUnsupportedActionDoesNotConnect(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.target.engine = "unsupported"
		_, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("request"))
		if !errors.Is(err, execution.ErrReadOnlyUnsupported) || h.target.connects != 0 {
			t.Fatalf("error = %v, connects = %d", err, h.target.connects)
		}
	})
}

func TestDelegatedReadLimits(t *testing.T) {
	for name, tc := range map[string]struct {
		rows         int
		bytes        int64
		wantRows     int
		wantBytes    int64
		wantConnects int
		want         error
	}{
		"grant above the workspace": {500, 5000, 200, 1000, 1, nil},
		"grant below the workspace": {50, 10, 50, 10, 1, ErrRowTooLarge},
		"grant at the workspace":    {200, 1000, 200, 1000, 1, nil},
		"stricter rows only":        {1, 5000, 1, 1000, 1, nil},
		"stricter bytes only":       {500, 1, 200, 1, 1, ErrRowTooLarge},
		"inherited":                 {0, 0, 200, 1000, 1, nil},
		"negative rows":             {-1, 0, 0, 0, 0, ErrForbidden},
		"negative bytes":            {0, -1, 0, 0, 0, ErrForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				grant := h.grants["g"]
				grant.MaxRows, grant.MaxBytes = tc.rows, tc.bytes
				h.grants["g"] = grant
				rs, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
				if !errors.Is(err, tc.want) || (rs == nil) != (tc.want != nil) || h.target.connects != tc.wantConnects {
					t.Fatalf("read = %+v, %v after %d connects", rs, err, h.target.connects)
				}
				scanRows := tc.wantRows
				if scanRows > 0 {
					scanRows++
				}
				if got := h.target.limits; got.MaxRows != scanRows || got.MaxBytes != tc.wantBytes {
					t.Errorf("statement limits = %+v, want %d rows and %d bytes", got, scanRows, tc.wantBytes)
				}
				if got := h.target.config; got.MaxResultRows != tc.wantRows || got.MaxResultBytes != tc.wantBytes {
					t.Errorf("connect limits = %d rows and %d bytes, want %d and %d", got.MaxResultRows, got.MaxResultBytes, tc.wantRows, tc.wantBytes)
				}
			})
		})
	}
}

func TestDelegatedReadEndsAtTheEarliestBound(t *testing.T) {
	const second = time.Second
	for name, tc := range map[string]struct{ server, credential, grantExpiry, maxDuration, connect, want time.Duration }{
		"grant duration":             {30 * second, time.Hour, time.Hour, 15 * second, 0, 15 * second},
		"after the token expiry":     {30 * second, 5 * second, time.Hour, 15 * second, 0, 15 * second},
		"grant expiry":               {30 * second, time.Hour, 4 * second, 15 * second, 0, 4 * second},
		"server deadline":            {2 * second, 5 * second, time.Hour, 15 * second, 0, 2 * second},
		"no grant duration":          {30 * second, time.Hour, time.Hour, 0, 0, 30 * second},
		"server deadline connecting": {5 * second, time.Hour, time.Hour, 0, 6 * second, 5 * second},
		"duration includes connect":  {30 * second, time.Hour, time.Hour, 8 * second, 6 * second, 8 * second},
		"token expiry connecting":    {30 * second, 3 * second, time.Hour, 0, 6 * second, 30 * second},
		"grant expiry connecting":    {30 * second, time.Hour, 3 * second, 0, 6 * second, 3 * second},
	} {
		t.Run(name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				h.target.onQuery = untilDone
				h.target.onConnect = func(ctx context.Context) error {
					select {
					case <-time.After(tc.connect):
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				grant := h.grants["g"]
				grant.ExpiresAt, grant.MaxDuration = time.Now().Add(tc.grantExpiry), tc.maxDuration
				h.grants["g"] = grant
				p := delegatedPrincipal("g", "c")
				p.Credential.ExpiresAt = time.Now().Add(tc.credential)
				start := time.Now()
				in := delegatedRead("1")
				h.policy.policy.AgentMaxDuration = tc.server
				_, err := h.svc.RunDelegatedRead(t.Context(), p, in)
				if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != tc.want {
					t.Fatalf("read ended with %v after %v, want the deadline after %v", err, time.Since(start), tc.want)
				}
			})
		})
	}
}

// A driver may return rows although its context is done.
func TestDelegatedReadDropsAResultAfterItsDeadline(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.target.onQuery = func(ctx context.Context) error { <-ctx.Done(); return nil }
		in := delegatedRead("1")
		h.policy.policy.AgentMaxDuration = time.Second
		if rs, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), in); rs != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("read = %+v, %v, want no result", rs, err)
		}
	})
}

func TestDelegatedReadOutlivesItsToken(t *testing.T) {
	for _, phase := range []string{"connect", "query"} {
		t.Run(phase, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				h.svc.deps.Logger = slog.New(slog.NewTextHandler(h.logs, nil))
				release := make(chan struct{})
				wait := func(ctx context.Context) error {
					select {
					case <-release:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				if phase == "connect" {
					h.target.onConnect = wait
				} else {
					h.target.onQuery = wait
				}
				old := delegatedPrincipal("g", "old")
				old.Credential.ExpiresAt = time.Now().Add(time.Second)
				var rs *result.ResultSet
				done := make(chan error, 1)
				go func() {
					var err error
					rs, err = h.svc.RunDelegatedRead(t.Context(), old, delegatedRead("1"))
					done <- err
				}()
				time.Sleep(2 * time.Second)
				requireRunning(t, "expired token", done)
				close(release)
				requireEnded(t, "expired token", done, nil)
				if rs == nil || rs.RowsReturned != 1 {
					t.Errorf("result = %+v, want the row", rs)
				}
				if !strings.Contains(h.logs.String(), "credential_id=old") {
					t.Errorf("the log does not name the token that started the read: %s", h.logs.String())
				}
			})
		})
	}
}

func TestDelegatedReadChecksTheGrantAgainAfterItsTokenExpired(t *testing.T) {
	for name, change := range map[string]func(*access.Grant){
		"revoked":             func(g *access.Grant) { now := time.Now(); g.RevokedAt = &now },
		"expired":             func(g *access.Grant) { g.ExpiresAt = time.Now() },
		"narrowed operations": func(g *access.Grant) { g.Operations = []string{access.PermConnRead} },
		"MCP disabled":        func(g *access.Grant) { g.Policy.Enabled = false },
		"lifetime reduced":    func(g *access.Grant) { g.CreatedAt = time.Now().Add(-24 * time.Hour); g.Policy.MaxLifetimeDays = 1 },
		"other connections":   func(g *access.Grant) { g.ConnectionIDs = []int64{testConn + 1} },
		"account lost access": nil,
	} {
		t.Run(name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				connect := make(chan struct{})
				h.target.onConnect = func(context.Context) error { <-connect; return nil }
				p := delegatedPrincipal("g", "c")
				p.Credential.ExpiresAt = time.Now().Add(time.Second)
				read := h.start(t.Context(), p, delegatedRead("1"))
				time.Sleep(2 * time.Second)
				if change == nil {
					h.svc.deps.Requirer = access.NewRequirer(fakeDirectory{}, nil, access.WithGrants(h.grants))
				} else {
					grant := h.grants["g"]
					change(&grant)
					h.grants["g"] = grant
				}
				close(connect)
				requireEnded(t, name, read, ErrForbidden)
				if h.target.connects != 1 || h.target.queries != 0 {
					t.Errorf("connects = %d, queries = %d, want a session without a statement", h.target.connects, h.target.queries)
				}
			})
		})
	}
}

func TestAgentActionIsRefusedAtTheSessionLimit(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.policy.policy.AgentMaxActionsPerMinute = 2
		h.policy.policy.AgentLimits.PerGrant = 1
		h.target.onQuery = untilDone
		ctx := t.Context()
		p := delegatedPrincipal("g", "private-credential")
		first := h.start(ctx, p, delegatedRead("running"))
		start := time.Now()
		_, err := h.svc.RunDelegatedRead(ctx, p, delegatedRead("busy"))
		if !errors.Is(err, execution.ErrAgentSessionLimit) || time.Since(start) != 0 {
			t.Fatalf("refusal: %v after %v, want it at once", err, time.Since(start))
		}
		logs := h.logs.String()
		if !strings.Contains(logs, "agent session limit reached") || strings.Contains(logs, "private-credential") || strings.Contains(logs, "SELECT 1") {
			t.Fatal("missing or unsafe refusal log")
		}
		var rate *AgentActionRateError
		if _, err := h.svc.RunDelegatedRead(ctx, p, delegatedRead("rate")); !errors.As(err, &rate) {
			t.Fatalf("busy actions did not count: %v", err)
		}
		h.svc.CancelDelegatedRead(ctx, p, "running")
		requireEnded(t, "running", first, context.Canceled)
		if h.target.connects != 1 {
			t.Fatal("refused action reached the target")
		}
	})
}

func TestRevokedGrantStopsTheReadsOfAllItsTokens(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.target.onQuery = untilDone
		old := delegatedPrincipal("g", "old")
		old.Credential.ExpiresAt = time.Now().Add(time.Second)
		first := h.start(t.Context(), old, delegatedRead("1"))
		second := h.start(t.Context(), delegatedPrincipal("g", "refreshed"), delegatedRead("2"))
		time.Sleep(2 * time.Second)
		requireRunning(t, "old token", first)
		if n, err := h.runtime.RevokeGrant(t.Context(), "g"); n != 2 || err != nil {
			t.Fatalf("RevokeGrant = %d, %v", n, err)
		}
		requireEnded(t, "old token", first, context.Canceled)
		requireEnded(t, "refreshed token", second, context.Canceled)
	})
}

func TestCancelDelegatedRead(t *testing.T) {
	for _, phase := range []string{"connect", "query"} {
		t.Run(phase, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				if phase == "connect" {
					h.target.onConnect = untilDone
				}
				h.target.onQuery = untilDone
				owner := delegatedPrincipal("g", "c")
				owner.Credential.ExpiresAt = time.Now().Add(time.Second)
				refreshed := delegatedPrincipal("g", "refreshed")
				h.svc.CancelDelegatedRead(t.Context(), owner, "1")
				read := h.start(t.Context(), owner, delegatedRead("1"))
				requireRunning(t, "cancel before the read started", read)

				client, account, session := refreshed, refreshed, refreshed
				client.Credential.ClientID = "other"
				account.Subject.ID = userA
				session.Credential.Kind = access.CredentialSession
				for name, p := range map[string]access.Principal{
					"other grant":  delegatedPrincipal("h", "c"),
					"other client": client, "other account": account, "browser": principal(dqlUser),
					"non-delegated credential": session,
				} {
					h.svc.CancelDelegatedRead(t.Context(), p, "1")
					requireRunning(t, name, read)
				}
				h.svc.CancelDelegatedRead(t.Context(), refreshed, "2")
				requireRunning(t, "other request", read)
				time.Sleep(time.Second)
				h.svc.CancelDelegatedRead(t.Context(), owner, "1")
				requireRunning(t, "expired token", read)

				h.svc.CancelDelegatedRead(t.Context(), refreshed, "1")
				h.svc.CancelDelegatedRead(t.Context(), refreshed, "1")
				requireEnded(t, "refreshed token", read, context.Canceled)
				h.svc.CancelDelegatedRead(t.Context(), refreshed, "1")
			})
		})
	}
}

func TestDelegatedReadRequestIDIsUniqueWhileItRuns(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.target.onQuery = untilDone
		first := h.start(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
		requireEnded(t, "same request", h.start(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1")), ErrDelegatedReadActive)
		requireEnded(t, "same request of a refreshed token", h.start(t.Context(), delegatedPrincipal("g", "refreshed"), delegatedRead("1")), ErrDelegatedReadActive)
		other := h.start(t.Context(), delegatedPrincipal("h", "c"), delegatedRead("1"))
		h.svc.CancelDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), "1")
		requireEnded(t, "first", first, context.Canceled)
		requireRunning(t, "other grant", other)
		h.target.onQuery = nil
		requireEnded(t, "request id used again", h.start(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1")), nil)
		h.svc.CancelDelegatedRead(t.Context(), delegatedPrincipal("h", "c"), "1")
		requireEnded(t, "other grant", other, context.Canceled)
	})
}

func TestDelegatedReadRacesARevocation(t *testing.T) {
	revoke := func(h *delegatedHarness) {
		grant, now := h.grants["g"], time.Now()
		grant.RevokedAt = &now
		h.grants["g"] = grant
	}
	for name, tc := range map[string]struct {
		connected bool
		sessions  bool
		want      error
	}{
		"stored while connecting":  {want: ErrForbidden},
		"applied while connecting": {sessions: true, want: execution.ErrOpenRevoked},
		"applied while reading":    {connected: true, sessions: true, want: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				connect := make(chan struct{})
				if tc.connected {
					close(connect)
				}
				h.target.onConnect = func(context.Context) error { <-connect; return nil }
				h.target.onQuery = untilDone
				read := h.start(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
				other := h.start(t.Context(), delegatedPrincipal("h", "c"), delegatedRead("1"))
				revoke(h)
				if tc.sessions {
					for range 2 {
						if _, err := h.runtime.RevokeGrant(t.Context(), "g"); err != nil {
							t.Fatal(err)
						}
					}
				}
				if !tc.connected {
					close(connect)
				}
				requireEnded(t, "revoked grant", read, tc.want)
				requireRunning(t, "other grant", other)
				wantQueries := 1
				if tc.connected {
					wantQueries = 2
				}
				if h.target.queries != wantQueries {
					t.Errorf("queries = %d, want %d", h.target.queries, wantQueries)
				}
				connects := h.target.connects
				requireEnded(t, "next read", h.start(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("2")), ErrForbidden)
				if h.target.connects != connects {
					t.Error("a revoked grant opened the target")
				}
				h.svc.CancelDelegatedRead(t.Context(), delegatedPrincipal("h", "c"), "1")
				requireEnded(t, "other grant", other, context.Canceled)
			})
		})
	}
}

func TestRevokedGrantStaysRevokedAfterARestart(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		grant, now := h.grants["g"], time.Now()
		grant.RevokedAt = &now
		h.grants["g"] = grant
		h.svc = New(h.svc.deps)
		requireEnded(t, "revoked grant", h.start(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1")), ErrForbidden)
		requireEnded(t, "other grant", h.start(t.Context(), delegatedPrincipal("h", "c"), delegatedRead("1")), nil)
		if h.target.connects != 1 {
			t.Errorf("connects = %d, want the other grant's only", h.target.connects)
		}
	})
}

func TestDelegatedReadEndsWithItsSession(t *testing.T) {
	broken := errors.New("broken")
	fail := func(context.Context) error { return broken }
	for name, tc := range map[string]struct {
		onConnect, onQuery func(context.Context) error
		want               error
		connects           int
	}{
		"success":        {nil, nil, nil, 1},
		"failed connect": {fail, nil, broken, 0},
		"failed query":   {nil, fail, broken, 1},
	} {
		t.Run(name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				h.target.onConnect, h.target.onQuery = tc.onConnect, tc.onQuery
				_, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
				if !errors.Is(err, tc.want) || h.target.connects != tc.connects {
					t.Fatalf("error = %v after %d connects, want %v after %d", err, h.target.connects, tc.want, tc.connects)
				}
			})
		})
	}
}

// A deadline on the context can come from a hint of the client, which may only
// shorten the read.
func TestAgentActionRequiresLimits(t *testing.T) {
	for name, unset := range map[string]func(*Policy){
		"duration":     func(p *Policy) { p.AgentMaxDuration = 0 },
		"rate":         func(p *Policy) { p.AgentMaxActionsPerMinute = 0 },
		"rows":         func(p *Policy) { p.AgentMaxRows = 0 },
		"bytes":        func(p *Policy) { p.AgentMaxBytes = 0 },
		"editor rows":  func(p *Policy) { p.MaxRows = 0 },
		"editor bytes": func(p *Policy) { p.MaxBytes = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				grant := h.grants["g"]
				grant.MaxDuration = time.Second
				h.grants["g"] = grant
				unset(&h.policy.policy)
				if _, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1")); err == nil || h.target.connects != 0 {
					t.Fatalf("error = %v after %d connects", err, h.target.connects)
				}
			})
		})
	}
	for _, d := range []time.Duration{0, -time.Second} {
		delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
			ctx, cancel := context.WithTimeout(t.Context(), d)
			defer cancel()
			if _, err := h.svc.RunDelegatedRead(ctx, delegatedPrincipal("g", "c"), delegatedRead("1")); !errors.Is(err, context.DeadlineExceeded) || h.target.connects != 0 {
				t.Fatalf("error = %v after %d connects", err, h.target.connects)
			}
		})
	}
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.target.onQuery = untilDone
		ctx, cancelRequest := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancelRequest()
		start := time.Now()
		if _, err := h.svc.RunDelegatedRead(ctx, delegatedPrincipal("g", "c"), delegatedRead("1")); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 3*time.Second {
			t.Fatalf("read ended with %v after %v, want the earlier deadline of the request", err, time.Since(start))
		}
	})
}

// The driver supports a statement cancel, but the target does not confirm it.
func TestDelegatedReadWhenTheTargetDoesNotConfirmACancel(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.target.unconfirmed = true
		h.target.onQuery = untilDone
		read := h.start(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
		h.svc.CancelDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), "1")
		requireEnded(t, "canceled read", read, execution.ErrStopUnconfirmed)
		if h.target.closes != 1 {
			t.Errorf("closes = %d, want the session closed", h.target.closes)
		}

		h.target.onQuery, h.target.moreRows = nil, true
		h.logs.Reset()
		result, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
		if result != nil || !errors.Is(err, execution.ErrStopUnconfirmed) {
			t.Errorf("read returned %v, %v; want an unconfirmed stop and no result", result, err)
		}
		if !strings.Contains(h.logs.String(), "stop_unconfirmed=true") {
			t.Errorf("an unconfirmed stop after a full page left no trace: %s", h.logs.String())
		}
	})
}

// pausedCloses is a real runtime that calls pause before it closes a cursor of
// grant g, which is after the first page was read.
type pausedCloses struct {
	*execution.LocalRuntime
	pause func()
}

func (r pausedCloses) CloseCursor(ctx context.Context, scope execution.Scope, id execution.SessionID, cursorID execution.CursorID) error {
	if scope.GrantID == "g" {
		r.pause()
	}
	return r.LocalRuntime.CloseCursor(ctx, scope, id, cursorID)
}

func TestAgentActionStopAtShutdown(t *testing.T) {
	for name, tc := range map[string]struct{ confirmed, midway bool }{
		"unconfirmed after shutdown":  {},
		"confirmed after shutdown":    {confirmed: true},
		"unconfirmed during shutdown": {midway: true},
		"confirmed during shutdown":   {confirmed: true, midway: true},
	} {
		t.Run(name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				h.target.moreRows, h.target.unconfirmed = true, !tc.confirmed
				var events []audit.Event
				h.svc.deps.Audit = audit.WriterFunc(func(_ context.Context, e audit.Event) error {
					events = append(events, e)
					return nil
				})
				shutdown := make(chan error, 1)
				gate := make(chan struct{})
				release := sync.OnceFunc(func() { close(gate) })
				defer release()
				if tc.midway {
					h.target.onDriverClose = func() { <-gate }
				}
				h.svc.deps.Runtime = pausedCloses{h.runtime, func() {
					go func() {
						h.runtime.Shutdown()
						shutdown <- nil
					}()
					if tc.midway {
						requireRunning(t, "shutdown", shutdown)
					} else {
						requireEnded(t, "shutdown", shutdown, nil)
					}
					if h.target.cursorCloses != 1 {
						t.Fatalf("cursor closes = %d, want one before the agent action checks the stop", h.target.cursorCloses)
					}
				}}
				rs, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
				release()
				if tc.midway {
					requireEnded(t, "shutdown", shutdown, nil)
				}
				if tc.confirmed {
					if err != nil || rs == nil || len(rs.Rows) != 1 {
						t.Errorf("agent action = %+v, %v, want one row", rs, err)
					}
					return
				}
				if rs != nil || !errors.Is(err, execution.ErrStopUnconfirmed) {
					t.Errorf("agent action = %+v, %v, want an unconfirmed stop and no rows", rs, err)
				}
				if len(events) != 1 || events[0].Action != "agent.action" || events[0].DecisionReason != "stop_unconfirmed" {
					t.Errorf("events = %+v, want one agent action with reason stop_unconfirmed", events)
				}
			})
		})
	}
}

type revokedReadCase struct {
	engine    string
	confirmed bool
	// expiresFirst lets the token expire while the read holds a partial result.
	expiresFirst bool
	// holdsCursor pauses the read after it looked up the open cursor.
	holdsCursor bool
	// midway lets the read return while the revocation is still closing the cursor.
	midway bool
}

// The revocation closes the cursor of a partial page before the read does.
func TestDelegatedReadWhenARevocationClosesItsCursorFirst(t *testing.T) {
	for name, tc := range map[string]revokedReadCase{
		"unconfirmed before the read closes":  {engine: "blocking"},
		"confirmed before the read closes":    {engine: "blocking", confirmed: true},
		"unconfirmed while the read closes":   {engine: "blocking", holdsCursor: true},
		"confirmed while the read closes":     {engine: "blocking", holdsCursor: true, confirmed: true},
		"unconfirmed after the token expires": {engine: "blocking", expiresFirst: true},
		"confirmed after the token expires":   {engine: "blocking", expiresFirst: true, confirmed: true},
		"driver without a cancel":             {engine: "uncancelable"},
		"driver without a cancel, midway":     {engine: "uncancelable", midway: true},
	} {
		t.Run(name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				h.target.engine, h.target.unconfirmed = tc.engine, !tc.confirmed
				editor := h.openEditor(t)
				readOther := make(chan struct{})
				releaseOther := sync.OnceFunc(func() { close(readOther) })
				defer releaseOther()
				h.target.onQuery = func(context.Context) error { <-readOther; return nil }
				other := h.start(t.Context(), delegatedPrincipal("h", "c"), delegatedRead("1"))
				h.target.onQuery, h.target.moreRows = nil, true

				testRevokedPartialRead(t, h, tc)

				requireEnded(t, "next read", h.start(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("2")), ErrForbidden)
				requireRunning(t, "other grant", other)
				h.target.moreRows = false
				releaseOther()
				requireEnded(t, "other grant", other, nil)
				if h.target.connects != 3 || h.target.cursorCloses != 2 {
					t.Errorf("connects = %d, cursor closes = %d, want 3 and one close for each read", h.target.connects, h.target.cursorCloses)
				}
				h.closeEditor(t, editor)
			})
		})
	}
}

func testRevokedPartialRead(t *testing.T, h *delegatedHarness, tc revokedReadCase) {
	t.Helper()
	closeRead, closeTarget := make(chan struct{}), make(chan struct{})
	releaseRead, releaseTarget := sync.OnceFunc(func() { close(closeRead) }), sync.OnceFunc(func() { close(closeTarget) })
	defer releaseTarget()
	defer releaseRead()
	pause := func() { <-closeRead }
	if tc.holdsCursor {
		h.target.onClassify, pause = pause, func() {}
	}
	if tc.midway {
		h.target.onCursorClose = func() { <-closeTarget }
	}
	h.svc.deps.Runtime = pausedCloses{h.runtime, pause}
	p := delegatedPrincipal("g", "c")
	if tc.expiresFirst {
		p.Credential.ExpiresAt = time.Now().Add(time.Second)
	}
	var rs *result.ResultSet
	var err error
	read := make(chan error, 1)
	go func() {
		rs, err = h.svc.RunDelegatedRead(t.Context(), p, delegatedRead("1"))
		read <- nil
	}()
	requireRunning(t, "read with a partial page", read)
	if tc.expiresFirst {
		time.Sleep(time.Until(p.Credential.ExpiresAt))
		requireRunning(t, "read after token expiry", read)
	}

	revoked := h.revoke(t)
	if tc.midway {
		requireRunning(t, "revocation", revoked)
	} else {
		requireEnded(t, "revocation", revoked, nil)
	}
	if h.target.queries != 2 || h.target.cursorCloses != 1 {
		t.Fatalf("pages = %d, cursor closes = %d, want both pages and the close of the revocation", h.target.queries, h.target.cursorCloses)
	}
	releaseRead()
	requireEnded(t, "read", read, nil)
	if tc.confirmed && (rs == nil || err != nil) {
		t.Errorf("read = %+v, %v, want the rows after a confirmed stop", rs, err)
	}
	if !tc.confirmed && (rs != nil || !errors.Is(err, execution.ErrStopUnconfirmed) || !errors.Is(err, context.Canceled)) {
		t.Errorf("read = %+v, %v, want an unconfirmed stop and no rows", rs, err)
	}
	if strings.Contains(h.logs.String(), "stop_unconfirmed=true") == tc.confirmed {
		t.Errorf("logs = %s, want a warning only for an unconfirmed stop", h.logs.String())
	}
	releaseTarget()
	if tc.midway {
		requireEnded(t, "revocation", revoked, nil)
	}
}

// revoke stores the revocation of grant g and starts to end its one session.
func (h *delegatedHarness) revoke(t *testing.T) <-chan error {
	t.Helper()
	grant, now := h.grants["g"], time.Now()
	grant.RevokedAt = &now
	h.grants["g"] = grant
	done := make(chan error, 1)
	go func() {
		n, err := h.runtime.RevokeGrant(t.Context(), "g")
		if n != 1 {
			t.Errorf("RevokeGrant ended %d sessions, want 1", n)
		}
		done <- err
	}()
	synctest.Wait()
	return done
}

func (h *delegatedHarness) openEditor(t *testing.T) execution.SessionInfo {
	t.Helper()
	editor, err := h.runtime.Open(t.Context(), execution.OpenRequest{Scope: scope(principal(dqlUser), access.ConnRef{OrgID: testOrg, WorkspaceID: testWorkspace, ConnectionID: testConn})})
	if err != nil {
		t.Fatal(err)
	}
	return editor
}

func (h *delegatedHarness) closeEditor(t *testing.T, editor execution.SessionInfo) {
	t.Helper()
	if _, err := h.runtime.Get(t.Context(), editor.Scope, editor.ID); err != nil {
		t.Errorf("editor session after the revocation: %v", err)
	}
	if err := h.runtime.Close(t.Context(), editor.Scope, editor.ID); err != nil {
		t.Error(err)
	}
}

func TestDelegatedReadReturnsOnePageAndNoCursor(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.target.moreRows = true
		rs, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
		if err != nil || rs.QueryCursorID != "" || rs.Exhausted == nil || *rs.Exhausted {
			t.Fatalf("read = %+v, %v, want an incomplete page without a cursor id", rs, err)
		}
		if h.target.queries != 1 || h.target.cursorCloses != 1 {
			t.Errorf("pages = %d, cursor closes = %d, want one each", h.target.queries, h.target.cursorCloses)
		}
	})
}

// The caller does not wait for a driver that ignores the end of its context, and
// learns that the target may still be working.
func TestDelegatedReadReportsAnUnconfirmedStop(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		release := make(chan struct{})
		h.target.engine = "uncancelable"
		h.target.onQuery = func(context.Context) error { <-release; return nil }
		read := h.start(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
		h.svc.CancelDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), "1")
		requireEnded(t, "canceled read", read, execution.ErrStopUnconfirmed)
		if h.target.closes != 0 {
			t.Error("the session closed while its statement was running")
		}
		revoking, giveUp := context.WithTimeout(t.Context(), time.Second)
		defer giveUp()
		if _, err := h.runtime.RevokeGrant(revoking, "g"); !errors.Is(err, execution.ErrStillClosing) {
			t.Errorf("RevokeGrant = %v, want ErrStillClosing", err)
		}
		close(release)
	})
}

func TestRefusedDelegatedReadDoesNotOpenTheTarget(t *testing.T) {
	canceled, cancelRequest := context.WithCancel(context.Background())
	cancelRequest()
	write, foreign := delegatedRead("1"), delegatedRead("1")
	write.SQL = "DELETE FROM t"
	foreign.ConnectionID = testConn + 1
	for name, tc := range map[string]struct {
		ctx              context.Context
		browser, expired bool
		in               RunDelegatedReadInput
		want             error
	}{
		"browser":               {context.Background(), true, false, delegatedRead("1"), ErrForbidden},
		"expired token":         {context.Background(), false, true, delegatedRead("1"), ErrForbidden},
		"write":                 {context.Background(), false, false, write, ErrForbidden},
		"unselected connection": {context.Background(), false, false, foreign, ErrForbidden},
		"canceled request":      {canceled, false, false, delegatedRead("1"), context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				p := delegatedPrincipal("g", "c")
				if tc.browser {
					p = principal(dqlUser)
				}
				if tc.expired {
					p.Credential.ExpiresAt = time.Now()
				}
				if _, err := h.svc.RunDelegatedRead(tc.ctx, p, tc.in); !errors.Is(err, tc.want) || h.target.connects != 0 {
					t.Fatalf("error = %v after %d connects, want %v and none", err, h.target.connects, tc.want)
				}
			})
		})
	}
}

type agentActionRatePolicy struct{ Policy }

func (p agentActionRatePolicy) ForWorkspace(_ context.Context, ws access.Workspace) (Policy, error) {
	if ws.OwnerType == "org" && ws.OwnerID == testOrg {
		p.AgentMaxActionsPerMinute = 3
	}
	return p.Policy, nil
}

func TestAgentActionRateDenials(t *testing.T) {
	for _, name := range []string{"delete", "revoked", "unselected", "unknown", "expired"} {
		t.Run(name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				h.svc.deps.Settings = agentActionRatePolicy{h.policy.policy}
				denials := 0
				writer := audit.WriterFunc(func(_ context.Context, e audit.Event) error {
					if e.Action != audit.ActionAccessDenied || e.Metadata["grant_id"] != "g" {
						t.Errorf("unexpected event: %+v", e)
					}
					denials++
					return nil
				})
				h.svc.deps.Audit = writer
				h.svc.deps.Requirer = access.NewRequirer(blockingDirectory{}, fakePolicy{}, access.WithGrants(h.grants), access.WithDenialRecorder(audit.NewDenialRecorder(writer, nil)))
				in := delegatedRead("1")
				g := h.grants["g"]
				limit := 3
				switch name {
				case "delete":
					in.SQL = "DELETE FROM orders"
				case "unselected":
					in.ConnectionID++
				case "revoked":
					now := time.Now()
					g.RevokedAt = &now
					h.grants["g"] = g
				case "expired":
					g.ExpiresAt = time.Now()
					h.grants["g"] = g
				case "unknown":
					delete(h.grants, "g")
					limit = 30
				}
				for i := range limit + 7 {
					_, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), in)
					var rate *AgentActionRateError
					if i < limit && !errors.Is(err, ErrForbidden) || i >= limit && (!errors.As(err, &rate) || rate.RetryAfter != time.Minute) {
						t.Fatalf("call %d: %v, denials %d", i+1, err, denials)
					}
					if denials != min(i+1, limit) || h.target.connects != 0 {
						t.Fatalf("call %d: denials %d, connects %d", i+1, denials, h.target.connects)
					}
				}
			})
		})
	}
}

func TestAgentActionRateLastPlace(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.svc.deps.Settings = agentActionRatePolicy{h.policy.policy}
		p := delegatedPrincipal("g", "c")
		run := func(id string) error {
			in := delegatedRead(id)
			in.ConnectionID++
			_, err := h.svc.RunDelegatedRead(t.Context(), p, in)
			return err
		}
		for range 2 {
			if err := run("1"); !errors.Is(err, ErrForbidden) {
				t.Fatal(err)
			}
		}
		done := make(chan error, 2)
		for _, id := range []string{"2", "3"} {
			go func() { done <- run(id) }()
		}
		a, b := <-done, <-done
		if errors.Is(b, ErrForbidden) {
			a, b = b, a
		}
		var rate *AgentActionRateError
		if !errors.Is(a, ErrForbidden) || !errors.As(b, &rate) {
			t.Fatalf("last place: %v, %v", a, b)
		}
	})
}

func TestAgentActionRateMixed(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.policy.policy.AgentMaxActionsPerMinute = 3
		h.policy.policy.AgentLimits.PerGrant = 1
		release := make(chan struct{})
		h.target.onQuery = func(context.Context) error { <-release; return nil }
		p := delegatedPrincipal("g", "c")
		first := h.start(t.Context(), p, delegatedRead("running"))
		in := delegatedRead("write")
		in.SQL = "DELETE FROM orders"
		requireEnded(t, "write", h.start(t.Context(), p, in), ErrForbidden)
		requireEnded(t, "busy", h.start(t.Context(), p, delegatedRead("busy")), execution.ErrAgentSessionLimit)
		close(release)
		requireEnded(t, "read", first, nil)
		var rate *AgentActionRateError
		if _, err := h.svc.RunDelegatedRead(t.Context(), p, delegatedRead("rate")); !errors.As(err, &rate) {
			t.Fatalf("agent action after three attempts: %v", err)
		}
	})
}

func TestAgentActionRate(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.policy.policy.AgentMaxActionsPerMinute = 2
		h.svc.deps.Logger = slog.New(slog.NewTextHandler(h.logs, nil))
		events := 0
		h.svc.deps.Audit = audit.WriterFunc(func(context.Context, audit.Event) error { events++; return nil })
		run := func(g, c string) error {
			_, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal(g, c), delegatedRead("1"))
			return err
		}
		if err := run("unknown", "a"); err == nil {
			t.Fatal("unknown grant admitted")
		}
		for _, g := range []string{"g", "g", "h"} {
			if err := run(g, "a"); err != nil {
				t.Fatal(err)
			}
		}
		var rate *AgentActionRateError
		if err := run("g", "refreshed"); !errors.As(err, &rate) || rate.RetryAfter != time.Minute || h.target.connects != 3 || events != 3 {
			t.Fatalf("rate refusal = %v, connects %d, events %d", err, h.target.connects, events)
		}
		if log := h.logs.String(); !strings.Contains(log, "agent action rate limit reached") || strings.Contains(log, "SELECT 1") {
			t.Fatal("missing or unsafe rate refusal log")
		}
		h.policy.policy.AgentMaxActionsPerMinute = 3
		if err := run("g", "b"); err != nil {
			t.Fatal(err)
		}
		h.policy.policy.AgentMaxActionsPerMinute = 1
		<-time.After(time.Minute - time.Nanosecond)
		if err := run("g", "c"); !errors.As(err, &rate) || rate.RetryAfter != time.Nanosecond {
			t.Fatalf("rate refusal = %v", err)
		}
		<-time.After(time.Nanosecond)
		if err := run("g", "c"); err != nil {
			t.Fatal(err)
		}
	})
}

type delayedActionPolicy struct{ Policy }

func (p delayedActionPolicy) ForWorkspace(context.Context, access.Workspace) (Policy, error) {
	<-time.After(time.Second)
	return p.Policy, nil
}

func TestAgentActionAuthorizationUsesTimeBudget(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		h.policy.policy.AgentMaxDuration = time.Second
		h.svc.deps.Settings = delayedActionPolicy{h.policy.policy}
		_, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
		if !errors.Is(err, context.DeadlineExceeded) || h.target.connects != 0 {
			t.Fatalf("authorization took the whole budget: %v after %d connects", err, h.target.connects)
		}
	})
}

func TestAgentActionTimeBoundary(t *testing.T) {
	for _, delta := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
		delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
			h.policy.policy.AgentMaxDuration = time.Second
			h.target.onQuery = func(ctx context.Context) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Second + delta):
					return nil
				}
			}
			start := time.Now()
			rs, err := h.svc.RunDelegatedRead(t.Context(), delegatedPrincipal("g", "c"), delegatedRead("1"))
			if delta < 0 {
				if err != nil || rs == nil {
					t.Fatalf("before deadline: %v", err)
				}
			} else if !errors.Is(err, context.DeadlineExceeded) || rs != nil || time.Since(start) != time.Second {
				t.Fatalf("at %v: %v after %v", delta, err, time.Since(start))
			}
		})
	}
}
