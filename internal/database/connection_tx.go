package database

import (
	"context"
	"encoding/json"

	"github.com/uptrace/bun"

	"github.com/sqlwarden/internal/engine/metadata"
)

// ConnectionTx writes one connection inside a metadata transaction. Its secret
// methods match the credentials Store port, so a credentials writer bound to
// it stores secrets in the same transaction as the connection row.
type ConnectionTx interface {
	// GetConnection returns the connection as the transaction sees it, or false
	// when it does not exist.
	GetConnection(ctx context.Context, id int64) (Connection, bool, error)
	// UpdateConnectionWithScopeAndPolicy replaces the connection's name, access
	// mode and navigator settings.
	UpdateConnectionWithScopeAndPolicy(ctx context.Context, id int64, name, accessMode, snapshotPolicy string, defaultScope metadata.ScopePath, showSystemSchemas, showAllDatabases bool) error
	// UpdateConnectionStructured replaces the connection's parameters and its
	// TLS and SSH configuration. None of them may contain a secret.
	UpdateConnectionStructured(ctx context.Context, id int64, params, tlsConfig, sshConfig json.RawMessage) error
	// ClearLegacyConnectionColumns drops the encrypted single-DSN columns once
	// their content has been converted.
	ClearLegacyConnectionColumns(ctx context.Context, id int64) error

	// LoadConnectionCredentials returns the structured settings of a connection
	// that belongs to the organization and workspace. Secrets are not included.
	// NeedsReentry reports a row whose legacy columns are not converted.
	LoadConnectionCredentials(ctx context.Context, orgID, workspaceID, connectionID int64) (
		driver, defaultScope string,
		params, tlsConfig, sshConfig json.RawMessage,
		needsReentry, found bool,
		err error,
	)
	// ListConnectionSecretValues returns the source and ciphertext of every
	// secret, keyed by secret name.
	ListConnectionSecretValues(ctx context.Context, connectionID int64) (sources, ciphertexts map[string]string, err error)
	// UpsertConnectionSecretValue stores an already encrypted value, replacing
	// the secret with the same name.
	UpsertConnectionSecretValue(ctx context.Context, connectionID int64, name, source, ciphertext, keyID string) error
	// DeleteConnectionSecret removes a secret. A missing secret is not an
	// error.
	DeleteConnectionSecret(ctx context.Context, connectionID int64, name string) error
}

type connectionTx struct{ tx bun.Tx }

var _ ConnectionTx = connectionTx{}

// GetConnection implements [ConnectionTx].
func (c connectionTx) GetConnection(ctx context.Context, id int64) (Connection, bool, error) {
	return getConnection(ctx, c.tx, id)
}

// UpdateConnectionWithScopeAndPolicy implements [ConnectionTx].
func (c connectionTx) UpdateConnectionWithScopeAndPolicy(ctx context.Context, id int64, name, accessMode, snapshotPolicy string, defaultScope metadata.ScopePath, showSystemSchemas, showAllDatabases bool) error {
	return updateConnectionSettings(ctx, c.tx, id, name, accessMode, snapshotPolicy, defaultScope, showSystemSchemas, showAllDatabases)
}

// UpdateConnectionStructured implements [ConnectionTx].
func (c connectionTx) UpdateConnectionStructured(ctx context.Context, id int64, params, tlsConfig, sshConfig json.RawMessage) error {
	return updateConnectionStructured(ctx, c.tx, id, params, tlsConfig, sshConfig)
}

// ClearLegacyConnectionColumns implements [ConnectionTx].
func (c connectionTx) ClearLegacyConnectionColumns(ctx context.Context, id int64) error {
	return clearLegacyConnectionColumns(ctx, c.tx, id)
}

// LoadConnectionCredentials implements [ConnectionTx].
func (c connectionTx) LoadConnectionCredentials(ctx context.Context, orgID, workspaceID, connectionID int64) (
	driver, defaultScope string,
	params, tlsConfig, sshConfig json.RawMessage,
	needsReentry, found bool,
	err error,
) {
	return loadConnectionCredentials(ctx, c.tx, orgID, workspaceID, connectionID)
}

// ListConnectionSecretValues implements [ConnectionTx].
func (c connectionTx) ListConnectionSecretValues(ctx context.Context, connectionID int64) (sources, ciphertexts map[string]string, err error) {
	secrets, err := listConnectionSecrets(ctx, c.tx, connectionID)
	if err != nil {
		return nil, nil, err
	}
	sources, ciphertexts = secretValueMaps(secrets)
	return sources, ciphertexts, nil
}

// UpsertConnectionSecretValue implements [ConnectionTx].
func (c connectionTx) UpsertConnectionSecretValue(ctx context.Context, connectionID int64, name, source, ciphertext, keyID string) error {
	return upsertConnectionSecret(ctx, c.tx, ConnectionSecret{
		ConnectionID:   connectionID,
		Name:           name,
		Source:         source,
		ValueEncrypted: ciphertext,
		KeyID:          keyID,
	})
}

// DeleteConnectionSecret implements [ConnectionTx].
func (c connectionTx) DeleteConnectionSecret(ctx context.Context, connectionID int64, name string) error {
	return deleteConnectionSecret(ctx, c.tx, connectionID, name)
}

// NewConnection is a connection to insert with its structured settings.
type NewConnection struct {
	WorkspaceID       int64
	EnvironmentID     *int64
	Name              string
	Driver            string
	AccessMode        string
	DefaultScope      metadata.ScopePath
	ShowSystemSchemas bool
	ShowAllDatabases  bool
	Params            json.RawMessage
	TLSConfig         json.RawMessage
	SSHConfig         json.RawMessage
}

// CreateConnection inserts a connection, its hierarchy row and its structured
// settings, then runs fn in the same transaction. Nothing is stored when any
// step or fn fails.
func (db *DB) CreateConnection(ctx context.Context, in NewConnection, fn func(ctx context.Context, tx ConnectionTx, conn Connection) error) (Connection, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var conn Connection
	err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var err error
		conn, err = db.InsertConnectionWithScopeAndExecutor(ctx, tx, in.WorkspaceID, in.EnvironmentID, in.Name, in.Driver, in.AccessMode, in.DefaultScope, in.ShowSystemSchemas, in.ShowAllDatabases)
		if err != nil {
			return err
		}
		if err := updateConnectionStructured(ctx, tx, conn.ID, in.Params, in.TLSConfig, in.SSHConfig); err != nil {
			return err
		}
		conn.Params, conn.TLSConfig, conn.SSHConfig = in.Params, in.TLSConfig, in.SSHConfig
		if fn == nil {
			return nil
		}
		return fn(ctx, connectionTx{tx: tx}, conn)
	})
	if err != nil {
		return Connection{}, err
	}
	return conn, nil
}

// UpdateConnectionLocked runs fn in a transaction that holds the row lock of
// connection id, passing the row as read under that lock; found is false when
// the row does not exist. Every write fn makes through tx commits together, or
// none does when fn fails.
func (db *DB) UpdateConnectionLocked(ctx context.Context, id int64, fn func(ctx context.Context, tx ConnectionTx, current Connection, found bool) error) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	lock, err := db.writeLock()
	if err != nil {
		return err
	}
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lock.ConnectionRow(ctx, tx, id); err != nil {
			return err
		}
		current, found, err := getConnection(ctx, tx, id)
		if err != nil {
			return err
		}
		return fn(ctx, connectionTx{tx: tx}, current, found)
	})
}
