package files

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/sqlwarden/internal/database"
)

// ContentKeyring is the keyring surface content rotation opens and seals with.
type ContentKeyring interface {
	// Decrypt opens ciphertext with whichever current or previous key sealed
	// it.
	Decrypt(ciphertext string) (string, error)
	// Encrypt seals plaintext with the primary key.
	Encrypt(plaintext string) (string, error)
	// NeedsRotation reports whether ciphertext was sealed by a key other than
	// the primary one.
	NeedsRotation(ciphertext string) bool
	// PrimaryKeyID identifies the key that Encrypt uses.
	PrimaryKeyID() string
}

// ContentRotationStore is the metadata surface content rotation reads and
// updates.
type ContentRotationStore interface {
	// ListApplicationEncryptedFileContents returns the encrypted contents of
	// every organization.
	ListApplicationEncryptedFileContents(ctx context.Context) ([]database.WorkspaceFileContent, error)
	// UpdateWorkspaceFileContentEncryption records the new hash and key of
	// content that was rewritten in place.
	UpdateWorkspaceFileContentEncryption(ctx context.Context, id int64, contentHash, encryptionKeyID string) error
}

// ContentRotator re-seals application-encrypted file contents with the
// keyring's primary key, rewriting each to its existing storage key. It runs
// as an operator task and takes no principal; keyrotation authorizes callers.
type ContentRotator struct {
	db     ContentRotationStore
	stores StoreResolver
	keys   ContentKeyring
}

// NewContentRotator returns a rotator for the contents recorded in db.
func NewContentRotator(db ContentRotationStore, stores StoreResolver, keys ContentKeyring) *ContentRotator {
	return &ContentRotator{db: db, stores: stores, keys: keys}
}

// RotateContents returns how many contents were scanned and re-sealed. Each
// content commits on its own, so a failure leaves earlier ones rotated and the
// counts reflect that.
func (r *ContentRotator) RotateContents(ctx context.Context) (scanned, rotated int, err error) {
	contents, err := r.db.ListApplicationEncryptedFileContents(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("rotate files: list contents: %w", err)
	}
	for _, content := range contents {
		scanned++

		store, err := r.stores.Store(ctx, content.StorageBackendID)
		if err != nil {
			return scanned, rotated, fmt.Errorf("rotate files: resolve backend for content %d: %w", content.ID, err)
		}
		reader, _, err := store.Get(ctx, content.StorageKey)
		if err != nil {
			return scanned, rotated, fmt.Errorf("rotate files: read content %d: %w", content.ID, err)
		}
		raw, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			return scanned, rotated, fmt.Errorf("rotate files: read content %d: %w", content.ID, err)
		}

		ciphertext := string(raw)
		if !r.keys.NeedsRotation(ciphertext) {
			continue
		}
		plaintext, err := r.keys.Decrypt(ciphertext)
		if err != nil {
			return scanned, rotated, fmt.Errorf("rotate files: decrypt content %d: %w", content.ID, err)
		}
		reencrypted, err := r.keys.Encrypt(plaintext)
		if err != nil {
			return scanned, rotated, fmt.Errorf("rotate files: encrypt content %d: %w", content.ID, err)
		}
		object, err := store.Put(ctx, content.StorageKey, strings.NewReader(reencrypted))
		if err != nil {
			return scanned, rotated, fmt.Errorf("rotate files: write content %d: %w", content.ID, err)
		}
		if err := r.db.UpdateWorkspaceFileContentEncryption(ctx, content.ID, object.ContentHash, r.keys.PrimaryKeyID()); err != nil {
			return scanned, rotated, fmt.Errorf("rotate files: update content %d: %w", content.ID, err)
		}
		rotated++
	}
	return scanned, rotated, nil
}
