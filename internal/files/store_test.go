package files

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/database"
)

var _ Store = (*database.DB)(nil)

type recordingStore struct {
	Store
	inserted []string
	// contentReads counts reads of content metadata, single or batched.
	contentReads int
}

func (s *recordingStore) CurrentWorkspaceFileContent(ctx context.Context, file database.WorkspaceFile) (database.WorkspaceFileContent, bool, error) {
	s.contentReads++
	return s.Store.CurrentWorkspaceFileContent(ctx, file)
}

func (s *recordingStore) ListWorkspaceFileContents(ctx context.Context, contentIDs []int64) ([]database.WorkspaceFileContent, error) {
	s.contentReads++
	return s.Store.ListWorkspaceFileContents(ctx, contentIDs)
}

func (s *recordingStore) InsertWorkspaceFile(ctx context.Context, file *database.WorkspaceFile) error {
	s.inserted = append(s.inserted, file.Name)
	return s.Store.InsertWorkspaceFile(ctx, file)
}

func TestServiceUsesInjectedStore(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject})
	recorder := &recordingStore{Store: f.db}
	service := New(Deps{
		DB:       recorder,
		Stores:   singleStoreResolver{store: f.store},
		Requirer: f.requirer,
		Config:   Config{StorageMode: StorageModeObject},
	})

	if _, err := service.Create(f.ctx, f.as(f.member), scopedCreateInput(f.privateTree(), CreateInput{Name: "scratch.sql"})); err != nil {
		t.Fatal(err)
	}
	if len(recorder.inserted) != 1 || recorder.inserted[0] != "scratch.sql" {
		t.Fatalf("inserted = %v, want the file written through the injected store", recorder.inserted)
	}
}

func TestListingsReadContentMetadataOnce(t *testing.T) {
	config := Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyVersioned, RevisionKeepLatest: 10}
	f := newServiceFixture(t, config)
	principal, scope := f.as(f.member), f.privateTree()
	create := func(in CreateInput) database.WorkspaceFile {
		t.Helper()
		file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, in))
		if err != nil {
			t.Fatal(err)
		}
		return file
	}
	create(CreateInput{Name: "folder", ObjectType: database.FileObjectTypeFolder})
	empty := create(CreateInput{Name: "empty.sql"})
	want := map[int64]database.WorkspaceFileContent{empty.ID: {}}
	for i := range 3 {
		file := create(CreateInput{Name: strconv.Itoa(i) + ".sql"})
		hash := ""
		// Different version counts and sizes show that each file gets its own
		// current row.
		for version := range i + 1 {
			saved, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: hash, Content: strings.NewReader(strings.Repeat("x", 10*i+version+1))})
			if err != nil {
				t.Fatal(err)
			}
			hash = saved.ContentHash
			want[file.ID] = saved
		}
	}

	recorder := &recordingStore{Store: f.db}
	service := New(Deps{DB: recorder, Stores: singleStoreResolver{store: f.store}, Requirer: f.requirer, Config: config})
	for name, list := range map[string]func() ([]database.WorkspaceFile, error){
		"list": func() ([]database.WorkspaceFile, error) {
			return service.List(f.ctx, principal, ListInput{Scope: scope})
		},
		"recent": func() ([]database.WorkspaceFile, error) {
			return service.Recent(f.ctx, principal, RecentInput{Scope: scope, Limit: 10})
		},
	} {
		t.Run(name, func(t *testing.T) {
			recorder.contentReads = 0
			files, err := list()
			if err != nil {
				t.Fatal(err)
			}
			seen := 0
			for _, file := range files {
				if file.ObjectType != database.FileObjectTypeFile {
					continue
				}
				seen++
				content := want[file.ID]
				if file.ContentHash != content.ContentHash || file.ContentVersion != content.Version || file.SizeBytes != content.SizeBytes {
					t.Fatalf("%s = (%q, %d, %d), want (%q, %d, %d)", file.Name, file.ContentHash, file.ContentVersion, file.SizeBytes, content.ContentHash, content.Version, content.SizeBytes)
				}
			}
			if seen != len(want) {
				t.Fatalf("listed %d files, want %d", seen, len(want))
			}
			if recorder.contentReads != 1 {
				t.Fatalf("content metadata read %d times, want 1", recorder.contentReads)
			}
		})
	}
}

type failingContentStore struct {
	Store
	err error
}

func (s failingContentStore) ListWorkspaceFileContents(context.Context, []int64) ([]database.WorkspaceFileContent, error) {
	return nil, s.err
}

func TestListFailsWhenContentMetadataCannotBeRead(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject})
	principal, scope := f.as(f.member), f.privateTree()
	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "a.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, Content: strings.NewReader("select 1")}); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	service := New(Deps{DB: failingContentStore{Store: f.db, err: boom}, Stores: singleStoreResolver{store: f.store}, Requirer: f.requirer, Config: Config{StorageMode: StorageModeObject}})
	if _, err := service.List(f.ctx, principal, ListInput{Scope: scope}); !errors.Is(err, boom) {
		t.Fatalf("List error = %v, want %v", err, boom)
	}
}
