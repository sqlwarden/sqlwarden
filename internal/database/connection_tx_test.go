package database

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/uptrace/bun"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/credentials/credentialstest"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/platform/encrypt"
)

func TestConnectionRowLock(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			conn := insertConnectionSecretTestConnection(t, db, driver+"-row-lock")
			lock, err := db.writeLock()
			if err != nil {
				t.Fatal(err)
			}
			if driver == "sqlite" {
				err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
					return lock.ConnectionRow(ctx, tx, conn.ID)
				})
				if err != nil {
					t.Fatalf("ConnectionRow() error = %v", err)
				}
				return
			}

			db.SetMaxOpenConns(3)
			first, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = first.Rollback() }()
			if err := lock.ConnectionRow(ctx, first, conn.ID); err != nil {
				t.Fatal(err)
			}

			waitCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			defer cancel()
			err = db.RunInTx(waitCtx, nil, func(ctx context.Context, tx bun.Tx) error {
				return lock.ConnectionRow(ctx, tx, conn.ID)
			})
			if err == nil {
				t.Fatal("second transaction took the connection row lock while the first held it")
			}
			other := insertConnectionSecretTestConnection(t, db, driver+"-row-lock-other")
			if err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
				return lock.ConnectionRow(ctx, tx, other.ID)
			}); err != nil {
				t.Fatalf("lock of another connection blocked: %v", err)
			}
			if err := first.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
				return lock.ConnectionRow(ctx, tx, conn.ID)
			}); err != nil {
				t.Fatalf("lock not released after commit: %v", err)
			}
		})
	}
}

func TestCreateConnectionRollsBackWhenCallbackFails(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			existing := insertConnectionSecretTestConnection(t, db, driver+"-create-tx")
			refused := errors.New("refused")

			var createdID int64
			_, err := db.CreateConnection(ctx, NewConnection{
				WorkspaceID: existing.WorkspaceID, Name: "second", Driver: "postgres", AccessMode: "open",
				Params: json.RawMessage(`{"host":"db"}`),
			}, func(ctx context.Context, tx ConnectionTx, conn Connection) error {
				createdID = conn.ID
				if err := tx.UpsertConnectionSecretValue(ctx, conn.ID, "password", "stored", "ciphertext", "key-1"); err != nil {
					return err
				}
				return refused
			})
			if !errors.Is(err, refused) {
				t.Fatalf("CreateConnection error = %v, want %v", err, refused)
			}
			if createdID == 0 {
				t.Fatal("callback did not run")
			}
			if _, found, err := db.GetConnection(ctx, createdID); err != nil || found {
				t.Fatalf("connection row after rollback: found=%v err=%v", found, err)
			}
			if got := countTableRows(t, db, "resource_hierarchy", "child_type = 'connection' AND child_id = ?", createdID); got != 0 {
				t.Fatalf("hierarchy rows after rollback = %d", got)
			}
			if got := countTableRows(t, db, "connection_secrets", "connection_id = ?", createdID); got != 0 {
				t.Fatalf("secret rows after rollback = %d", got)
			}
		})
	}
}

func TestCreateConnectionStoresEverythingTogether(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			existing := insertConnectionSecretTestConnection(t, db, driver+"-create-ok")

			conn, err := db.CreateConnection(ctx, NewConnection{
				WorkspaceID: existing.WorkspaceID, Name: "second", Driver: "postgres", AccessMode: "open",
				Params: json.RawMessage(`{"host":"db"}`),
			}, func(ctx context.Context, tx ConnectionTx, conn Connection) error {
				return tx.UpsertConnectionSecretValue(ctx, conn.ID, "password", "stored", "ciphertext", "key-1")
			})
			if err != nil {
				t.Fatal(err)
			}
			stored, found, err := db.GetConnection(ctx, conn.ID)
			if err != nil || !found {
				t.Fatalf("GetConnection: found=%v err=%v", found, err)
			}
			if !equalJSON(t, stored.Params, `{"host":"db"}`) {
				t.Fatalf("params = %s", stored.Params)
			}
			if got := countTableRows(t, db, "resource_hierarchy", "child_type = 'connection' AND child_id = ?", conn.ID); got != 1 {
				t.Fatalf("hierarchy rows = %d, want 1", got)
			}
			_, ciphertexts, err := db.ListConnectionSecretValues(ctx, conn.ID)
			if err != nil || ciphertexts["password"] != "ciphertext" {
				t.Fatalf("secrets = %v err=%v", ciphertexts, err)
			}
		})
	}
}

func TestUpdateConnectionLockedRollsBackWhenCallbackFails(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			conn := insertConnectionSecretTestConnection(t, db, driver+"-update-tx")
			if err := db.UpsertConnectionSecret(ctx, ConnectionSecret{ConnectionID: conn.ID, Name: "password", Source: "stored", ValueEncrypted: "old", KeyID: "key-1"}); err != nil {
				t.Fatal(err)
			}
			refused := errors.New("refused")

			err := db.UpdateConnectionLocked(ctx, conn.ID, func(ctx context.Context, tx ConnectionTx, current Connection, found bool) error {
				if !found || current.ID != conn.ID {
					t.Fatalf("locked read: found=%v id=%d", found, current.ID)
				}
				if err := tx.UpdateConnectionWithScopeAndPolicy(ctx, conn.ID, "renamed", "restricted", SchemaSnapshotPolicyDisabled, "", false, false); err != nil {
					return err
				}
				if err := tx.UpdateConnectionStructured(ctx, conn.ID, json.RawMessage(`{"host":"new"}`), nil, nil); err != nil {
					return err
				}
				if err := tx.ClearLegacyConnectionColumns(ctx, conn.ID); err != nil {
					return err
				}
				if err := tx.UpsertConnectionSecretValue(ctx, conn.ID, "password", "stored", "new", "key-2"); err != nil {
					return err
				}
				if err := tx.UpsertConnectionSecretValue(ctx, conn.ID, "ssh_password", "stored", "ssh", "key-2"); err != nil {
					return err
				}
				return refused
			})
			if !errors.Is(err, refused) {
				t.Fatalf("UpdateConnectionLocked error = %v, want %v", err, refused)
			}
			stored, _, err := db.GetConnection(ctx, conn.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Name != conn.Name || stored.AccessMode != conn.AccessMode || stored.DSNEncrypted != conn.DSNEncrypted || !equalJSON(t, stored.Params, string(conn.Params)) {
				t.Fatalf("row changed after rollback: %+v", stored)
			}
			_, ciphertexts, err := db.ListConnectionSecretValues(ctx, conn.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(ciphertexts) != 1 || ciphertexts["password"] != "old" {
				t.Fatalf("secrets after rollback = %v", ciphertexts)
			}
		})
	}
}

func TestUpdateConnectionLockedReportsMissingRow(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			called := false
			err := db.UpdateConnectionLocked(context.Background(), 999999, func(_ context.Context, _ ConnectionTx, _ Connection, found bool) error {
				called = true
				if found {
					t.Fatal("found = true for a missing connection")
				}
				return nil
			})
			if err != nil || !called {
				t.Fatalf("err=%v called=%v", err, called)
			}
		})
	}
}

// TestUpdateConnectionLockedKeepsOverlappingChanges holds the first update
// inside its transaction while a second starts. The second must read the
// first's committed params and secrets under the lock, so neither is lost.
func TestUpdateConnectionLockedKeepsOverlappingChanges(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			conn := insertConnectionSecretTestConnection(t, db, driver+"-overlap")
			if err := db.UpdateConnectionStructured(ctx, conn.ID, json.RawMessage(`{"host":"db"}`), nil, nil); err != nil {
				t.Fatal(err)
			}

			addParam := func(ctx context.Context, tx ConnectionTx, current Connection, key, value string) error {
				params := map[string]string{}
				if err := json.Unmarshal(current.Params, &params); err != nil {
					return err
				}
				params[key] = value
				raw, err := json.Marshal(params)
				if err != nil {
					return err
				}
				return tx.UpdateConnectionStructured(ctx, current.ID, raw, current.TLSConfig, current.SSHConfig)
			}
			overlapUpdates(t,
				func(hold func()) error {
					return db.UpdateConnectionLocked(ctx, conn.ID, func(ctx context.Context, tx ConnectionTx, current Connection, _ bool) error {
						hold()
						if err := addParam(ctx, tx, current, "a", "1"); err != nil {
							return err
						}
						return tx.UpsertConnectionSecretValue(ctx, conn.ID, "password", "stored", "first", "key-1")
					})
				},
				func() error {
					return db.UpdateConnectionLocked(ctx, conn.ID, func(ctx context.Context, tx ConnectionTx, current Connection, _ bool) error {
						if err := addParam(ctx, tx, current, "b", "2"); err != nil {
							return err
						}
						_, ciphertexts, err := tx.ListConnectionSecretValues(ctx, conn.ID)
						if err != nil {
							return err
						}
						return tx.UpsertConnectionSecretValue(ctx, conn.ID, "ssh_password", "stored", "after:"+ciphertexts["password"], "key-1")
					})
				},
			)

			stored, _, err := db.GetConnection(ctx, conn.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !equalJSON(t, stored.Params, `{"host":"db","a":"1","b":"2"}`) {
				t.Fatalf("lost update of params: %s", stored.Params)
			}
			_, ciphertexts, err := db.ListConnectionSecretValues(ctx, conn.ID)
			if err != nil {
				t.Fatal(err)
			}
			if ciphertexts["password"] != "first" || ciphertexts["ssh_password"] != "after:first" {
				t.Fatalf("second update did not see the first's secrets: %v", ciphertexts)
			}
		})
	}
}

func equalJSON(t *testing.T, got json.RawMessage, want string) bool {
	t.Helper()
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatalf("decode %s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("decode %s: %v", want, err)
	}
	ga, _ := json.Marshal(a)
	gb, _ := json.Marshal(b)
	return string(ga) == string(gb)
}

func TestConnectionTxTransactionalWriterContract(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "connection-tx-contract-"+driver, "Connection Tx Contract")
			if err != nil {
				t.Fatal(err)
			}
			ws, err := db.InsertWorkspace(ctx, &org.ID, "org", org.ID, "Main", "")
			if err != nil {
				t.Fatal(err)
			}
			conn, err := db.CreateConnection(ctx, NewConnection{
				WorkspaceID: ws.ID, Name: "primary", Driver: "postgres", AccessMode: "open",
				Params: json.RawMessage(`{"host":"db.example.com","port":"5432","database":"app","username":"app"}`),
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			keyring, err := encrypt.NewKeyring("connection-tx-contract-key")
			if err != nil {
				t.Fatal(err)
			}
			provider := credentials.NewEncryptedColumnProvider(db, credentials.NewKeyringSealer(keyring), engine.ConnectionSpecFor)
			ref := credentials.ConnectionRef{OrgID: strconv.FormatInt(org.ID, 10), WorkspaceID: strconv.FormatInt(ws.ID, 10), ConnectionID: strconv.FormatInt(conn.ID, 10)}
			if err := provider.Set(ctx, ref, credentials.SecretPassword, "stored-password"); err != nil {
				t.Fatal(err)
			}
			db.SetMaxOpenConns(3)

			credentialstest.RunTransactionalWriterContract(t, provider, credentialstest.TransactionalFixture{
				Begin: func(t *testing.T) (credentials.Store, func(), func()) {
					tx, err := db.BeginTx(ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					commit := func() {
						if err := tx.Commit(); err != nil {
							t.Fatal(err)
						}
					}
					return connectionTx{tx: tx}, commit, func() { _ = tx.Rollback() }
				},
				Reader:     provider,
				Ref:        ref,
				UnsetName:  credentials.SecretSSHPassword,
				StoredName: credentials.SecretPassword,
				Missing:    credentials.ConnectionRef{OrgID: ref.OrgID, WorkspaceID: ref.WorkspaceID, ConnectionID: "999999"},
				WrongOrg:   credentials.ConnectionRef{OrgID: strconv.FormatInt(org.ID+1000, 10), WorkspaceID: ref.WorkspaceID, ConnectionID: ref.ConnectionID},
			})
		})
	}
}
