package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/database"
)

const ownerLevelRolesMessage = "custom roles can delete their organization or transfer its ownership"

func TestStartupNamesCustomRolesWithOwnerLevelPermissions(t *testing.T) {
	out, db := serveAfter(t, testConfig(t), `
		INSERT INTO organizations (id, slug, name) VALUES (901, 'acme', 'Acme Inc');
		INSERT INTO accounts (id, email, name) VALUES (902, 'kim@example.com', 'Kim');
		INSERT INTO roles (id, org_id, name, scope_type, is_builtin) VALUES
			(903, 901, 'HR helper', 'org', FALSE), (904, 901, 'Closer', 'org', FALSE), (905, 901, 'Reader', 'org', FALSE), (906, 901, 'Owner', 'org', TRUE);
		INSERT INTO role_permissions (role_id, permission) VALUES
			(903, 'org:transfer_ownership'), (904, 'org:delete'), (904, 'org:transfer_ownership'), (905, 'org:read'), (906, 'org:delete');
		INSERT INTO role_bindings (org_id, role_id, subject_type, subject_id, resource_type, resource_id) VALUES (901, 903, 'account', 902, 'org', 901)`)
	if strings.Count(out, ownerLevelRolesMessage) != 1 || strings.Count(out, "level=WARN") != 1 {
		t.Fatalf("want exactly one warning: %s", out)
	}
	if want := `roles="[{ID:903 Name:HR helper OrgSlug:acme} {ID:904 Name:Closer OrgSlug:acme}]"`; !strings.Contains(out, want) {
		t.Errorf("log lacks %s: %s", want, out)
	}
	if strings.Contains(out, "kim@example.com") || strings.Contains(out, "Kim") {
		t.Error("log contains personal data")
	}
	var left int
	if err := db.NewRaw("SELECT COUNT(*) FROM role_permissions WHERE role_id IN (903, 904)").Scan(context.Background(), &left); err != nil || left != 3 {
		t.Fatalf("permissions after startup = %d, %v; want them unchanged", left, err)
	}
}

// The report returns nothing, so a failure cannot stop startup.
func TestFailedCheckForOwnerLevelRolesIsLogged(t *testing.T) {
	cfg := testConfig(t)
	db, err := database.New(cfg.DB.Driver, cfg.DB.DSN, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	var logs bytes.Buffer
	reportOwnerLevelCustomRoles(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)), db)
	if !strings.Contains(logs.String(), "check for custom roles with owner-level permissions failed") {
		t.Fatalf("the failed check was not logged: %s", logs.String())
	}
}
