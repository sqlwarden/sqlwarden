package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/metadata"
)

// connectionVersion returns an opaque token that changes when a setting or a
// secret of the connection changes. It covers the state sameConnectionState and
// the secret comparison in Update cover, so timestamps do not count.
//
// Callers see the token, so it must not help anyone test a guessed secret. It
// is a hash over the stored ciphertexts, which are sealed with a random nonce:
// writing the same value twice gives two tokens, and a guess cannot be checked
// without the encryption key. Never add a plain secret value to it.
func connectionVersion(conn database.Connection, secretSources, secretCiphertexts map[string]string) (string, error) {
	// The databases may store the same JSON with other spacing or key order, so
	// the configuration is hashed in its decoded form.
	params, tlsConfig, sshConfig, err := decodeConfigs(conn)
	if err != nil {
		return "", err
	}
	state, err := json.Marshal(struct {
		ID, WorkspaceID, EnvironmentID             int64
		Name, Driver, AccessMode, SnapshotPolicy   string
		DefaultScope                               metadata.ScopePath
		ShowSystemSchemas, ShowAllDatabases        bool
		Params                                     engine.Params
		TLS                                        TLSConfig
		SSH                                        SSHConfig
		LegacyDSN, LegacyTLSConfig, LegacySSHValue string
		SecretSources, SecretCiphertexts           map[string]string
	}{
		ID: conn.ID, WorkspaceID: conn.WorkspaceID, EnvironmentID: conn.EnvironmentID,
		Name: conn.Name, Driver: conn.Driver, AccessMode: conn.AccessMode, SnapshotPolicy: conn.SchemaSnapshotPolicy,
		DefaultScope:      conn.DefaultScope,
		ShowSystemSchemas: conn.ShowSystemSchemas, ShowAllDatabases: conn.ShowAllDatabases,
		Params: params, TLS: tlsOrEmpty(tlsConfig), SSH: sshOrEmpty(sshConfig),
		LegacyDSN: conn.DSNEncrypted, LegacyTLSConfig: conn.TLSConfigEncrypted, LegacySSHValue: conn.SSHConfigEncrypted,
		SecretSources: secretSources, SecretCiphertexts: secretCiphertexts,
	})
	if err != nil {
		return "", errors.New("catalog: encode connection version")
	}
	sum := sha256.Sum256(state)
	return hex.EncodeToString(sum[:]), nil
}

// checkExpectedVersion returns ErrConnectionChanged when the caller named the
// version it edited and the connection has moved on from it.
func checkExpectedVersion(expected *string, conn database.Connection, secretSources, secretCiphertexts map[string]string) error {
	if expected == nil {
		return nil
	}
	current, err := connectionVersion(conn, secretSources, secretCiphertexts)
	if err != nil {
		return err
	}
	if current != *expected {
		return ErrConnectionChanged
	}
	return nil
}
