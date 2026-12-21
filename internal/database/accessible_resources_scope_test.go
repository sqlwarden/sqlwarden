package database

import (
	"context"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
)

type discoveryFixture struct {
	db         *DB
	orgID      int64
	userID     int64
	workspace  Workspace
	connection Connection
	bindingID  int64
}

// newDiscoveryFixture gives userID a conn:read role bound on one connection,
// which makes the connection, its environment, and its workspace
// discoverable while the binding is live.
func newDiscoveryFixture(t *testing.T, driver string) discoveryFixture {
	t.Helper()
	ctx := context.Background()
	db := newTestDB(t, driver)
	e := newEnforcer(t, db)
	org, err := db.InsertOrg(ctx, "discovery-scope", "Org")
	if err != nil {
		t.Fatal(err)
	}
	ownerID := newAccount(t, db, "owner-discovery-scope@example.com")
	if err := e.SeedOrg(ctx, org.ID, ownerID); err != nil {
		t.Fatal(err)
	}
	ws := seedWorkspace(t, db, e, org.ID, ownerID, "Main")
	conn, err := db.InsertConnection(ctx, ws.ID, nil, "primary", "postgres", "open")
	if err != nil {
		t.Fatal(err)
	}
	userID := newAccount(t, db, "user-discovery-scope@example.com")
	binding := insertTestScopedRoleBinding(t, db, org.ID, nil, "conn-reader", "connection", []string{access.PermConnRead}, "account", userID, "connection", conn.ID)
	return discoveryFixture{db: db, orgID: org.ID, userID: userID, workspace: ws, connection: conn, bindingID: binding.ID}
}

func (f discoveryFixture) setExpiry(t *testing.T, expiresAt *time.Time) {
	t.Helper()
	if _, err := f.db.NewUpdate().TableExpr("role_bindings").Set("expires_at = ?", expiresAt).Where("id = ?", f.bindingID).Exec(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// visible reports what every discovery query finds for the fixture's user
// within scope, failing when the list and existence queries disagree.
func (f discoveryFixture) visible(t *testing.T, scope access.DiscoveryScope) (workspace, environment, connection bool) {
	t.Helper()
	ctx := context.Background()
	wss, err := f.db.ListAccessibleWorkspaces(ctx, f.userID, f.orgID, scope)
	if err != nil {
		t.Fatal(err)
	}
	hasWorkspace, err := f.db.HasAccessibleWorkspace(ctx, f.userID, f.orgID, f.workspace.ID, scope)
	if err != nil {
		t.Fatal(err)
	}
	envs, err := f.db.ListAccessibleEnvironments(ctx, f.userID, f.orgID, f.workspace.ID, scope)
	if err != nil {
		t.Fatal(err)
	}
	hasEnvironment, err := f.db.HasAccessibleEnvironment(ctx, f.userID, f.orgID, f.workspace.ID, f.connection.EnvironmentID, scope)
	if err != nil {
		t.Fatal(err)
	}
	conns, err := f.db.ListAccessibleConnections(ctx, f.userID, f.orgID, f.workspace.ID, scope)
	if err != nil {
		t.Fatal(err)
	}

	workspace = contains(wsIDs(wss), f.workspace.ID)
	environment = false
	for _, env := range envs {
		environment = environment || env.ID == f.connection.EnvironmentID
	}
	connection = contains(connIDs(conns), f.connection.ID)
	if workspace != hasWorkspace {
		t.Fatalf("workspace listed = %v, HasAccessibleWorkspace = %v", workspace, hasWorkspace)
	}
	if environment != hasEnvironment {
		t.Fatalf("environment listed = %v, HasAccessibleEnvironment = %v", environment, hasEnvironment)
	}
	return workspace, environment, connection
}

func assertDiscovered(t *testing.T, f discoveryFixture, scope access.DiscoveryScope, want bool) {
	t.Helper()
	workspace, environment, connection := f.visible(t, scope)
	if workspace != want || environment != want || connection != want {
		t.Fatalf("discovered workspace=%v environment=%v connection=%v, want all %v", workspace, environment, connection, want)
	}
}

func TestDiscoveryIgnoresExpiredRoleBindings(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			f := newDiscoveryFixture(t, driver)
			now := time.Now().UTC().Truncate(time.Second)
			scope := access.DiscoveryScope{Now: now}

			assertDiscovered(t, f, scope, true)

			past := now.Add(-time.Hour)
			f.setExpiry(t, &past)
			assertDiscovered(t, f, scope, false)

			f.setExpiry(t, &now)
			assertDiscovered(t, f, scope, false)

			future := now.Add(time.Hour)
			f.setExpiry(t, &future)
			assertDiscovered(t, f, scope, true)
			assertDiscovered(t, f, access.DiscoveryScope{Now: future}, false)
		})
	}
}

func TestDiscoveryHonorsPermissionCeiling(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			f := newDiscoveryFixture(t, driver)
			now := time.Now()

			assertDiscovered(t, f, access.DiscoveryScope{Now: now}, true)
			assertDiscovered(t, f, access.DiscoveryScope{Now: now, Permissions: []string{access.PermConnRead, access.PermWsRead}}, true)
			assertDiscovered(t, f, access.DiscoveryScope{Now: now, Permissions: []string{access.PermWsRead, access.PermEnvRead, access.PermConnExecute}}, false)
			assertDiscovered(t, f, access.DiscoveryScope{Now: now, Permissions: []string{}}, false)
		})
	}
}

func TestDiscoveryCeilingLimitsOrgWideRole(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			ctx := context.Background()
			db := newTestDB(t, driver)
			e := newEnforcer(t, db)
			org, _ := db.InsertOrg(ctx, "discovery-ceiling-org", "Org")
			ownerID := newAccount(t, db, "owner-discovery-ceiling@example.com")
			_ = e.SeedOrg(ctx, org.ID, ownerID)
			ws := seedWorkspace(t, db, e, org.ID, ownerID, "Main")
			conn, err := db.InsertConnection(ctx, ws.ID, nil, "primary", "postgres", "open")
			if err != nil {
				t.Fatal(err)
			}
			userID := newAccount(t, db, "user-discovery-ceiling@example.com")
			adminRoleID := findOrgRoleID(t, db, org.ID, access.BuiltinOrgAdminRole)
			if err := e.BindRole(ctx, org.ID, adminRoleID, "account", userID, "org", org.ID, ownerID); err != nil {
				t.Fatal(err)
			}

			wsOnly := access.DiscoveryScope{Now: time.Now(), Permissions: []string{access.PermWsRead}}
			wss, err := db.ListAccessibleWorkspaces(ctx, userID, org.ID, wsOnly)
			if err != nil {
				t.Fatal(err)
			}
			if !contains(wsIDs(wss), ws.ID) {
				t.Fatalf("ws:read ceiling hid the workspace: %v", wsIDs(wss))
			}
			envs, err := db.ListAccessibleEnvironments(ctx, userID, org.ID, ws.ID, wsOnly)
			if err != nil {
				t.Fatal(err)
			}
			if len(envs) != 0 {
				t.Fatalf("ws:read ceiling revealed environments: %d", len(envs))
			}
			conns, err := db.ListAccessibleConnections(ctx, userID, org.ID, ws.ID, wsOnly)
			if err != nil {
				t.Fatal(err)
			}
			if len(conns) != 0 {
				t.Fatalf("ws:read ceiling revealed connections: %v", connIDs(conns))
			}

			connOnly := access.DiscoveryScope{Now: time.Now(), Permissions: []string{access.PermConnRead}}
			conns, err = db.ListAccessibleConnections(ctx, userID, org.ID, ws.ID, connOnly)
			if err != nil {
				t.Fatal(err)
			}
			if !contains(connIDs(conns), conn.ID) {
				t.Fatalf("conn:read ceiling hid the connection: %v", connIDs(conns))
			}
		})
	}
}
