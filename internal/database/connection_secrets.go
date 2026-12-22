package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// ConnectionSecret is one secret of a connection. Source says where the value
// comes from, and KeyID identifies the key that encrypted a stored value.
type ConnectionSecret struct {
	bun.BaseModel `bun:"table:connection_secrets"`

	ConnectionID   int64     `bun:",pk" json:"connection_id"`
	Name           string    `bun:",pk" json:"name"`
	Source         string    `bun:",notnull" json:"source"`
	ValueEncrypted string    `bun:",notnull" json:"-"`
	KeyID          string    `bun:",notnull" json:"-"`
	UpdatedAt      time.Time `bun:",notnull" json:"updated_at"`
}

// LoadConnectionCredentials loads the structured, non-secret portion of a
// connection only when the full organization/workspace hierarchy matches.
func (db *DB) LoadConnectionCredentials(ctx context.Context, orgID, workspaceID, connectionID int64) (
	driver, defaultScope string,
	params, tlsConfig, sshConfig json.RawMessage,
	needsReentry, found bool,
	err error,
) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return loadConnectionCredentials(ctx, db.DB, orgID, workspaceID, connectionID)
}

func loadConnectionCredentials(ctx context.Context, idb bun.IDB, orgID, workspaceID, connectionID int64) (
	driver, defaultScope string,
	params, tlsConfig, sshConfig json.RawMessage,
	needsReentry, found bool,
	err error,
) {
	var conn Connection
	err = idb.NewSelect().Model(&conn).
		Join("JOIN workspaces AS w ON w.id = connection.workspace_id").
		Where("connection.id = ?", connectionID).
		Where("connection.workspace_id = ?", workspaceID).
		Where("w.org_id = ?", orgID).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil, nil, nil, false, false, nil
	}
	if err != nil {
		return "", "", nil, nil, nil, false, false, err
	}
	return conn.Driver, string(conn.DefaultScope), conn.Params, conn.TLSConfig, conn.SSHConfig, conn.HasLegacyColumns(), true, nil
}

// ListConnectionSecrets returns the encrypted secrets of a connection.
func (db *DB) ListConnectionSecrets(ctx context.Context, connID int64) ([]ConnectionSecret, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return listConnectionSecrets(ctx, db.DB, connID)
}

func listConnectionSecrets(ctx context.Context, idb bun.IDB, connID int64) ([]ConnectionSecret, error) {
	var secrets []ConnectionSecret
	err := idb.NewSelect().Model(&secrets).
		Where("connection_id = ?", connID).
		OrderExpr("name ASC").
		Scan(ctx)
	return secrets, err
}

// ListConnectionSecretValues is the primitive projection consumed by the
// credentials Store port.
func (db *DB) ListConnectionSecretValues(ctx context.Context, connID int64) (
	sources, ciphertexts map[string]string,
	err error,
) {
	secrets, err := db.ListConnectionSecrets(ctx, connID)
	if err != nil {
		return nil, nil, err
	}
	sources, ciphertexts = secretValueMaps(secrets)
	return sources, ciphertexts, nil
}

func secretValueMaps(secrets []ConnectionSecret) (sources, ciphertexts map[string]string) {
	sources = make(map[string]string, len(secrets))
	ciphertexts = make(map[string]string, len(secrets))
	for _, secret := range secrets {
		sources[secret.Name] = secret.Source
		ciphertexts[secret.Name] = secret.ValueEncrypted
	}
	return sources, ciphertexts
}

// UpsertConnectionSecret stores a secret, replacing the one with the same name.
// It sets UpdatedAt itself.
func (db *DB) UpsertConnectionSecret(ctx context.Context, secret ConnectionSecret) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return upsertConnectionSecret(ctx, db.DB, secret)
}

func upsertConnectionSecret(ctx context.Context, idb bun.IDB, secret ConnectionSecret) error {
	secret.UpdatedAt = time.Now()
	_, err := idb.NewInsert().Model(&secret).
		On("CONFLICT (connection_id, name) DO UPDATE").
		Set("source = EXCLUDED.source").
		Set("value_encrypted = EXCLUDED.value_encrypted").
		Set("key_id = EXCLUDED.key_id").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)
	return err
}

// UpsertConnectionSecretValue is the primitive projection consumed by the
// credentials Store port.
func (db *DB) UpsertConnectionSecretValue(ctx context.Context, connID int64, name, source, ciphertext, keyID string) error {
	return db.UpsertConnectionSecret(ctx, ConnectionSecret{
		ConnectionID:   connID,
		Name:           name,
		Source:         source,
		ValueEncrypted: ciphertext,
		KeyID:          keyID,
	})
}

// DeleteConnectionSecret removes a secret. A missing secret is not an error.
func (db *DB) DeleteConnectionSecret(ctx context.Context, connID int64, name string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return deleteConnectionSecret(ctx, db.DB, connID, name)
}

func deleteConnectionSecret(ctx context.Context, idb bun.IDB, connID int64, name string) error {
	_, err := idb.NewDelete().Model((*ConnectionSecret)(nil)).
		Where("connection_id = ?", connID).
		Where("name = ?", name).
		Exec(ctx)
	return err
}
