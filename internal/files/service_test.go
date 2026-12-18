package files

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/access/accesstest"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/filestore"
)

type serviceFixture struct {
	ctx      context.Context
	db       *database.DB
	store    *filestore.Filesystem
	enforcer *fakeEnforcer
	requirer *access.Requirer
	service  *Service
	org      database.Organization
	ws       database.Workspace
	owner    database.Account
	member   database.Account
	other    database.Account
}

func TestWorkspaceStorageSegmentLimitsDerivedSlug(t *testing.T) {
	segment := workspaceStorageSegment(database.Workspace{ID: 42, Name: strings.Repeat("A", 80)})
	if want := "42-" + strings.Repeat("a", 64); segment != want {
		t.Fatalf("workspaceStorageSegment() = %q, want %q", segment, want)
	}
}

type fakeEnforcer struct {
	allowed map[string]bool
	calls   []string
}

type mutableStoreResolver struct {
	active string
	stores map[string]filestore.Store
}

type failingPutStore struct {
	filestore.Store
	err error
}

func (s failingPutStore) Put(context.Context, string, io.Reader) (filestore.StoredObject, error) {
	return filestore.StoredObject{}, s.err
}

func (r *mutableStoreResolver) ActiveBackendID() string {
	return r.active
}

func (r *mutableStoreResolver) Store(_ context.Context, backendID string) (filestore.Store, error) {
	store, ok := r.stores[backendID]
	if !ok {
		return nil, ErrStorageBackendUnavailable
	}
	return store, nil
}

func (e *fakeEnforcer) Can(_ context.Context, accountID, orgID int64, ownerType, resourceType string, resourceID int64, permission string) bool {
	e.calls = append(e.calls, permission+"@"+ownerType+":"+resourceType+":"+strconv.FormatInt(resourceID, 10))
	return e.allowed[permission]
}

func newServiceFixture(t *testing.T, config Config) serviceFixture {
	t.Helper()

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "sqlwarden-files-test.db")
	db, err := database.New("sqlite", dbPath, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.MigrateUp(); err != nil {
		t.Fatal(err)
	}

	store, err := filestore.NewFilesystem(filepath.Join(t.TempDir(), "objects"))
	if err != nil {
		t.Fatal(err)
	}

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	owner := insertTestAccount(t, db, "files-owner-"+suffix+"@example.com", "Files Owner")
	member := insertTestAccount(t, db, "files-member-"+suffix+"@example.com", "Files Member")
	other := insertTestAccount(t, db, "files-other-"+suffix+"@example.com", "Files Other")
	org, err := db.InsertOrg(ctx, "files-"+suffix, "Files Org")
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []database.Account{owner, member, other} {
		if err := db.AddOrgMember(ctx, org.ID, account.ID); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := db.InsertWorkspace(ctx, &org.ID, "org", org.ID, "Main Workspace", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []database.Account{owner, member} {
		if err := db.AddWorkspaceMember(ctx, ws.ID, account.ID, nil); err != nil {
			t.Fatal(err)
		}
	}

	enforcer := &fakeEnforcer{allowed: map[string]bool{}}
	requirer := access.NewRequirer(dbDirectory{db}, policyEvaluator{enforcer})
	service := New(Deps{DB: db, Stores: singleStoreResolver{backendID: config.ActiveStorageBackendID, store: store}, Requirer: requirer, Config: config, Locks: &sync.Map{}})
	return serviceFixture{ctx: ctx, db: db, store: store, enforcer: enforcer, requirer: requirer, service: service, org: org, ws: ws, owner: owner, member: member, other: other}
}

func insertTestAccount(t *testing.T, db *database.DB, email, name string) database.Account {
	t.Helper()
	account, err := db.InsertAccount(context.Background(), email, name, nil)
	if err != nil {
		t.Fatal(err)
	}
	return account
}

func (f serviceFixture) as(account database.Account) access.Principal {
	return accountPrincipal(account.ID)
}

func (f serviceFixture) privateTree() Scope {
	return Scope{OrgID: f.org.ID, WorkspaceID: f.ws.ID, Visibility: database.FileVisibilityPrivate}
}

func (f serviceFixture) sharedTree() Scope {
	return Scope{OrgID: f.org.ID, WorkspaceID: f.ws.ID, Visibility: database.FileVisibilityShared}
}

func TestValidName(t *testing.T) {
	for _, name := range []string{"query.sql", "query with spaces.sql", "data-01.csv"} {
		if !ValidName(name) {
			t.Fatalf("expected %q to be valid", name)
		}
	}
	for _, name := range []string{"", "   ", ".", "..", "nested/path.sql", `nested\path.sql`} {
		if ValidName(name) {
			t.Fatalf("expected %q to be invalid", name)
		}
	}
}

func TestPrivateFilesAreOwnerOnlyAndRequireEffectiveWorkspaceMembership(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})

	file, err := f.service.Create(f.ctx, f.as(f.member), scopedCreateInput(f.privateTree(), CreateInput{Name: "scratch.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	if file.OwnerAccountID == nil || *file.OwnerAccountID != f.member.ID {
		t.Fatalf("private file owner = %v, want %d", file.OwnerAccountID, f.member.ID)
	}

	accesstest.AssertNotFound(t, accesstest.Err(f.service.Get(f.ctx, f.as(f.owner), GetInput{Scope: f.privateTree(), FileID: file.ID})), "owner reading another private file")
	accesstest.AssertForbidden(t, accesstest.Err(f.service.List(f.ctx, f.as(f.other), ListInput{Scope: f.privateTree(), ParentID: nil})), "non-workspace member list")

	teamMember := insertTestAccount(t, f.db, "team-member-"+strconv.FormatInt(time.Now().UnixNano(), 36)+"@example.com", "Team Member")
	if err := f.db.AddOrgMember(f.ctx, f.org.ID, teamMember.ID); err != nil {
		t.Fatal(err)
	}
	team, err := f.db.InsertTeam(f.ctx, f.org.ID, "team-members", "Team Members")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.AddTeamMember(f.ctx, team.ID, teamMember.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.AddWorkspaceTeam(f.ctx, f.ws.ID, team.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Create(f.ctx, f.as(teamMember), scopedCreateInput(f.privateTree(), CreateInput{Name: "team-scratch.sql"})); err != nil {
		t.Fatalf("team-derived workspace member create private file: %v", err)
	}
}

func TestSharedFilesRequireSharedFilePermissions(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.sharedTree()

	accesstest.AssertForbidden(t, accesstest.Err(f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "team.sql"}))), "create without permission")

	f.enforcer.allowed[access.PermWsFileCreate] = true
	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "team.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	if file.OwnerAccountID != nil {
		t.Fatalf("shared file owner = %v, want nil", file.OwnerAccountID)
	}
	accesstest.AssertForbidden(t, accesstest.Err(f.service.Get(f.ctx, principal, GetInput{Scope: scope, FileID: file.ID})), "read without permission")

	f.enforcer.allowed[access.PermWsFileRead] = true
	if _, err := f.service.Get(f.ctx, principal, GetInput{Scope: scope, FileID: file.ID}); err != nil {
		t.Fatalf("read with permission: %v", err)
	}
}

func TestCreateRejectsInvalidObjectsAndParents(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.privateTree()

	if _, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "bad/folder.sql"})); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("invalid name error = %v, want %v", err, ErrInvalidName)
	}
	if _, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "folder", ObjectType: database.FileObjectTypeFolder, MediaType: "text/plain"})); !errors.Is(err, ErrInvalidObjectType) {
		t.Fatalf("folder media error = %v, want %v", err, ErrInvalidObjectType)
	}

	parentFile, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "not-a-folder.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	accesstest.AssertNotFound(t, accesstest.Err(f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "child.sql", ParentID: &parentFile.ID}))), "file parent")

	sharedParent, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "private-folder", ObjectType: database.FileObjectTypeFolder}))
	if err != nil {
		t.Fatal(err)
	}
	f.enforcer.allowed[access.PermWsFileCreate] = true
	accesstest.AssertNotFound(t, accesstest.Err(f.service.Create(f.ctx, f.as(f.member), scopedCreateInput(f.sharedTree(), CreateInput{Name: "wrong-tree.sql", ParentID: &sharedParent.ID}))), "wrong visibility parent")
}

func TestNameCollisionsReturnErrNameConflict(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.privateTree()

	if _, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "taken.sql"})); err != nil {
		t.Fatal(err)
	}
	other, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "other.sql"}))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "taken.sql"})); !errors.Is(err, ErrNameConflict) {
		t.Fatalf("Create() duplicate name error = %v, want %v", err, ErrNameConflict)
	}
	if _, err := f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, other.ID, DuplicateInput{Name: "taken.sql"})); !errors.Is(err, ErrNameConflict) {
		t.Fatalf("Duplicate() duplicate name error = %v, want %v", err, ErrNameConflict)
	}
	taken := "taken.sql"
	if _, err := f.service.Update(f.ctx, principal, scopedUpdateInput(scope, other.ID, UpdateInput{Name: &taken})); !errors.Is(err, ErrNameConflict) {
		t.Fatalf("Update() duplicate name error = %v, want %v", err, ErrNameConflict)
	}
}

func TestDuplicateCopiesCurrentContentIntoIndependentFile(t *testing.T) {
	for _, storageMode := range []string{StorageModeObject, StorageModeFile} {
		t.Run(storageMode, func(t *testing.T) {
			policy := RevisionPolicyDisabled
			if storageMode == StorageModeObject {
				policy = RevisionPolicyVersioned
			}
			f := newServiceFixture(t, Config{StorageMode: storageMode, RevisionPolicy: policy})
			principal, scope := f.as(f.member), f.privateTree()
			folder, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "reports", ObjectType: database.FileObjectTypeFolder}))
			if err != nil {
				t.Fatal(err)
			}
			source, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "source.sql", ParentID: &folder.ID, MediaType: "text/plain", FileKind: "query"}))
			if err != nil {
				t.Fatal(err)
			}
			first, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: source.ID, ExpectedHash: "", Content: strings.NewReader("select 1")})
			if err != nil {
				t.Fatal(err)
			}
			reloaded, found, err := f.db.GetWorkspaceFile(f.ctx, source.ID)
			if err != nil || !found || reloaded.CurrentContentID == nil {
				t.Fatalf("source current content after write: found=%v err=%v file=%+v saved=%+v", found, err, reloaded, first)
			}

			duplicate, err := f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, source.ID, DuplicateInput{Name: "source copy.sql"}))
			if err != nil {
				t.Fatal(err)
			}
			if duplicate.ID == source.ID || duplicate.ParentID == nil || *duplicate.ParentID != folder.ID {
				t.Fatalf("duplicate identity/parent = %+v, source=%+v", duplicate, source)
			}
			if duplicate.MediaType != source.MediaType || duplicate.FileKind != source.FileKind || duplicate.ContentVersion != 1 {
				t.Fatalf("duplicate metadata = %+v, source=%+v", duplicate, source)
			}
			copied := readServiceContent(t, f.service, f.ctx, principal, scope, duplicate.ID)
			if copied != "select 1" {
				t.Fatalf("duplicate content = %q, want select 1", copied)
			}

			if _, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: source.ID, ExpectedHash: first.ContentHash, Content: strings.NewReader("select 2")}); err != nil {
				t.Fatal(err)
			}
			if got := readServiceContent(t, f.service, f.ctx, principal, scope, duplicate.ID); got != "select 1" {
				t.Fatalf("duplicate changed with source: %q", got)
			}

			sourceContents, err := f.db.ListWorkspaceFileSubtreeContents(f.ctx, source.ID)
			if err != nil {
				t.Fatal(err)
			}
			duplicateContents, err := f.db.ListWorkspaceFileSubtreeContents(f.ctx, duplicate.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(duplicateContents) != 1 || duplicateContents[0].Version != 1 {
				t.Fatalf("duplicate content rows = %+v, want one version-1 row", duplicateContents)
			}
			if sourceContents[len(sourceContents)-1].StorageKey == duplicateContents[0].StorageKey {
				t.Fatalf("source and duplicate share storage key %q", duplicateContents[0].StorageKey)
			}
		})
	}
}

func TestDuplicateHandlesEmptyFilesAndRejectsInvalidSourcesOrNames(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.privateTree()
	source, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "empty.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	emptyCopy, err := f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, source.ID, DuplicateInput{Name: "empty copy.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	if emptyCopy.CurrentContentID != nil || emptyCopy.ContentVersion != 0 {
		t.Fatalf("empty duplicate unexpectedly has content: %+v", emptyCopy)
	}

	folder, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "folder", ObjectType: database.FileObjectTypeFolder}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, folder.ID, DuplicateInput{Name: "folder copy"})); !errors.Is(err, ErrFolderDuplicate) {
		t.Fatalf("folder duplicate error = %v, want %v", err, ErrFolderDuplicate)
	}
	if _, err := f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, source.ID, DuplicateInput{Name: "bad/name.sql"})); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("invalid name error = %v, want %v", err, ErrInvalidName)
	}
	if _, err := f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, source.ID, DuplicateInput{Name: "empty.sql"})); err == nil {
		t.Fatal("duplicate with sibling collision succeeded")
	}
	accesstest.AssertNotFound(t, accesstest.Err(f.service.Duplicate(f.ctx, f.as(f.other), scopedDuplicateInput(f.privateTree(), source.ID, DuplicateInput{Name: "stolen.sql"}))), "other user's duplicate")
}

func TestDuplicateRequiresReadAndCreatePermissions(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.sharedTree()
	f.enforcer.allowed[access.PermWsFileCreate] = true
	f.enforcer.allowed[access.PermWsFileRead] = true
	source, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "shared.sql"}))
	if err != nil {
		t.Fatal(err)
	}

	f.enforcer.allowed[access.PermWsFileCreate] = false
	accesstest.AssertForbidden(t, accesstest.Err(f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, source.ID, DuplicateInput{Name: "no-create.sql"}))), "duplicate without create permission")
	f.enforcer.allowed[access.PermWsFileCreate] = true
	f.enforcer.allowed[access.PermWsFileRead] = false
	accesstest.AssertForbidden(t, accesstest.Err(f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, source.ID, DuplicateInput{Name: "no-read.sql"}))), "duplicate without read permission")
}

func TestDuplicateReadsRecordedBackendWritesActiveBackendAndCleansUpFailure(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	archiveRoot, err := filestore.NewFilesystem(filepath.Join(t.TempDir(), "archive"))
	if err != nil {
		t.Fatal(err)
	}
	resolver := &mutableStoreResolver{active: "local", stores: map[string]filestore.Store{"local": f.store, "archive": archiveRoot}}
	f.service = New(Deps{DB: f.db, Stores: resolver, Requirer: f.requirer, Config: Config{StorageMode: StorageModeObject, ActiveStorageBackendID: "local", RevisionPolicy: RevisionPolicyDisabled}, Locks: &sync.Map{}})
	principal, scope := f.as(f.member), f.privateTree()
	source, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "source.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: source.ID, ExpectedHash: "", Content: strings.NewReader("select archived")}); err != nil {
		t.Fatal(err)
	}

	resolver.active = "archive"
	copy, err := f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, source.ID, DuplicateInput{Name: "archive copy.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	content, found, err := f.db.CurrentWorkspaceFileContent(f.ctx, copy)
	if err != nil || !found {
		t.Fatalf("duplicate content found=%v err=%v", found, err)
	}
	if content.StorageBackendID != "archive" {
		t.Fatalf("duplicate backend = %q, want archive", content.StorageBackendID)
	}

	putErr := errors.New("injected put failure")
	resolver.active = "broken"
	resolver.stores["broken"] = failingPutStore{Store: archiveRoot, err: putErr}
	if _, err := f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, source.ID, DuplicateInput{Name: "failed copy.sql"})); !errors.Is(err, putErr) {
		t.Fatalf("failed duplicate error = %v, want %v", err, putErr)
	}
	files, err := f.service.List(f.ctx, principal, ListInput{Scope: scope, ParentID: nil})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Name == "failed copy.sql" {
			t.Fatalf("failed duplicate left metadata: %+v", file)
		}
	}
	count, err := f.db.NewSelect().Table("workspace_files").Where("name = ?", "failed copy.sql").Count(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed duplicate left %d database row(s)", count)
	}
}

func readServiceContent(t *testing.T, service *Service, ctx context.Context, principal access.Principal, scope Scope, fileID int64) string {
	t.Helper()
	result, err := service.ReadContent(ctx, principal, ReadContentInput{Scope: scope, FileID: fileID})
	if err != nil {
		t.Fatal(err)
	}
	defer result.Reader.Close()
	content, err := io.ReadAll(result.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestBrowserReturnsRootBreadcrumbChildrenAndFileMetadata(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.privateTree()

	folder, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "queries", ObjectType: database.FileObjectTypeFolder}))
	if err != nil {
		t.Fatal(err)
	}
	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "scratch.sql", ParentID: &folder.ID, MediaType: "text/plain", FileKind: "query"}))
	if err != nil {
		t.Fatal(err)
	}
	content, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("select 1")})
	if err != nil {
		t.Fatal(err)
	}

	root, err := f.service.Browser(f.ctx, principal, BrowserInput{Scope: scope, FileID: nil})
	if err != nil {
		t.Fatal(err)
	}
	if root.File != nil || len(root.Path) != 0 || len(root.Children) != 1 || root.Children[0].ID != folder.ID {
		t.Fatalf("root browser result = %+v, want root with folder child", root)
	}

	folderView, err := f.service.Browser(f.ctx, principal, BrowserInput{Scope: scope, FileID: &folder.ID})
	if err != nil {
		t.Fatal(err)
	}
	if folderView.File == nil || folderView.File.ID != folder.ID || len(folderView.Path) != 1 || folderView.Path[0].Name != "queries" {
		t.Fatalf("folder browser path = %+v file=%+v", folderView.Path, folderView.File)
	}
	if len(folderView.Children) != 1 || folderView.Children[0].ID != file.ID || folderView.Children[0].ContentHash != content.ContentHash {
		t.Fatalf("folder children = %+v, want enriched file child", folderView.Children)
	}

	fileView, err := f.service.Browser(f.ctx, principal, BrowserInput{Scope: scope, FileID: &file.ID})
	if err != nil {
		t.Fatal(err)
	}
	if fileView.File == nil || fileView.File.ID != file.ID || fileView.File.ContentVersion != 1 || fileView.File.SizeBytes != int64(len("select 1")) {
		t.Fatalf("file browser metadata = %+v", fileView.File)
	}
	if len(fileView.Path) != 2 || fileView.Path[0].Name != "queries" || fileView.Path[1].Name != "scratch.sql" {
		t.Fatalf("file path = %+v, want queries/scratch.sql", fileView.Path)
	}
	if len(fileView.Children) != 0 {
		t.Fatalf("file children = %+v, want none", fileView.Children)
	}
}

func TestRecentReturnsOnlyAuthorizedOpenableFiles(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.privateTree()

	if _, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "folder", ObjectType: database.FileObjectTypeFolder})); err != nil {
		t.Fatal(err)
	}
	oldFile, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "old.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	oldContent, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: oldFile.ID, ExpectedHash: "", Content: strings.NewReader("select old")})
	if err != nil {
		t.Fatal(err)
	}
	newFile, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "new.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: newFile.ID, ExpectedHash: "", Content: strings.NewReader("select new")}); err != nil {
		t.Fatal(err)
	}

	recent, err := f.service.Recent(f.ctx, principal, RecentInput{Scope: scope, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 2 || recent[0].ID != newFile.ID || recent[1].ID != oldFile.ID {
		t.Fatalf("recent files = %+v, want new then old", recent)
	}
	if recent[1].ContentHash != oldContent.ContentHash || recent[1].ContentVersion != 1 {
		t.Fatalf("recent file content metadata = %+v", recent[1])
	}

	otherRecent, err := f.service.Recent(f.ctx, f.as(f.owner), RecentInput{Scope: f.privateTree(), Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(otherRecent) != 0 {
		t.Fatalf("recent files for another private owner = %+v, want none", otherRecent)
	}
}

func TestObjectStoreVersionsTextFilesAndKeepsKeysStableOnRename(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyVersioned, RevisionKeepLatest: 10})
	principal, scope := f.as(f.member), f.privateTree()

	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "scratch.sql", MediaType: "text/plain", FileKind: "query"}))
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("select 1")})
	if err != nil {
		t.Fatal(err)
	}
	if first.Version != 1 || !strings.HasSuffix(first.StorageKey, "/versions/1") {
		t.Fatalf("first version/key = %d/%q, want version 1 under versions/1", first.Version, first.StorageKey)
	}

	renamed := "renamed.sql"
	if _, err := f.service.Update(f.ctx, principal, scopedUpdateInput(scope, file.ID, UpdateInput{Name: &renamed})); err != nil {
		t.Fatal(err)
	}
	second, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: first.ContentHash, Content: strings.NewReader("select 2")})
	if err != nil {
		t.Fatal(err)
	}
	if second.Version != 2 || !strings.HasSuffix(second.StorageKey, "/versions/2") {
		t.Fatalf("second version/key = %d/%q, want version 2 under versions/2", second.Version, second.StorageKey)
	}
	if !strings.Contains(second.StorageKey, "/"+strconv.FormatInt(file.ID, 10)+"/") || strings.Contains(second.StorageKey, "renamed.sql") {
		t.Fatalf("object-store key %q should be opaque and file-id based", second.StorageKey)
	}

	result, err := f.service.ReadContent(f.ctx, principal, ReadContentInput{Scope: scope, FileID: file.ID})
	if err != nil {
		t.Fatal(err)
	}
	defer result.Reader.Close()
	body, err := io.ReadAll(result.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "select 2" {
		t.Fatalf("content = %q, want select 2", string(body))
	}
}

func TestObjectStoreRevisionRetentionPrunesOldMetadataAndObjects(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyVersioned, RevisionKeepLatest: 2})
	principal, scope := f.as(f.member), f.privateTree()

	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "scratch.sql", MediaType: "text/plain", FileKind: "query"}))
	if err != nil {
		t.Fatal(err)
	}

	var versions []database.WorkspaceFileContent
	expectedHash := ""
	for i := 1; i <= 5; i++ {
		content, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: expectedHash, Content: strings.NewReader("select " + strconv.Itoa(i))})
		if err != nil {
			t.Fatal(err)
		}
		versions = append(versions, content)
		expectedHash = content.ContentHash
	}

	contents, err := f.db.ListWorkspaceFileSubtreeContents(f.ctx, file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(contents) != 5 {
		t.Fatalf("content rows before reaper = %d, want all 5 still present", len(contents))
	}
	queued, err := f.db.ListWorkspaceFileContentDeletionBatch(f.ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 2 {
		t.Fatalf("queued deletions = %d, want 2", len(queued))
	}

	processed, err := f.service.ReapContentDeletionsOnce(f.ctx, 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if processed != 2 {
		t.Fatalf("processed deletions = %d, want 2", processed)
	}

	contents, err = f.db.ListWorkspaceFileSubtreeContents(f.ctx, file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(contents) != 3 {
		t.Fatalf("retained content rows after reaper = %d, want current plus 2 older", len(contents))
	}
	retained := map[int64]bool{}
	for _, content := range contents {
		retained[content.ID] = true
	}
	for _, version := range []database.WorkspaceFileContent{versions[2], versions[3], versions[4]} {
		if !retained[version.ID] {
			t.Fatalf("expected version %d to be retained; retained=%+v", version.Version, contents)
		}
		if reader, _, err := f.store.Get(f.ctx, version.StorageKey); err != nil {
			t.Fatalf("retained version %d object missing: %v", version.Version, err)
		} else {
			reader.Close()
		}
	}
	for _, version := range []database.WorkspaceFileContent{versions[0], versions[1]} {
		if retained[version.ID] {
			t.Fatalf("expected version %d metadata to be pruned", version.Version)
		}
		if _, _, err := f.store.Get(f.ctx, version.StorageKey); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("pruned version %d get err = %v, want %v", version.Version, err, os.ErrNotExist)
		}
	}
}

func TestObjectStoreRevisionRetentionKeepLatestZeroKeepsOnlyCurrent(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyVersioned, RevisionKeepLatest: 0})
	principal, scope := f.as(f.member), f.privateTree()

	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "scratch.sql", MediaType: "text/plain", FileKind: "query"}))
	if err != nil {
		t.Fatal(err)
	}

	first, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("select 1")})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: first.ContentHash, Content: strings.NewReader("select 2")})
	if err != nil {
		t.Fatal(err)
	}

	contents, err := f.db.ListWorkspaceFileSubtreeContents(f.ctx, file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(contents) != 2 {
		t.Fatalf("content rows before reaper = %+v, want both versions", contents)
	}
	processed, err := f.service.ReapContentDeletionsOnce(f.ctx, 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 {
		t.Fatalf("processed deletions = %d, want 1", processed)
	}
	contents, err = f.db.ListWorkspaceFileSubtreeContents(f.ctx, file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(contents) != 1 || contents[0].ID != second.ID {
		t.Fatalf("retained content rows after reaper = %+v, want only current", contents)
	}
	if _, _, err := f.store.Get(f.ctx, first.StorageKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old object get err = %v, want %v", err, os.ErrNotExist)
	}
}

func TestContentReadsUseSavedBackendAndWritesUseActiveBackend(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, ActiveStorageBackendID: "local", RevisionPolicy: RevisionPolicyVersioned, RevisionKeepLatest: 10})
	archive, err := filestore.NewFilesystem(filepath.Join(t.TempDir(), "archive"))
	if err != nil {
		t.Fatal(err)
	}
	resolver := &mutableStoreResolver{
		active: "local",
		stores: map[string]filestore.Store{
			"local":   f.store,
			"archive": archive,
		},
	}
	f.service = New(Deps{DB: f.db, Stores: resolver, Requirer: f.requirer, Config: Config{StorageMode: StorageModeObject, ActiveStorageBackendID: "local", RevisionPolicy: RevisionPolicyVersioned, RevisionKeepLatest: 10}, Locks: &sync.Map{}})
	principal, scope := f.as(f.member), f.privateTree()

	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "scratch.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("local copy")})
	if err != nil {
		t.Fatal(err)
	}
	if first.StorageBackendID != "local" {
		t.Fatalf("first storage backend = %q, want local", first.StorageBackendID)
	}

	resolver.active = "archive"
	readFirst, err := f.service.ReadContent(f.ctx, principal, ReadContentInput{Scope: scope, FileID: file.ID})
	if err != nil {
		t.Fatal(err)
	}
	firstBody, err := io.ReadAll(readFirst.Reader)
	readFirst.Reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(firstBody) != "local copy" {
		t.Fatalf("read after active backend switch = %q, want local copy", string(firstBody))
	}

	second, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: first.ContentHash, Content: strings.NewReader("archive copy")})
	if err != nil {
		t.Fatal(err)
	}
	if second.StorageBackendID != "archive" {
		t.Fatalf("second storage backend = %q, want archive", second.StorageBackendID)
	}
	if _, _, err := f.store.Get(f.ctx, second.StorageKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second content should not be in local store, err=%v", err)
	}
	if reader, _, err := archive.Get(f.ctx, second.StorageKey); err != nil {
		t.Fatalf("second content missing from archive: %v", err)
	} else {
		reader.Close()
	}
}

func TestReadContentFailsWhenSavedBackendIsUnavailable(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, ActiveStorageBackendID: "local", RevisionPolicy: RevisionPolicyDisabled})
	resolver := &mutableStoreResolver{active: "local", stores: map[string]filestore.Store{"local": f.store}}
	f.service = New(Deps{DB: f.db, Stores: resolver, Requirer: f.requirer, Config: Config{StorageMode: StorageModeObject, ActiveStorageBackendID: "local", RevisionPolicy: RevisionPolicyDisabled}, Locks: &sync.Map{}})
	principal, scope := f.as(f.member), f.privateTree()

	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "scratch.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	content, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("content")})
	if err != nil {
		t.Fatal(err)
	}
	delete(resolver.stores, content.StorageBackendID)

	if _, err := f.service.ReadContent(f.ctx, principal, ReadContentInput{Scope: scope, FileID: file.ID}); !errors.Is(err, ErrStorageBackendUnavailable) {
		t.Fatalf("read missing backend error = %v, want %v", err, ErrStorageBackendUnavailable)
	}
}

func TestDeleteFailsBeforeTombstoneWhenSavedBackendIsUnavailable(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, ActiveStorageBackendID: "local", RevisionPolicy: RevisionPolicyDisabled})
	resolver := &mutableStoreResolver{active: "local", stores: map[string]filestore.Store{"local": f.store}}
	f.service = New(Deps{DB: f.db, Stores: resolver, Requirer: f.requirer, Config: Config{StorageMode: StorageModeObject, ActiveStorageBackendID: "local", RevisionPolicy: RevisionPolicyDisabled}, Locks: &sync.Map{}})
	principal, scope := f.as(f.member), f.privateTree()

	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "scratch.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	content, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("content")})
	if err != nil {
		t.Fatal(err)
	}
	delete(resolver.stores, content.StorageBackendID)

	if err := f.service.Delete(f.ctx, principal, DeleteInput{Scope: scope, FileID: file.ID}); !errors.Is(err, ErrStorageBackendUnavailable) {
		t.Fatalf("delete missing backend error = %v, want %v", err, ErrStorageBackendUnavailable)
	}
	if _, found, err := f.db.GetWorkspaceFile(f.ctx, file.ID); err != nil || !found {
		t.Fatalf("file should not be tombstoned when backend is missing: found=%v err=%v", found, err)
	}
}

func TestWriteContentRequiresCurrentHashAndRejectsFolders(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.privateTree()

	folder, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "folder", ObjectType: database.FileObjectTypeFolder}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: folder.ID, ExpectedHash: "", Content: strings.NewReader("nope")}); !errors.Is(err, ErrFolderContent) {
		t.Fatalf("folder write error = %v, want %v", err, ErrFolderContent)
	}

	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "scratch.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("select 1")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("select 2")}); !errors.Is(err, ErrPreconditionRequired) {
		t.Fatalf("missing if-match error = %v, want %v", err, ErrPreconditionRequired)
	}
	if _, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "wrong", Content: strings.NewReader("select 2")}); !errors.Is(err, ErrStaleContent) {
		t.Fatalf("stale if-match error = %v, want %v", err, ErrStaleContent)
	}
	if _, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: first.ContentHash, Content: strings.NewReader("select 2")}); err != nil {
		t.Fatalf("matching if-match write: %v", err)
	}
}

func TestWorkspaceDirectoryRelocatesContentAndPrunesOldPath(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeFile, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.privateTree()

	folder, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "reports", ObjectType: database.FileObjectTypeFolder}))
	if err != nil {
		t.Fatal(err)
	}
	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "daily.sql", ParentID: &folder.ID}))
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("select count(*)")})
	if err != nil {
		t.Fatal(err)
	}
	if reader, _, err := f.store.Get(f.ctx, first.StorageKey); err != nil {
		t.Fatalf("stored visible file missing before rename: %v", err)
	} else {
		reader.Close()
	}

	renamedFolder := "renamed-reports"
	if _, err := f.service.Update(f.ctx, principal, scopedUpdateInput(scope, folder.ID, UpdateInput{Name: &renamedFolder})); err != nil {
		t.Fatal(err)
	}
	currentFile, found, err := f.db.GetWorkspaceFile(f.ctx, file.ID)
	if err != nil || !found {
		t.Fatalf("get child after rename found=%v err=%v", found, err)
	}
	current, found, err := f.db.CurrentWorkspaceFileContent(f.ctx, currentFile)
	if err != nil || !found {
		t.Fatalf("current content after rename found=%v err=%v", found, err)
	}
	wantSuffix := "organizations/" + f.org.Slug + "/workspaces/" + workspaceStorageSegment(f.ws) + "/my-files/" + strconv.FormatInt(f.member.ID, 10) + "/renamed-reports/daily.sql"
	if current.StorageKey != wantSuffix {
		t.Fatalf("storage key = %q, want %q", current.StorageKey, wantSuffix)
	}
	if _, _, err := f.store.Get(f.ctx, first.StorageKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old key get error = %v, want %v", err, os.ErrNotExist)
	}
	if _, err := os.Stat(filepath.Join(f.store.Root(), filepath.FromSlash("organizations/"+f.org.Slug+"/workspaces/"+workspaceStorageSegment(f.ws)+"/my-files/"+strconv.FormatInt(f.member.ID, 10)+"/reports"))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old directory stat error = %v, want %v", err, os.ErrNotExist)
	}
}

func TestWorkspaceDirectoryRejectsMoveCyclesAndStorageCollisions(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeFile, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.privateTree()

	parent, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "parent", ObjectType: database.FileObjectTypeFolder}))
	if err != nil {
		t.Fatal(err)
	}
	child, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "child", ParentID: &parent.ID, ObjectType: database.FileObjectTypeFolder}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Update(f.ctx, principal, scopedUpdateInput(scope, parent.ID, UpdateInput{ParentID: &child.ID, ParentIDSet: true})); !errors.Is(err, ErrMoveCycle) {
		t.Fatalf("move cycle error = %v, want %v", err, ErrMoveCycle)
	}
	if _, err := f.service.Update(f.ctx, principal, scopedUpdateInput(scope, parent.ID, UpdateInput{})); !errors.Is(err, ErrMissingUpdate) {
		t.Fatalf("missing update error = %v, want %v", err, ErrMissingUpdate)
	}

	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "collision.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	content, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("select 1")})
	if err != nil {
		t.Fatal(err)
	}
	newName := "collision-renamed.sql"
	collisionKey := strings.TrimSuffix(content.StorageKey, "collision.sql") + newName
	if _, err := f.store.Put(f.ctx, collisionKey, strings.NewReader("untracked")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Update(f.ctx, principal, scopedUpdateInput(scope, file.ID, UpdateInput{Name: &newName})); !errors.Is(err, ErrStorageDestinationExists) {
		t.Fatalf("storage collision error = %v, want %v", err, ErrStorageDestinationExists)
	}
}

func TestDeleteRemovesMetadataTreeAndStoredContent(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	principal, scope := f.as(f.member), f.privateTree()

	folder, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "folder", ObjectType: database.FileObjectTypeFolder}))
	if err != nil {
		t.Fatal(err)
	}
	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "query.sql", ParentID: &folder.ID}))
	if err != nil {
		t.Fatal(err)
	}
	content, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("select 1")})
	if err != nil {
		t.Fatal(err)
	}

	if err := f.service.Delete(f.ctx, principal, DeleteInput{Scope: scope, FileID: folder.ID}); err != nil {
		t.Fatal(err)
	}
	accesstest.AssertNotFound(t, accesstest.Err(f.service.Get(f.ctx, principal, GetInput{Scope: scope, FileID: file.ID})), "get deleted child")
	if _, _, err := f.store.Get(f.ctx, content.StorageKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stored content get error = %v, want %v", err, os.ErrNotExist)
	}
}

type fixedRevisions struct {
	revisions Revisions
	got       []access.Workspace
}

func (r *fixedRevisions) WorkspaceRevisions(_ context.Context, ws access.Workspace) (Revisions, error) {
	r.got = append(r.got, ws)
	return r.revisions, nil
}

func TestContentWritesFollowTheWorkspaceRevisionSource(t *testing.T) {
	f := newServiceFixture(t, Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled})
	source := &fixedRevisions{revisions: Revisions{Policy: RevisionPolicyVersioned, KeepLatest: 5}}
	f.service = New(Deps{
		DB:        f.db,
		Stores:    singleStoreResolver{backendID: database.DefaultFileStorageBackendID, store: f.store},
		Requirer:  f.requirer,
		Revisions: source,
		Config:    Config{StorageMode: StorageModeObject, RevisionPolicy: RevisionPolicyDisabled},
		Locks:     &sync.Map{},
	})
	principal, scope := f.as(f.member), f.privateTree()

	file, err := f.service.Create(f.ctx, principal, scopedCreateInput(scope, CreateInput{Name: "scratch.sql", MediaType: "text/plain", FileKind: "query"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(source.got) != 0 {
		t.Fatalf("create consulted the revision source %d times", len(source.got))
	}
	saved, err := f.service.WriteContent(f.ctx, principal, WriteContentInput{Scope: scope, FileID: file.ID, ExpectedHash: "", Content: strings.NewReader("select 1")})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Version != 1 || !strings.HasSuffix(saved.StorageKey, "/versions/1") {
		t.Fatalf("version/key = %d/%q, want the workspace policy's versions/1", saved.Version, saved.StorageKey)
	}
	if len(source.got) != 1 || source.got[0].ID != f.ws.ID {
		t.Fatalf("revision source calls = %+v, want one for workspace %d", source.got, f.ws.ID)
	}

	duplicate, err := f.service.Duplicate(f.ctx, principal, scopedDuplicateInput(scope, file.ID, DuplicateInput{Name: "copy.sql"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(source.got) != 2 {
		t.Fatalf("duplicate did not consult the revision source: %+v", source.got)
	}
	if duplicate.ID == file.ID {
		t.Fatal("duplicate returned the source file")
	}
}
