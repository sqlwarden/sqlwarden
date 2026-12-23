package credentials

import (
	"context"
	"fmt"
)

// Writer changes one stored connection secret at a time.
type Writer interface {
	// Set stores value, replacing the secret with the same name.
	Set(ctx context.Context, ref ConnectionRef, name SecretName, value string) error
	// Clear removes the secret. Clearing an unset secret is not an error.
	Clear(ctx context.Context, ref ConnectionRef, name SecretName) error
}

// TransactionalWriter is a Writer whose secrets live in the application
// database, so its writes can join the transaction that changes the
// connection row.
type TransactionalWriter interface {
	Writer
	// WithStore returns a Writer that reads and writes only through store,
	// such as a metadata transaction. The receiver is left unchanged.
	WithStore(store Store) Writer
}

// WithStore returns a provider that reads and writes through store with the
// same sealer and specs.
func (p *EncryptedColumnProvider) WithStore(store Store) Writer {
	return &EncryptedColumnProvider{store: store, sealer: p.sealer, specs: p.specs}
}

// Set seals and stores one secret as a stored-source value.
func (p *EncryptedColumnProvider) Set(ctx context.Context, ref ConnectionRef, name SecretName, value string) error {
	if !knownSecretName(name) {
		return ErrUnknownSecret
	}
	conn, err := p.load(ctx, ref)
	if err != nil {
		return err
	}
	ciphertext, keyID, err := p.sealer.Seal(value)
	if err != nil {
		return fmt.Errorf("credentials: seal secret %q for connection %d failed", name, conn.id)
	}
	if err := p.store.UpsertConnectionSecretValue(
		ctx, conn.id, string(name), string(SourceStored), ciphertext, keyID,
	); err != nil {
		return fmt.Errorf("credentials: store secret %q for connection %d failed", name, conn.id)
	}
	return nil
}

// Clear removes one stored secret.
func (p *EncryptedColumnProvider) Clear(ctx context.Context, ref ConnectionRef, name SecretName) error {
	if !knownSecretName(name) {
		return ErrUnknownSecret
	}
	conn, err := p.load(ctx, ref)
	if err != nil {
		return err
	}
	if err := p.store.DeleteConnectionSecret(ctx, conn.id, string(name)); err != nil {
		return fmt.Errorf("credentials: clear secret %q for connection %d failed", name, conn.id)
	}
	return nil
}

var _ TransactionalWriter = (*EncryptedColumnProvider)(nil)
