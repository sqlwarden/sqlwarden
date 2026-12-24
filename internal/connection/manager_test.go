package connection

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
)

// mockDriver is a test double for engine.Driver that tracks calls.
type mockDriver struct {
	mu     sync.Mutex
	closed bool
	pings  int
	querys int
	execs  int
}

func (d *mockDriver) Connect(ctx context.Context, cfg engine.ConnectionConfig) error { return nil }
func (d *mockDriver) Ping(ctx context.Context) error {
	d.mu.Lock()
	d.pings++
	d.mu.Unlock()
	return nil
}
func (d *mockDriver) Close() error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	return nil
}
func (d *mockDriver) Query(ctx context.Context, sql string, args ...any) (*result.ResultSet, error) {
	d.mu.Lock()
	d.querys++
	d.mu.Unlock()
	return &result.ResultSet{}, nil
}
func (d *mockDriver) Execute(ctx context.Context, sql string, args ...any) (*result.ResultSet, error) {
	d.mu.Lock()
	d.execs++
	d.mu.Unlock()
	return &result.ResultSet{}, nil
}
func (d *mockDriver) Dialect() engine.Dialect { return engine.DialectSQLite }

// TestReuse verifies that calling GetOrCreate twice for the same account+conn returns the same session.
func TestReuse(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()

	calls := 0
	open := func() (engine.Driver, func(), error) {
		calls++
		d := &mockDriver{}
		return d, nil, nil
	}

	sess1, created1, err := m.GetOrCreate("alice", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !created1 {
		t.Fatal("expected created=true on first call")
	}

	sess2, created2, err := m.GetOrCreate("alice", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if created2 {
		t.Fatal("expected created=false on second call")
	}

	if sess1.ID != sess2.ID {
		t.Fatalf("expected same session ID, got %s and %s", sess1.ID, sess2.ID)
	}

	if calls != 1 {
		t.Fatalf("expected open() called once, got %d", calls)
	}
}

// TestIsolation verifies that different accounts get different sessions for the same connID.
func TestIsolation(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()

	open := func() (engine.Driver, func(), error) {
		return &mockDriver{}, nil, nil
	}

	sessAlice, _, err := m.GetOrCreate("alice", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	sessBob, _, err := m.GetOrCreate("bob", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if sessAlice.ID == sessBob.ID {
		t.Fatal("expected different sessions for different accounts")
	}
}

// TestGetByID verifies that Get returns the correct session by ID.
func TestGetByID(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()

	open := func() (engine.Driver, func(), error) {
		return &mockDriver{}, nil, nil
	}

	sess, _, err := m.GetOrCreate("alice", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, ok := m.Get(sess.ID)
	if !ok {
		t.Fatal("expected to find session by ID")
	}
	if got.ID != sess.ID {
		t.Fatalf("expected session ID %s, got %s", sess.ID, got.ID)
	}
}

// TestGetUnknown verifies that Get returns (nil, false) for an unknown session ID.
func TestGetUnknown(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()

	got, ok := m.Get("nonexistent")
	if ok {
		t.Fatal("expected ok=false for unknown session")
	}
	if got != nil {
		t.Fatal("expected nil for unknown session")
	}
}

// TestReapIdle verifies that sessions exceeding the idle timeout are reaped.
func TestReapIdle(t *testing.T) {
	m := New(100 * time.Millisecond)
	defer m.Close()

	md := &mockDriver{}
	open := func() (engine.Driver, func(), error) {
		return md, nil, nil
	}

	sess, _, err := m.GetOrCreate("alice", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Wait for idle timeout to expire.
	time.Sleep(200 * time.Millisecond)

	// Trigger reap manually.
	m.reapIdle()

	// Driver should be closed.
	md.mu.Lock()
	closed := md.closed
	md.mu.Unlock()
	if !closed {
		t.Fatal("expected driver to be closed after reap")
	}

	// Session should no longer be findable.
	_, ok := m.Get(sess.ID)
	if ok {
		t.Fatal("expected session to be gone after reap")
	}
}

// TestClose verifies that Close closes all sessions.
func TestClose(t *testing.T) {
	m := New(5 * time.Minute)

	md := &mockDriver{}
	open := func() (engine.Driver, func(), error) {
		return md, nil, nil
	}

	sess, _, err := m.GetOrCreate("alice", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	m.Close()

	// Driver should be closed.
	md.mu.Lock()
	closed := md.closed
	md.mu.Unlock()
	if !closed {
		t.Fatal("expected driver to be closed after manager Close")
	}

	// Session should no longer be findable.
	_, ok := m.Get(sess.ID)
	if ok {
		t.Fatal("expected session to be gone after Close")
	}
}

// TestRemove verifies that Remove closes the driver and removes the session.
func TestRemove(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()

	md := &mockDriver{}
	open := func() (engine.Driver, func(), error) {
		return md, nil, nil
	}

	sess, _, err := m.GetOrCreate("alice", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	m.Remove(sess.ID)

	// Driver should be closed.
	md.mu.Lock()
	closed := md.closed
	md.mu.Unlock()
	if !closed {
		t.Fatal("expected driver to be closed after Remove")
	}

	// Session should no longer be findable.
	_, ok := m.Get(sess.ID)
	if ok {
		t.Fatal("expected session to be gone after Remove")
	}
}

func TestCountAndRemoveForConnection(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()

	open := func() (engine.Driver, func(), error) {
		return &mockDriver{}, nil, nil
	}

	sessAlice, _, err := m.GetOrCreate("alice", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	sessBob, _, err := m.GetOrCreate("bob", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_, _, err = m.GetOrCreate("charlie", "conn2", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := m.CountForConnection("conn1"); got != 2 {
		t.Fatalf("expected 2 conn1 sessions, got %d", got)
	}
	if got := m.CountForConnection("conn2"); got != 1 {
		t.Fatalf("expected 1 conn2 session, got %d", got)
	}

	removed, err := m.RemoveForConnection(context.Background(), "conn1")
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("expected 2 removed sessions, got %d", removed)
	}
	if got := m.CountForConnection("conn1"); got != 0 {
		t.Fatalf("expected 0 conn1 sessions after removal, got %d", got)
	}

	if _, ok := m.Get(sessAlice.ID); ok {
		t.Fatal("expected alice conn1 session to be removed")
	}
	if _, ok := m.Get(sessBob.ID); ok {
		t.Fatal("expected bob conn1 session to be removed")
	}
	if got := m.CountForConnection("conn2"); got != 1 {
		t.Fatalf("expected conn2 session to remain, got %d", got)
	}
}

func TestSessionQueryAndExecuteUpdateLastUsed(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()

	md := &mockDriver{}
	open := func() (engine.Driver, func(), error) {
		return md, nil, nil
	}

	sess, _, err := m.GetOrCreate("alice", "conn1", open)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	before := sess.lastUsedAt()
	if _, err := sess.Query(context.Background(), "SELECT 1"); err != nil {
		t.Fatalf("query: %v", err)
	}
	if _, err := sess.Execute(context.Background(), "UPDATE t SET a = 1"); err != nil {
		t.Fatalf("execute: %v", err)
	}

	md.mu.Lock()
	querys := md.querys
	execs := md.execs
	md.mu.Unlock()
	if querys != 1 {
		t.Fatalf("expected 1 query call, got %d", querys)
	}
	if execs != 1 {
		t.Fatalf("expected 1 execute call, got %d", execs)
	}
	if !sess.lastUsedAt().After(before) {
		t.Fatal("expected lastUsed to be updated by query/execute")
	}
}

func TestStartQueryCursorRequiresSupportingDriver(t *testing.T) {
	sess := &Session{Conn: &mockDriver{}}
	_, _, err := sess.StartQueryCursor(context.Background(), "SELECT 1", cursor.ScanOptions{MaxRows: 1})
	if err != ErrQueryCursorsUnsupported {
		t.Fatalf("StartQueryCursor err = %v, want ErrQueryCursorsUnsupported", err)
	}
}

func TestSessionTracksMultipleQueryCursors(t *testing.T) {
	md := &mockCursorDriver{}
	sess := &Session{Conn: md}

	first, _, err := sess.StartQueryCursor(context.Background(), "SELECT 1", cursor.ScanOptions{MaxRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := sess.StartQueryCursor(context.Background(), "SELECT 2", cursor.ScanOptions{MaxRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatal("expected distinct cursor IDs")
	}
	if len(sess.cursors) != 2 {
		t.Fatalf("tracked cursors = %d, want 2", len(sess.cursors))
	}

	if _, _, err = first.Fetch(context.Background(), cursor.ScanOptions{MaxRows: 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = second.Fetch(context.Background(), cursor.ScanOptions{MaxRows: 1}); err != nil {
		t.Fatal(err)
	}
}

func TestCloseCursorRemovesAndClosesCursor(t *testing.T) {
	md := &mockCursorDriver{}
	sess := &Session{Conn: md}

	handle, _, err := sess.StartQueryCursor(context.Background(), "SELECT 1", cursor.ScanOptions{MaxRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err = sess.CloseCursor(handle.ID); err != nil {
		t.Fatal(err)
	}
	if len(sess.cursors) != 0 {
		t.Fatalf("tracked cursors = %d, want 0", len(sess.cursors))
	}
	if !md.cursors[0].closed {
		t.Fatal("expected cursor to be closed")
	}
}

func TestRemoveClosesActiveCursorsBeforeDriver(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()

	md := &mockCursorDriver{}
	sess, _, err := m.GetOrCreate("alice", "conn1", func() (engine.Driver, func(), error) {
		return md, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = sess.StartQueryCursor(context.Background(), "SELECT 1", cursor.ScanOptions{MaxRows: 1}); err != nil {
		t.Fatal(err)
	}

	m.Remove(sess.ID)

	if !md.cursors[0].closed {
		t.Fatal("expected active cursor to be closed")
	}
	if !md.closed {
		t.Fatal("expected driver to be closed")
	}
}

func TestConnectionEmptyHookRunsOnlyAfterLastSession(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()
	var notified []string
	m.SetOnConnectionEmpty(func(connectionID string) { notified = append(notified, connectionID) })
	first, _, err := m.GetOrCreate("alice", "conn1", func() (engine.Driver, func(), error) {
		return &mockDriver{}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := m.GetOrCreate("bob", "conn1", func() (engine.Driver, func(), error) {
		return &mockDriver{}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m.Remove(first.ID)
	if len(notified) != 0 {
		t.Fatalf("hook ran while another session remained: %v", notified)
	}
	m.Remove(second.ID)
	if len(notified) != 1 || notified[0] != "conn1" {
		t.Fatalf("hook notifications = %v", notified)
	}
}

func TestSessionCloseRunsTeardown(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()

	var teardownCalls int
	_, created, err := m.GetOrCreate("acct", "conn", func() (engine.Driver, func(), error) {
		return &mockDriver{}, func() { teardownCalls++ }, nil
	})
	if err != nil || !created {
		t.Fatalf("GetOrCreate: created=%v err=%v", created, err)
	}

	refs := m.AllForAccount("acct")
	if len(refs) != 1 {
		t.Fatalf("want 1 session, got %d", len(refs))
	}
	m.Remove(refs[0].SessionID)

	if teardownCalls != 1 {
		t.Fatalf("teardown called %d times, want 1", teardownCalls)
	}
}

func TestSessionCloseWithNilTeardownIsSafe(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()
	_, _, err := m.GetOrCreate("a", "c", func() (engine.Driver, func(), error) {
		return &mockDriver{}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	refs := m.AllForAccount("a")
	m.Remove(refs[0].SessionID) // must not panic
}

func TestSessionRefReportsTunnelHealth(t *testing.T) {
	m := New(5 * time.Minute)
	defer m.Close()

	sess, _, err := m.GetOrCreate("a", "c", func() (engine.Driver, func(), error) {
		return &mockDriver{}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	healthy := true
	sess.SetTunnelHealth(func() *bool { return &healthy })

	refs := m.AllForAccount("a")
	if len(refs) != 1 || refs[0].TunnelHealthy == nil || *refs[0].TunnelHealthy != true {
		t.Fatalf("want TunnelHealthy=true, got %+v", refs[0].TunnelHealthy)
	}

	if _, _, err := m.GetOrCreate("a", "c2", func() (engine.Driver, func(), error) {
		return &mockDriver{}, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, r := range m.AllForAccount("a") {
		if r.ConnectionID == "c2" && r.TunnelHealthy != nil {
			t.Fatal("want nil TunnelHealthy for session without a tunnel")
		}
	}
}

func TestQueryCursorManagerRemoveClosesSessionCursor(t *testing.T) {
	md := &mockCursorDriver{}
	sess := &Session{Conn: md}
	handle, _, err := sess.StartQueryCursor(context.Background(), "SELECT 1", cursor.ScanOptions{MaxRows: 1})
	if err != nil {
		t.Fatal(err)
	}

	m := NewQueryCursorManager(5 * time.Minute)
	defer m.Close()

	record := m.Create(QueryCursorCreateParams{
		ParentSession: sess,
		Cursor:        handle,
	})

	if removed, err := m.Remove(record.ID); !removed || err != nil {
		t.Fatalf("Remove() = %v, %v, want the cursor record removed", removed, err)
	}
	if len(sess.cursors) != 0 {
		t.Fatalf("tracked cursors = %d, want 0", len(sess.cursors))
	}
	if !md.cursors[0].closed {
		t.Fatal("expected underlying cursor to be closed")
	}
}

func TestQueryCursorManagerReapIdleClosesExpiredCursor(t *testing.T) {
	md := &mockCursorDriver{}
	sess := &Session{Conn: md}
	handle, _, err := sess.StartQueryCursor(context.Background(), "SELECT 1", cursor.ScanOptions{MaxRows: 1})
	if err != nil {
		t.Fatal(err)
	}

	m := NewQueryCursorManager(time.Minute)
	defer m.Close()

	record := m.Create(QueryCursorCreateParams{
		ParentSession: sess,
		Cursor:        handle,
	})
	record.LastUsedAt = time.Now().Add(-2 * time.Minute)

	if got := m.ReapIdle(time.Now()); got != 1 {
		t.Fatalf("reaped cursors = %d, want 1", got)
	}
	if _, ok := m.Get(record.ID); ok {
		t.Fatal("expected expired cursor record to be removed")
	}
	if !md.cursors[0].closed {
		t.Fatal("expected expired cursor to be closed")
	}
}

type mockCursorDriver struct {
	mockDriver
	cursors []*mockQueryCursor
}

func (d *mockCursorDriver) StartQuery(context.Context, cursor.QueryRequest) (cursor.QueryCursor, error) {
	cursor := &mockQueryCursor{}
	d.cursors = append(d.cursors, cursor)
	return cursor, nil
}

type mockQueryCursor struct {
	closed  bool
	fetches int
}

func (c *mockQueryCursor) Columns() []result.Column {
	return []result.Column{{Name: "id", Type: result.ColumnTypeInteger, RawType: "integer"}}
}

func (c *mockQueryCursor) Fetch(context.Context, cursor.ScanOptions) (*result.ResultSet, cursor.QueryCursorState, error) {
	c.fetches++
	return &result.ResultSet{
		Columns:       c.Columns(),
		Rows:          []result.Row{{{Type: result.ValueTypeInteger, Integer: int64(c.fetches)}}},
		RowsReturned:  1,
		BytesReturned: 8,
	}, cursor.QueryCursorState{RowsReturned: 1, BytesReturned: 8}, nil
}

func (c *mockQueryCursor) Close() error {
	c.closed = true
	return nil
}

func TestPrivateSessionsAreCountedAndRemovableButNotListed(t *testing.T) {
	m := New(5 * time.Minute)
	meta := SessionMetadata{WorkspaceID: "w1"}
	open := func() (engine.Driver, func(), error) { return &mockDriver{}, func() {}, nil }

	opening := m.Begin(Owner{AccountID: "acct", ConnectionID: "conn", WorkspaceID: "w1", Private: true})
	priv, _, err := opening.Session(context.Background(), "mock", func(context.Context) (Target, error) {
		return Target{Driver: &mockDriver{}}, nil
	})
	opening.End()
	if err != nil {
		t.Fatal(err)
	}
	if got := m.CountForConnection("conn"); got != 1 {
		t.Fatalf("CountForConnection = %d for a private session, want 1", got)
	}
	if account, workspace := m.AllForAccount("acct"), m.AllForWorkspace("w1"); len(account) != 0 || len(workspace) != 0 {
		t.Fatalf("private session is listed: %+v, %+v", account, workspace)
	}

	if _, _, err := m.GetOrCreateWithMetadata("acct", "conn", meta, open); err != nil {
		t.Fatal(err)
	}
	if got := m.CountForConnection("conn"); got != 1 {
		t.Fatalf("CountForConnection = %d for two sessions of one account, want 1", got)
	}
	if got := m.AllForAccount("acct"); len(got) != 1 || got[0].SessionID == priv.ID {
		t.Fatalf("AllForAccount = %+v", got)
	}
	if got := m.AllForWorkspace("w1"); len(got) != 1 || got[0].SessionID == priv.ID {
		t.Fatalf("AllForWorkspace = %+v", got)
	}
	if _, ok := m.Get(priv.ID); !ok {
		t.Fatal("private session must remain reachable by ID")
	}

	if removed, err := m.RemoveForConnection(context.Background(), "conn"); err != nil || removed != 2 {
		t.Fatalf("RemoveForConnection removed %d, want 2", removed)
	}
	if _, ok := m.Get(priv.ID); ok {
		t.Fatal("private session must be removed with its connection")
	}
}
