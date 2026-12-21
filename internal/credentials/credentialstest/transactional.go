package credentialstest

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/sqlwarden/internal/credentials"
)

// TransactionalFixture describes the stores a credentials.TransactionalWriter
// is exercised against.
type TransactionalFixture struct {
	// Begin opens a transaction over the writer's store. Writes made through
	// tx become visible to Reader only after commit; rollback discards them.
	Begin func(t *testing.T) (tx credentials.Store, commit, rollback func())
	// Reader reads committed secrets.
	Reader credentials.Provider
	// Ref names an existing connection whose UnsetName secret is not set.
	Ref       credentials.ConnectionRef
	UnsetName credentials.SecretName
	// StoredName is set on Ref.
	StoredName credentials.SecretName
	// Missing and WrongOrg must not resolve to a connection.
	Missing  credentials.ConnectionRef
	WrongOrg credentials.ConnectionRef
}

// RunTransactionalWriterContract runs the transactional writer contract
// suite. Subtests commit writes, so each one restores the state it changed.
func RunTransactionalWriterContract(t *testing.T, writer credentials.TransactionalWriter, fx TransactionalFixture) {
	t.Helper()
	ctx := context.Background()

	describe := func(t *testing.T) map[credentials.SecretName]credentials.SecretState {
		t.Helper()
		states, err := fx.Reader.Describe(ctx, fx.Ref)
		if err != nil {
			t.Fatalf("Describe: %v", err)
		}
		return states
	}

	t.Run("rollback discards bound writes", func(t *testing.T) {
		before := describe(t)
		tx, _, rollback := fx.Begin(t)
		bound := writer.WithStore(tx)
		if err := bound.Set(ctx, fx.Ref, fx.UnsetName, "rolled-back"); err != nil {
			t.Fatalf("Set: %v", err)
		}
		if err := bound.Clear(ctx, fx.Ref, fx.StoredName); err != nil {
			t.Fatalf("Clear: %v", err)
		}
		rollback()
		if after := describe(t); !maps.Equal(before, after) {
			t.Fatalf("states after rollback = %+v, want %+v", after, before)
		}
	})

	t.Run("commit publishes bound writes", func(t *testing.T) {
		tx, commit, _ := fx.Begin(t)
		if err := writer.WithStore(tx).Set(ctx, fx.Ref, fx.UnsetName, "committed"); err != nil {
			t.Fatalf("Set: %v", err)
		}
		commit()
		got, err := fx.Reader.Reveal(ctx, fx.Ref, fx.UnsetName)
		if err != nil || got != "committed" {
			t.Fatalf("Reveal after commit: err=%v match=%v", err, got == "committed")
		}
		if err := writer.Clear(ctx, fx.Ref, fx.UnsetName); err != nil {
			t.Fatalf("restore: %v", err)
		}
	})

	t.Run("binding leaves the receiver on its own store", func(t *testing.T) {
		tx, _, rollback := fx.Begin(t)
		_ = writer.WithStore(tx)
		if err := writer.Set(ctx, fx.Ref, fx.UnsetName, "direct"); err != nil {
			t.Fatalf("Set: %v", err)
		}
		rollback()
		got, err := fx.Reader.Reveal(ctx, fx.Ref, fx.UnsetName)
		if err != nil || got != "direct" {
			t.Fatalf("Reveal of a direct write after an unrelated rollback: err=%v match=%v", err, got == "direct")
		}
		if err := writer.Clear(ctx, fx.Ref, fx.UnsetName); err != nil {
			t.Fatalf("restore: %v", err)
		}
	})

	for name, ref := range map[string]credentials.ConnectionRef{"missing": fx.Missing, "wrong org": fx.WrongOrg} {
		t.Run("bound writer rejects "+name+" connection", func(t *testing.T) {
			tx, _, rollback := fx.Begin(t)
			defer rollback()
			bound := writer.WithStore(tx)
			if err := bound.Set(ctx, ref, fx.UnsetName, "x"); !errors.Is(err, credentials.ErrNotFound) {
				t.Fatalf("Set error = %v, want ErrNotFound", err)
			}
			if err := bound.Clear(ctx, ref, fx.StoredName); !errors.Is(err, credentials.ErrNotFound) {
				t.Fatalf("Clear error = %v, want ErrNotFound", err)
			}
		})
	}

	t.Run("bound writer rejects unknown secret names", func(t *testing.T) {
		tx, _, rollback := fx.Begin(t)
		defer rollback()
		if err := writer.WithStore(tx).Set(ctx, fx.Ref, credentials.SecretName("unknown"), "x"); !errors.Is(err, credentials.ErrUnknownSecret) {
			t.Fatalf("Set error = %v, want ErrUnknownSecret", err)
		}
	})
}
