//go:build integration

package oracle

import (
	"database/sql"
	"errors"
	"net/url"
	"testing"
)

func TestOracleProtectedSessionDetectsUserLock(t *testing.T) {
	ctx := t.Context()
	u, err := url.Parse(testSysDSN)
	if err != nil {
		t.Fatal(err)
	}
	password, _ := u.User.Password()
	u.User = url.UserPassword("sys", password)
	u.RawQuery = url.Values{"DBA PRIVILEGE": {"SYSDBA"}}.Encode()
	admin, err := sql.Open("oracle", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	if _, err := admin.ExecContext(ctx, "GRANT EXECUTE ON SYS.DBMS_LOCK TO WARDEN"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.ExecContext(ctx, "REVOKE EXECUTE ON SYS.DBMS_LOCK FROM WARDEN") })
	d := newConnectedDriver(t)
	if err := d.PinAgent(ctx); err != nil {
		t.Fatal(err)
	}
	var code int64
	if _, err := d.pinned.ExecContext(ctx, `BEGIN :code := SYS.DBMS_LOCK.REQUEST(4387, SYS.DBMS_LOCK.X_MODE, 0, FALSE); END;`, sql.Named("code", sql.Out{Dest: &code})); err != nil || code != 0 {
		t.Fatalf("acquire fixture user lock: status %d, %v", code, err)
	}
	if err := d.ReleaseLocks(ctx); !errors.Is(err, errReadSessionUnsettled) {
		t.Fatalf("state check with a held user lock: %v", err)
	}
}
