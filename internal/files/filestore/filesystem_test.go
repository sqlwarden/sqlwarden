package filestore

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/sqlwarden/internal/assert"
)

func TestFilesystemPutGet(t *testing.T) {
	store, err := NewFilesystem(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	object, err := store.Put(context.Background(), "workspaces/1/private/2/query.sql", strings.NewReader("select 1"))
	if err != nil {
		t.Fatal(err)
	}
	if object.SizeBytes != int64(len("select 1")) || object.ContentHash == "" {
		t.Fatalf("unexpected stored object: %+v", object)
	}

	reader, readObject, err := store.Get(context.Background(), object.Key)
	if err != nil {
		t.Fatal(err)
	}
	defer assert.Close(t, reader)
	content, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "select 1" || readObject.ContentHash != object.ContentHash {
		t.Fatalf("unexpected stored content: %q %+v", content, readObject)
	}
}

func TestFilesystemRejectsTraversalAndSymlinks(t *testing.T) {
	root := t.TempDir()
	store, err := NewFilesystem(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"../outside.sql", "/tmp/outside.sql", "workspaces/../../outside.sql"} {
		if _, err := store.Put(context.Background(), key, strings.NewReader("bad")); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("Put(%q) error = %v, want ErrInvalidKey", key, err)
		}
	}

	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(context.Background(), "link/escape.sql", strings.NewReader("bad")); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("symlink write error = %v, want ErrInvalidKey", err)
	}

	outsideFile := filepath.Join(outside, "outside.sql")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Get(context.Background(), "link/outside.sql"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("symlink read error = %v, want ErrInvalidKey", err)
	}
	if err := store.Delete(context.Background(), "link/outside.sql"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("symlink delete error = %v, want ErrInvalidKey", err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside file was affected: %v", err)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func writeTempPath(t *testing.T, root string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(root, "queries", ".sqlwarden-write-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("temporary files = %v, want one", matches)
	}
	return matches[0]
}

func TestFilesystemPutFailureRemovesTemporaryFile(t *testing.T) {
	root := t.TempDir()
	store, err := NewFilesystem(root)
	if err != nil {
		t.Fatal(err)
	}
	readErr := errors.New("content read failed")
	_, err = store.Put(context.Background(), "queries/report.sql", readerFunc(func([]byte) (int, error) {
		writeTempPath(t, root)
		return 0, readErr
	}))
	if err != readErr {
		t.Fatalf("Put() error = %v, want only the read error", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "queries"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("entries after a failed Put() = %v, want none", entries)
	}
}

func TestFilesystemPutReportsTemporaryFileLeftBehind(t *testing.T) {
	root := t.TempDir()
	store, err := NewFilesystem(root)
	if err != nil {
		t.Fatal(err)
	}
	readErr := errors.New("content read failed")
	_, err = store.Put(context.Background(), "queries/report.sql", readerFunc(func([]byte) (int, error) {
		// A non-empty directory at the temporary path cannot be removed.
		temp := writeTempPath(t, root)
		if err := os.Remove(temp); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(temp, "child"), 0o750); err != nil {
			t.Fatal(err)
		}
		return 0, readErr
	}))
	if !errors.Is(err, readErr) || !errors.Is(err, syscall.ENOTEMPTY) {
		t.Fatalf("Put() error = %v, want the read error and the cleanup error", err)
	}
}

func TestFilesystemDeleteMissingObjectIsIdempotent(t *testing.T) {
	store, err := NewFilesystem(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(context.Background(), "objects/missing.txt"); err != nil {
		t.Fatalf("delete missing object: %v", err)
	}
}

func TestFilesystemPrunesOnlyEmptyDirectories(t *testing.T) {
	root := t.TempDir()
	store, err := NewFilesystem(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(context.Background(), "workspace/old/query.sql", strings.NewReader("select 1")); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(context.Background(), "workspace/old/query.sql"); err != nil {
		t.Fatal(err)
	}
	if err := store.PruneEmptyDirectories(context.Background(), "workspace/old"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "workspace", "old")); !os.IsNotExist(err) {
		t.Fatalf("empty directory should be pruned, stat err=%v", err)
	}

	if _, err := store.Put(context.Background(), "workspace/kept/external.txt", strings.NewReader("external")); err != nil {
		t.Fatal(err)
	}
	if err := store.PruneEmptyDirectories(context.Background(), "workspace/kept"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "workspace", "kept")); err != nil {
		t.Fatalf("non-empty directory should remain: %v", err)
	}
}
