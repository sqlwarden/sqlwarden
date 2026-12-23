package files

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/files/filestore"
)

// The storage modes and revision policies a Config accepts.
const (
	StorageModeFile         = "file"
	StorageModeObject       = "object"
	RevisionPolicyDisabled  = "disabled"
	RevisionPolicyVersioned = "versioned"
)

// Errors the service returns for callers to match with errors.Is.
var (
	ErrForbidden                 = access.ErrForbidden
	ErrNotFound                  = access.ErrNotFound
	ErrStorageBackendUnavailable = errors.New("workspace file storage backend is unavailable")
	ErrInvalidName               = errors.New("workspace file name is invalid")
	ErrInvalidObjectType         = errors.New("workspace file object type is invalid")
	ErrInvalidParent             = errors.New("workspace file parent is invalid")
	ErrMoveCycle                 = errors.New("workspace file cannot be moved into itself or its descendant")
	ErrMissingUpdate             = errors.New("workspace file update requires name or parent_id")
	ErrFolderContent             = errors.New("folder content cannot be read or updated")
	ErrFolderDuplicate           = errors.New("folders cannot be duplicated")
	ErrPreconditionRequired      = errors.New("if-match is required when updating existing file content")
	ErrStaleContent              = errors.New("workspace file content is stale")
	ErrStorageDestinationExists  = errors.New("workspace file destination exists")
	ErrInvalidSearchQuery        = errors.New("workspace file search query is invalid")
	ErrNameConflict              = errors.New("workspace file name is already used in this folder")
)

// File is a workspace file or folder.
type File = database.WorkspaceFile

// Visibility selects a workspace file tree.
const (
	VisibilityPrivate = database.FileVisibilityPrivate
	VisibilityShared  = database.FileVisibilityShared
)

// IsInvalidParent reports whether err is a parent violation, whether the
// service rejected it or the store detected it inside its write transaction.
func IsInvalidParent(err error) bool {
	return errors.Is(err, ErrInvalidParent) || errors.Is(err, database.ErrInvalidWorkspaceFileParent)
}

// IsMoveCycle reports whether err is a move into the moved folder's own
// subtree, whether the service rejected it or the store detected it.
func IsMoveCycle(err error) bool {
	return errors.Is(err, ErrMoveCycle) || errors.Is(err, database.ErrWorkspaceFileMoveCycle)
}

// Config controls logical workspace-file storage behavior. The byte backend is
// still selected by the injected filestore.Store. RevisionPolicy and
// RevisionKeepLatest apply when Deps.Revisions is nil.
type Config struct {
	StorageMode            string
	ActiveStorageBackendID string
	RevisionPolicy         string
	RevisionKeepLatest     int
}

// StoreResolver resolves configured storage backends by their stable backend ID.
type StoreResolver interface {
	// ActiveBackendID returns the backend that new content is written to.
	ActiveBackendID() string
	// Store returns the backend with the given id, or an error that matches
	// ErrStorageBackendUnavailable when it is not configured.
	Store(ctx context.Context, backendID string) (filestore.Store, error)
}

type singleStoreResolver struct {
	backendID string
	store     filestore.Store
}

// ActiveBackendID implements [StoreResolver].
func (r singleStoreResolver) ActiveBackendID() string {
	if r.backendID == "" {
		return database.DefaultFileStorageBackendID
	}
	return r.backendID
}

// Store implements [StoreResolver]. An empty id selects the active backend.
func (r singleStoreResolver) Store(_ context.Context, backendID string) (filestore.Store, error) {
	if backendID == "" {
		backendID = r.ActiveBackendID()
	}
	if backendID != r.ActiveBackendID() || r.store == nil {
		return nil, ErrStorageBackendUnavailable
	}
	return r.store, nil
}

// Scope identifies the organization, workspace, and file tree for one
// workspace-file operation. The caller supplies only identifiers; the service
// resolves and authorizes them against the acting principal.
type Scope struct {
	OrgID       int64
	WorkspaceID int64
	Visibility  string
}

// treeScope is a Scope after the organization and workspace were resolved and
// authorized for the acting account.
type treeScope struct {
	Principal  access.Principal
	AccountID  int64
	OrgID      int64
	OrgSlug    string
	Workspace  database.Workspace
	Visibility string
}

// CreateInput is the validated domain input for creating files or folders.
type CreateInput struct {
	Scope      Scope
	Name       string
	ObjectType string
	ParentID   *int64
	MediaType  string
	FileKind   string
}

// UpdateInput is the domain input for renaming or moving a file/folder.
type UpdateInput struct {
	Scope       Scope
	FileID      int64
	Name        *string
	ParentID    *int64
	ParentIDSet bool
}

// DuplicateInput is the domain input for copying a file beside its source.
type DuplicateInput struct {
	Scope  Scope
	FileID int64
	Name   string
}

// ReadContentResult contains an opened content reader and its current metadata.
type ReadContentResult struct {
	File   database.WorkspaceFile
	Object filestore.StoredObject
	Reader io.ReadCloser
}

// PathSegment is one breadcrumb entry for a workspace file browser location.
type PathSegment struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	ObjectType string `json:"object_type"`
}

// BrowserResult is the editor-oriented snapshot for a file tree location. A nil
// File means the browser is at the tree root.
type BrowserResult struct {
	File     *database.WorkspaceFile  `json:"file"`
	Path     []PathSegment            `json:"path"`
	Children []database.WorkspaceFile `json:"children"`
}

// Revisions is a workspace's effective content-revision policy.
type Revisions struct {
	Policy     string
	KeepLatest int
}

// RevisionSource resolves the effective content-revision policy of a
// workspace, which organization settings can override.
type RevisionSource interface {
	// WorkspaceRevisions returns the policy in effect now for ws.
	WorkspaceRevisions(ctx context.Context, ws access.Workspace) (Revisions, error)
}

// Deps are the collaborators of a Service. Audit, Logger, and Revisions are
// optional.
type Deps struct {
	DB        Store
	Stores    StoreResolver
	Requirer  *access.Requirer
	Revisions RevisionSource
	Audit     audit.Writer
	Logger    *slog.Logger
	Config    Config
	Locks     *sync.Map
}

// Service owns workspace-file authorization, metadata mutations, storage-key
// planning, and content IO orchestration.
type Service struct {
	db        Store
	stores    StoreResolver
	requirer  *access.Requirer
	revisions RevisionSource
	audit     audit.Writer
	logger    *slog.Logger
	config    Config
	locks     *sync.Map
}

// New creates a workspace-file service that can read content from any
// configured backend and write new content to the active backend.
func New(deps Deps) *Service {
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	if deps.Locks == nil {
		deps.Locks = &sync.Map{}
	}
	if deps.Config.ActiveStorageBackendID == "" {
		deps.Config.ActiveStorageBackendID = database.DefaultFileStorageBackendID
	}
	return &Service{
		db:        deps.DB,
		stores:    deps.Stores,
		requirer:  deps.Requirer,
		revisions: deps.Revisions,
		audit:     deps.Audit,
		logger:    deps.Logger,
		config:    deps.Config,
		locks:     deps.Locks,
	}
}

// resolve authorizes the principal against the scope's organization and
// workspace and returns the tree the file rules then apply to. Only org-owned
// workspaces resolve.
func (s *Service) resolve(ctx context.Context, p access.Principal, scope Scope) (treeScope, error) {
	if s.requirer == nil {
		return treeScope{}, ErrForbidden
	}
	ws, err := s.requirer.Workspace(ctx, p, scope.OrgID, scope.WorkspaceID, "")
	if err != nil {
		return treeScope{}, err
	}
	tree := treeScope{
		Principal: p,
		AccountID: p.Subject.ID,
		OrgID:     scope.OrgID,
		Workspace: database.Workspace{
			ID:        ws.ID,
			OrgID:     ws.OrgID,
			OwnerType: ws.OwnerType,
			OwnerID:   ws.OwnerID,
			Name:      ws.Name,
		},
		Visibility: scope.Visibility,
	}
	if s.config.StorageMode == StorageModeFile {
		org, err := s.requirer.Org(ctx, p, scope.OrgID)
		if err != nil {
			return treeScope{}, err
		}
		tree.OrgSlug = org.Slug
	}
	return tree, nil
}

// ListInput names a folder to list. A nil ParentID lists the root of the tree.
type ListInput struct {
	Scope    Scope
	ParentID *int64
}

// List returns direct children from the requested private or shared file tree.
func (s *Service) List(ctx context.Context, p access.Principal, in ListInput) ([]database.WorkspaceFile, error) {
	req := in.Scope
	parentID := in.ParentID

	scope, err := s.resolve(ctx, p, req)
	if err != nil {
		return nil, err
	}
	ownerID, err := s.authorizeTree(ctx, scope, access.PermWsFileRead)
	if err != nil {
		return nil, err
	}
	if parentID != nil {
		if err := s.validateParent(ctx, scope, *parentID, ownerID); err != nil {
			return nil, err
		}
	}
	files, err := s.db.ListWorkspaceFiles(ctx, scope.Workspace.ID, scope.Visibility, ownerID, parentID)
	if err != nil {
		return nil, err
	}
	if err := s.enrichFilesWithCurrentContent(ctx, files); err != nil {
		return nil, err
	}
	return files, nil
}

// BrowserInput names a file or folder to open in the browser. A nil FileID
// opens the root of the tree.
type BrowserInput struct {
	Scope  Scope
	FileID *int64
}

// Browser returns the current node, breadcrumb path, and direct children for an
// Editor file browser location. A nil fileID represents the file-tree root.
func (s *Service) Browser(ctx context.Context, p access.Principal, in BrowserInput) (BrowserResult, error) {
	scope := in.Scope
	fileID := in.FileID

	if fileID == nil {
		children, err := s.List(ctx, p, ListInput{Scope: scope})
		if err != nil {
			return BrowserResult{}, err
		}
		return BrowserResult{Path: []PathSegment{}, Children: children}, nil
	}

	file, err := s.Get(ctx, p, GetInput{Scope: scope, FileID: *fileID})
	if err != nil {
		return BrowserResult{}, err
	}
	path, err := s.pathSegments(ctx, file)
	if err != nil {
		return BrowserResult{}, err
	}
	children := []database.WorkspaceFile{}
	if file.ObjectType == database.FileObjectTypeFolder {
		children, err = s.List(ctx, p, ListInput{Scope: scope, ParentID: &file.ID})
		if err != nil {
			return BrowserResult{}, err
		}
	}
	return BrowserResult{File: &file, Path: path, Children: children}, nil
}

// RecentInput asks for the most recently updated files of a tree.
type RecentInput struct {
	Scope Scope
	Limit int
}

// Recent returns recently updated files from the authorized private or shared
// file tree. It excludes folders because editor recent entries must be openable.
func (s *Service) Recent(ctx context.Context, p access.Principal, in RecentInput) ([]database.WorkspaceFile, error) {
	req := in.Scope
	limit := in.Limit

	scope, err := s.resolve(ctx, p, req)
	if err != nil {
		return nil, err
	}
	ownerID, err := s.authorizeTree(ctx, scope, access.PermWsFileRead)
	if err != nil {
		return nil, err
	}
	files, err := s.db.ListRecentWorkspaceFiles(ctx, scope.Workspace.ID, scope.Visibility, ownerID, limit)
	if err != nil {
		return nil, err
	}
	if err := s.enrichFilesWithCurrentContent(ctx, files); err != nil {
		return nil, err
	}
	return files, nil
}

// Create inserts a file or folder in the requested private or shared file tree.
func (s *Service) Create(ctx context.Context, p access.Principal, in CreateInput) (database.WorkspaceFile, error) {
	input := in
	req := in.Scope

	scope, err := s.resolve(ctx, p, req)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	if input.ObjectType == "" {
		input.ObjectType = database.FileObjectTypeFile
	}
	input.Name = strings.TrimSpace(input.Name)
	input.MediaType = strings.TrimSpace(input.MediaType)
	input.FileKind = strings.TrimSpace(input.FileKind)
	if !ValidName(input.Name) {
		return database.WorkspaceFile{}, ErrInvalidName
	}
	if input.ObjectType != database.FileObjectTypeFile && input.ObjectType != database.FileObjectTypeFolder {
		return database.WorkspaceFile{}, ErrInvalidObjectType
	}
	if input.ObjectType == database.FileObjectTypeFolder && (input.MediaType != "" || input.FileKind != "") {
		return database.WorkspaceFile{}, ErrInvalidObjectType
	}
	ownerID, err := s.authorizeTree(ctx, scope, access.PermWsFileCreate)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	if input.ParentID != nil {
		if err := s.validateParent(ctx, scope, *input.ParentID, ownerID); err != nil {
			return database.WorkspaceFile{}, err
		}
	}
	file := database.WorkspaceFile{
		WorkspaceID:    scope.Workspace.ID,
		ParentID:       input.ParentID,
		Visibility:     scope.Visibility,
		OwnerAccountID: ownerID,
		ObjectType:     input.ObjectType,
		Name:           input.Name,
		MediaType:      input.MediaType,
		FileKind:       input.FileKind,
		CreatedBy:      scope.AccountID,
		UpdatedBy:      scope.AccountID,
	}
	if err := s.db.InsertWorkspaceFile(ctx, &file); err != nil {
		return database.WorkspaceFile{}, nameConflict(err)
	}
	return file, nil
}

// GetInput names a file or folder of a tree.
type GetInput struct {
	Scope  Scope
	FileID int64
}

// Get returns metadata for one authorized file/folder and enriches it with
// current content metadata when the node is a file with content.
func (s *Service) Get(ctx context.Context, p access.Principal, in GetInput) (database.WorkspaceFile, error) {
	req := in.Scope
	fileID := in.FileID

	scope, err := s.resolve(ctx, p, req)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	file, err := s.authorizedFile(ctx, scope, access.PermWsFileRead, fileID)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	if err := s.enrichFileWithCurrentContent(ctx, &file); err != nil {
		return database.WorkspaceFile{}, err
	}
	return file, nil
}

// Update renames and/or moves an authorized file/folder and keeps file-mode
// storage paths in sync when that mode is active.
func (s *Service) Update(ctx context.Context, p access.Principal, in UpdateInput) (database.WorkspaceFile, error) {
	req := in.Scope
	fileID := in.FileID

	scope, err := s.resolve(ctx, p, req)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	lock := s.workspaceLock(scope.Workspace.ID)
	lock.Lock()
	defer lock.Unlock()

	file, err := s.authorizedFile(ctx, scope, access.PermWsFileWrite, fileID)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	updated, err := s.planLocation(ctx, scope, file, in)
	if err != nil {
		return database.WorkspaceFile{}, err
	}

	planner := s.planner()
	relocations, err := planner.Relocations(ctx, s, scope, file, updated)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	if err := s.stageRelocations(ctx, relocations); err != nil {
		return database.WorkspaceFile{}, err
	}
	storageKeys := make(map[int64]string, len(relocations))
	for _, relocation := range relocations {
		storageKeys[relocation.contentID] = relocation.newKey
	}
	saved, err := s.db.UpdateWorkspaceFileLocation(ctx, updated, scope.AccountID, storageKeys)
	if err != nil {
		s.rollbackRelocations(ctx, relocations)
		return database.WorkspaceFile{}, locationError(err)
	}
	s.finishRelocations(ctx, planner, scope, file, relocations)
	if err := s.enrichFileWithCurrentContent(ctx, &saved); err != nil {
		return database.WorkspaceFile{}, err
	}
	return saved, nil
}

// planLocation applies the requested name and parent to file and checks the
// result. The caller holds the workspace lock.
func (s *Service) planLocation(ctx context.Context, scope treeScope, file database.WorkspaceFile, in UpdateInput) (database.WorkspaceFile, error) {
	if in.Name == nil && !in.ParentIDSet {
		return database.WorkspaceFile{}, ErrMissingUpdate
	}
	updated := file
	if in.Name != nil {
		updated.Name = strings.TrimSpace(*in.Name)
		if !ValidName(updated.Name) {
			return database.WorkspaceFile{}, ErrInvalidName
		}
	}
	if in.ParentIDSet {
		updated.ParentID = in.ParentID
	}
	ownerID := updated.OwnerAccountID
	if updated.ParentID != nil {
		if *updated.ParentID == updated.ID {
			return database.WorkspaceFile{}, ErrMoveCycle
		}
		if err := s.validateParent(ctx, scope, *updated.ParentID, ownerID); err != nil {
			return database.WorkspaceFile{}, err
		}
	}
	if updated.ObjectType == database.FileObjectTypeFolder && updated.ParentID != nil {
		subtree, err := s.db.ListWorkspaceFileSubtree(ctx, updated.ID)
		if err != nil {
			return database.WorkspaceFile{}, err
		}
		for _, descendant := range subtree {
			if descendant.ID == *updated.ParentID {
				return database.WorkspaceFile{}, ErrMoveCycle
			}
		}
	}
	return updated, nil
}

func locationError(err error) error {
	if errors.Is(err, database.ErrWorkspaceFileMoveCycle) {
		return ErrMoveCycle
	}
	if errors.Is(err, database.ErrInvalidWorkspaceFileParent) {
		return ErrInvalidParent
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return nameConflict(err)
}

// Duplicate copies a file's current content into an independent file beside
// the source. Revision history is intentionally not copied.
func (s *Service) Duplicate(ctx context.Context, p access.Principal, in DuplicateInput) (database.WorkspaceFile, error) {
	input := in
	req := in.Scope
	fileID := in.FileID

	scope, err := s.resolve(ctx, p, req)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	lock := s.workspaceLock(scope.Workspace.ID)
	lock.Lock()
	defer lock.Unlock()

	source, err := s.authorizedFile(ctx, scope, access.PermWsFileRead, fileID)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	if source.ObjectType != database.FileObjectTypeFile {
		return database.WorkspaceFile{}, ErrFolderDuplicate
	}

	// Creating the destination performs the independent create authorization,
	// parent validation, name validation, and uniqueness enforcement.
	duplicate, err := s.Create(ctx, p, CreateInput{
		Scope:      req,
		Name:       input.Name,
		ObjectType: database.FileObjectTypeFile,
		ParentID:   source.ParentID,
		MediaType:  source.MediaType,
		FileKind:   source.FileKind,
	})
	if err != nil {
		return database.WorkspaceFile{}, err
	}

	copied, err := s.copyCurrentContent(ctx, scope, source, duplicate)
	if err != nil {
		if cleanupErr := s.db.PurgeWorkspaceFile(context.WithoutCancel(ctx), duplicate.ID); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
		return database.WorkspaceFile{}, err
	}
	return copied, nil
}

// copyCurrentContent stores a copy of source's current content for duplicate
// and returns duplicate with that content. If it fails, it deletes the object
// it stored; the caller removes the duplicate's metadata.
func (s *Service) copyCurrentContent(ctx context.Context, scope treeScope, source, duplicate database.WorkspaceFile) (database.WorkspaceFile, error) {
	current, found, err := s.db.CurrentWorkspaceFileContent(ctx, source)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	if !found {
		return duplicate, nil
	}

	sourceStore, err := s.storeForContent(ctx, current)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	reader, _, err := sourceStore.Get(ctx, current.StorageKey)
	if err != nil {
		return database.WorkspaceFile{}, err
	}

	revisions, err := s.workspaceRevisions(ctx, scope)
	if err != nil {
		_ = reader.Close()
		return database.WorkspaceFile{}, err
	}
	planner := s.contentPlanner(revisions)
	storageKey, err := planner.ContentKey(ctx, s, scope, duplicate, database.WorkspaceFileContent{}, false)
	if err != nil {
		_ = reader.Close()
		return database.WorkspaceFile{}, err
	}
	activeBackendID := s.activeBackendID()
	destinationStore, err := s.storeForBackend(ctx, activeBackendID)
	if err != nil {
		_ = reader.Close()
		return database.WorkspaceFile{}, err
	}
	cleanupCtx := context.WithoutCancel(ctx)
	object, putErr := destinationStore.Put(ctx, storageKey, reader)
	closeErr := reader.Close()
	if putErr != nil {
		return database.WorkspaceFile{}, putErr
	}
	if closeErr != nil {
		_ = destinationStore.Delete(cleanupCtx, object.Key)
		return database.WorkspaceFile{}, closeErr
	}

	externalModifiedAt := object.ModifiedTime
	saved, err := s.db.SaveWorkspaceFileContent(ctx, duplicate.ID, scope.AccountID, database.WorkspaceFileContent{
		StorageBackendID:   activeBackendID,
		StorageKey:         object.Key,
		ContentHash:        object.ContentHash,
		SizeBytes:          object.SizeBytes,
		ExternalModifiedAt: &externalModifiedAt,
	}, planner.UsesRevisions(duplicate))
	if err != nil {
		cleanupErr := destinationStore.Delete(cleanupCtx, object.Key)
		if cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
		return database.WorkspaceFile{}, err
	}
	duplicate.CurrentContentID = &saved.ID
	if err := s.enrichFileWithCurrentContent(ctx, &duplicate); err != nil {
		cleanupErr := destinationStore.Delete(cleanupCtx, object.Key)
		if cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
		return database.WorkspaceFile{}, err
	}
	return duplicate, nil
}

// DeleteInput names a file, or a folder to delete with everything in it.
type DeleteInput struct {
	Scope  Scope
	FileID int64
}

// Delete tombstones an authorized file/folder subtree and removes all tracked
// stored content for that subtree.
func (s *Service) Delete(ctx context.Context, p access.Principal, in DeleteInput) error {
	req := in.Scope
	fileID := in.FileID

	scope, err := s.resolve(ctx, p, req)
	if err != nil {
		return err
	}
	lock := s.workspaceLock(scope.Workspace.ID)
	lock.Lock()
	defer lock.Unlock()

	file, err := s.authorizedFile(ctx, scope, access.PermWsFileDelete, fileID)
	if err != nil {
		return err
	}
	contents, err := s.db.ListWorkspaceFileSubtreeContents(ctx, file.ID)
	if err != nil {
		return err
	}
	contentStores := make(map[int64]filestore.Store, len(contents))
	for _, content := range contents {
		store, err := s.storeForContent(ctx, content)
		if err != nil {
			return err
		}
		contentStores[content.ID] = store
	}
	if err := s.db.DeleteWorkspaceFileTree(ctx, file.ID, scope.AccountID); err != nil {
		return err
	}
	for _, content := range contents {
		if err := contentStores[content.ID].Delete(ctx, content.StorageKey); err != nil {
			return err
		}
	}
	s.planner().Prune(ctx, s, scope, file)
	s.auditDeleted(ctx, p, scope, file)
	return nil
}

// auditDeleted records the deletion on a best-effort basis; a failed audit
// write must not undo or fail a delete that already happened.
func (s *Service) auditDeleted(ctx context.Context, p access.Principal, scope treeScope, file database.WorkspaceFile) {
	orgID := scope.OrgID
	err := audit.Emit(ctx, s.audit, audit.Event{
		OrgID:      &orgID,
		Actor:      audit.ActorFromPrincipal(p),
		Action:     "file.deleted",
		Resource:   "workspace_file",
		ResourceID: strconv.FormatInt(file.ID, 10),
		Outcome:    audit.OutcomeSuccess,
		Metadata: audit.WithRequestMetadata(p, map[string]string{
			"workspace_id": strconv.FormatInt(scope.Workspace.ID, 10),
			"visibility":   file.Visibility,
			"object_type":  file.ObjectType,
		}),
	})
	if err != nil && s.logger != nil {
		s.logger.WarnContext(ctx, "workspace file delete audit failed", slog.Int64("file_id", file.ID), slog.Any("error", err))
	}
}

// ReadContentInput names a file whose content is read.
type ReadContentInput struct {
	Scope  Scope
	FileID int64
}

// ReadContent opens the current stored bytes for an authorized file.
func (s *Service) ReadContent(ctx context.Context, p access.Principal, in ReadContentInput) (ReadContentResult, error) {
	req := in.Scope
	fileID := in.FileID

	scope, err := s.resolve(ctx, p, req)
	if err != nil {
		return ReadContentResult{}, err
	}
	file, err := s.authorizedFile(ctx, scope, access.PermWsFileRead, fileID)
	if err != nil {
		return ReadContentResult{}, err
	}
	if file.ObjectType != database.FileObjectTypeFile {
		return ReadContentResult{}, ErrFolderContent
	}
	content, found, err := s.db.CurrentWorkspaceFileContent(ctx, file)
	if err != nil {
		return ReadContentResult{}, err
	}
	if !found {
		return ReadContentResult{}, ErrNotFound
	}
	store, err := s.storeForContent(ctx, content)
	if err != nil {
		return ReadContentResult{}, err
	}
	reader, object, err := store.Get(ctx, content.StorageKey)
	if err != nil {
		return ReadContentResult{}, err
	}
	return ReadContentResult{File: file, Object: object, Reader: reader}, nil
}

// WriteContentInput replaces the content of a file. ExpectedHash is the hash of
// the content the caller edited, and a mismatch is refused with
// ErrStaleContent.
type WriteContentInput struct {
	Scope        Scope
	FileID       int64
	ExpectedHash string
	Content      io.Reader
}

// WriteContent stores new bytes for an authorized file, enforcing If-Match for
// existing content and applying the configured revision strategy.
func (s *Service) WriteContent(ctx context.Context, p access.Principal, in WriteContentInput) (database.WorkspaceFileContent, error) {
	req := in.Scope
	fileID := in.FileID
	content := in.Content

	scope, err := s.resolve(ctx, p, req)
	if err != nil {
		return database.WorkspaceFileContent{}, err
	}
	lock := s.workspaceLock(scope.Workspace.ID)
	lock.Lock()
	defer lock.Unlock()

	file, err := s.authorizedFile(ctx, scope, access.PermWsFileWrite, fileID)
	if err != nil {
		return database.WorkspaceFileContent{}, err
	}
	if file.ObjectType != database.FileObjectTypeFile {
		return database.WorkspaceFileContent{}, ErrFolderContent
	}
	current, found, err := s.db.CurrentWorkspaceFileContent(ctx, file)
	if err != nil {
		return database.WorkspaceFileContent{}, err
	}
	if found {
		if err := s.checkContentPrecondition(ctx, current, in.ExpectedHash); err != nil {
			return database.WorkspaceFileContent{}, err
		}
	}

	revisions, err := s.workspaceRevisions(ctx, scope)
	if err != nil {
		return database.WorkspaceFileContent{}, err
	}
	planner := s.contentPlanner(revisions)
	storageKey, err := planner.ContentKey(ctx, s, scope, file, current, found)
	if err != nil {
		return database.WorkspaceFileContent{}, err
	}
	activeBackendID := s.activeBackendID()
	store, err := s.storeForBackend(ctx, activeBackendID)
	if err != nil {
		return database.WorkspaceFileContent{}, err
	}
	object, err := store.Put(ctx, storageKey, content)
	if err != nil {
		return database.WorkspaceFileContent{}, err
	}
	externalModifiedAt := object.ModifiedTime
	saved, err := s.db.SaveWorkspaceFileContent(ctx, file.ID, scope.AccountID, database.WorkspaceFileContent{
		StorageBackendID:   activeBackendID,
		StorageKey:         object.Key,
		ContentHash:        object.ContentHash,
		SizeBytes:          object.SizeBytes,
		ExternalModifiedAt: &externalModifiedAt,
	}, planner.UsesRevisions(file))
	if err != nil {
		return database.WorkspaceFileContent{}, err
	}
	if planner.UsesRevisions(file) {
		s.enqueueFileContentRevisionCleanup(ctx, file, revisions.KeepLatest)
	}
	return saved, nil
}

// checkContentPrecondition compares the caller's expected hash with the stored
// object, not with metadata, so a change made outside SQLWarden is detected.
func (s *Service) checkContentPrecondition(ctx context.Context, current database.WorkspaceFileContent, expectedHash string) error {
	store, err := s.storeForContent(ctx, current)
	if err != nil {
		return err
	}
	reader, object, err := store.Get(ctx, current.StorageKey)
	if err != nil {
		return err
	}
	_ = reader.Close()
	expectedHash = strings.Trim(strings.TrimSpace(expectedHash), "\"")
	if expectedHash == "" {
		return ErrPreconditionRequired
	}
	if expectedHash != object.ContentHash {
		return ErrStaleContent
	}
	return nil
}

// enqueueFileContentRevisionCleanup records stale non-current revisions for the
// background reaper. Enqueue is best-effort so cleanup never fails a write.
func (s *Service) enqueueFileContentRevisionCleanup(ctx context.Context, file database.WorkspaceFile, keepLatest int) {
	candidates, err := s.db.ListWorkspaceFileContentRetentionCandidates(ctx, file.ID, keepLatest)
	if err != nil {
		return
	}
	_ = s.db.EnqueueWorkspaceFileContentDeletions(ctx, candidates)
}

// ReapContentDeletionsOnce processes one bounded batch of queued revision
// deletions. It deletes bytes before metadata, and failed work is retried later.
func (s *Service) ReapContentDeletionsOnce(ctx context.Context, batchSize int, retryAfter time.Duration) (int, error) {
	deletions, err := s.db.ListWorkspaceFileContentDeletionBatch(ctx, batchSize)
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, deletion := range deletions {
		store, err := s.storeForBackend(ctx, deletion.StorageBackendID)
		if err != nil {
			_ = s.db.MarkWorkspaceFileContentDeletionFailed(ctx, deletion.ID, err.Error(), retryAfter)
			continue
		}
		if err = store.Delete(ctx, deletion.StorageKey); err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = s.db.MarkWorkspaceFileContentDeletionFailed(ctx, deletion.ID, err.Error(), retryAfter)
			continue
		}
		if _, err = s.db.DeleteWorkspaceFileContentIfNotCurrent(ctx, deletion.ContentID); err != nil {
			_ = s.db.MarkWorkspaceFileContentDeletionFailed(ctx, deletion.ID, err.Error(), retryAfter)
			continue
		}
		if err = s.db.DeleteWorkspaceFileContentDeletion(ctx, deletion.ID); err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

// RunContentDeletionReaper routinely processes queued stale revision deletions
// until ctx is cancelled.
func (s *Service) RunContentDeletionReaper(ctx context.Context, interval time.Duration, batchSize int, retryAfter time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		_, _ = s.ReapContentDeletionsOnce(ctx, batchSize, retryAfter)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ValidName reports whether a file/folder name is safe as one path segment.
func ValidName(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

// authorizedFile loads a file and enforces that it belongs to the requested
// workspace, tree, and actor.
func (s *Service) authorizedFile(ctx context.Context, scope treeScope, permission string, fileID int64) (database.WorkspaceFile, error) {
	file, found, err := s.db.GetWorkspaceFile(ctx, fileID)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	if !found || file.WorkspaceID != scope.Workspace.ID || file.Visibility != scope.Visibility {
		return database.WorkspaceFile{}, ErrNotFound
	}
	if file.Visibility == database.FileVisibilityPrivate {
		member, err := s.db.IsEffectiveWorkspaceMember(ctx, scope.OrgID, scope.Workspace.ID, scope.AccountID)
		if err != nil {
			return database.WorkspaceFile{}, err
		}
		if !member || file.OwnerAccountID == nil || *file.OwnerAccountID != scope.AccountID {
			return database.WorkspaceFile{}, ErrNotFound
		}
		return file, nil
	}
	ownerID, err := s.authorizeTree(ctx, scope, permission)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	if ownerID != nil && (file.OwnerAccountID == nil || *ownerID != *file.OwnerAccountID) {
		return database.WorkspaceFile{}, ErrNotFound
	}
	return file, nil
}

// authorizeTree returns the owner account ID for private trees and nil for
// shared trees after enforcing the relevant access model.
func (s *Service) authorizeTree(ctx context.Context, scope treeScope, permission string) (*int64, error) {
	switch scope.Visibility {
	case database.FileVisibilityPrivate:
		member, err := s.db.IsEffectiveWorkspaceMember(ctx, scope.OrgID, scope.Workspace.ID, scope.AccountID)
		if err != nil {
			return nil, err
		}
		if !member {
			return nil, ErrForbidden
		}
		ownerID := scope.AccountID
		return &ownerID, nil
	case database.FileVisibilityShared:
		if err := s.requirer.Authorize(ctx, scope.Principal, scope.OrgID, scope.Workspace.OwnerType, "workspace", scope.Workspace.ID, permission); err != nil {
			return nil, err
		}
		return nil, nil
	default:
		return nil, ErrNotFound
	}
}

// validateParent checks that a parent folder belongs to the same workspace,
// visibility tree, and private owner as the file being created or moved.
func (s *Service) validateParent(ctx context.Context, scope treeScope, parentID int64, ownerID *int64) error {
	parent, found, err := s.db.GetWorkspaceFile(ctx, parentID)
	if err != nil {
		return err
	}
	if !found || parent.WorkspaceID != scope.Workspace.ID || parent.ObjectType != database.FileObjectTypeFolder ||
		parent.Visibility != scope.Visibility || !sameNullableID(parent.OwnerAccountID, ownerID) {
		return ErrNotFound
	}
	return nil
}

// pathSegments converts the verified database parent chain into JSON-safe
// breadcrumb entries for browser clients.
func (s *Service) pathSegments(ctx context.Context, file database.WorkspaceFile) ([]PathSegment, error) {
	ancestors, err := s.db.WorkspaceFileAncestors(ctx, file)
	if err != nil {
		return nil, err
	}
	path := make([]PathSegment, 0, len(ancestors))
	for _, ancestor := range ancestors {
		path = append(path, PathSegment{ID: ancestor.ID, Name: ancestor.Name, ObjectType: ancestor.ObjectType})
	}
	return path, nil
}

// enrichFilesWithCurrentContent adds current content metadata to file entries
// without exposing storage keys or backend details. It reads the metadata of
// all entries together, so its cost does not grow with a query per file.
func (s *Service) enrichFilesWithCurrentContent(ctx context.Context, files []database.WorkspaceFile) error {
	ids := make([]int64, 0, len(files))
	for _, file := range files {
		if file.ObjectType == database.FileObjectTypeFile && file.CurrentContentID != nil {
			ids = append(ids, *file.CurrentContentID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	contents, err := s.db.ListWorkspaceFileContents(ctx, ids)
	if err != nil {
		return err
	}
	byID := make(map[int64]database.WorkspaceFileContent, len(contents))
	for _, content := range contents {
		byID[content.ID] = content
	}
	for i := range files {
		if files[i].ObjectType != database.FileObjectTypeFile || files[i].CurrentContentID == nil {
			continue
		}
		if content, found := byID[*files[i].CurrentContentID]; found {
			setCurrentContent(&files[i], content)
		}
	}
	return nil
}

func (s *Service) enrichFileWithCurrentContent(ctx context.Context, file *database.WorkspaceFile) error {
	if file.ObjectType != database.FileObjectTypeFile {
		return nil
	}
	content, found, err := s.db.CurrentWorkspaceFileContent(ctx, *file)
	if err != nil {
		return err
	}
	if found {
		setCurrentContent(file, content)
	}
	return nil
}

func setCurrentContent(file *database.WorkspaceFile, content database.WorkspaceFileContent) {
	file.ContentHash = content.ContentHash
	file.ContentVersion = content.Version
	file.SizeBytes = content.SizeBytes
}

// workspaceLock serializes writes and structural mutations per workspace inside
// this process so file-mode paths do not race with content writes.
func (s *Service) workspaceLock(workspaceID int64) *sync.Mutex {
	lock, _ := s.locks.LoadOrStore("workspace-files:"+strconv.FormatInt(workspaceID, 10), &sync.Mutex{})
	return lock.(*sync.Mutex)
}

func (s *Service) activeBackendID() string {
	if s.stores != nil {
		if backendID := s.stores.ActiveBackendID(); backendID != "" {
			return backendID
		}
	}
	if s.config.ActiveStorageBackendID != "" {
		return s.config.ActiveStorageBackendID
	}
	return database.DefaultFileStorageBackendID
}

func (s *Service) storeForContent(ctx context.Context, content database.WorkspaceFileContent) (filestore.Store, error) {
	backendID := content.StorageBackendID
	if backendID == "" {
		backendID = database.DefaultFileStorageBackendID
	}
	return s.storeForBackend(ctx, backendID)
}

func (s *Service) storeForBackend(ctx context.Context, backendID string) (filestore.Store, error) {
	if s.stores == nil {
		return nil, ErrStorageBackendUnavailable
	}
	store, err := s.stores.Store(ctx, backendID)
	if err != nil {
		return nil, err
	}
	if store == nil {
		return nil, ErrStorageBackendUnavailable
	}
	return store, nil
}

type storagePlanner interface {
	ContentKey(context.Context, *Service, treeScope, database.WorkspaceFile, database.WorkspaceFileContent, bool) (string, error)
	Relocations(context.Context, *Service, treeScope, database.WorkspaceFile, database.WorkspaceFile) ([]relocation, error)
	Prune(context.Context, *Service, treeScope, database.WorkspaceFile)
	UsesRevisions(database.WorkspaceFile) bool
}

// planner serves operations that never write a content version, so the
// revision policy it carries is never consulted.
func (s *Service) planner() storagePlanner {
	return s.contentPlanner(Revisions{Policy: RevisionPolicyDisabled})
}

func (s *Service) contentPlanner(revisions Revisions) storagePlanner {
	if s.config.StorageMode == StorageModeFile {
		return workspaceDirectoryPlanner{}
	}
	return objectStorePlanner{revisionPolicy: revisions.Policy}
}

// workspaceRevisions returns the revision policy that content writes in the
// scope's workspace must honor.
func (s *Service) workspaceRevisions(ctx context.Context, scope treeScope) (Revisions, error) {
	if s.revisions == nil {
		return Revisions{Policy: s.config.RevisionPolicy, KeepLatest: s.config.RevisionKeepLatest}, nil
	}
	ws := scope.Workspace
	return s.revisions.WorkspaceRevisions(ctx, access.Workspace{
		ID:        ws.ID,
		OrgID:     ws.OrgID,
		OwnerType: ws.OwnerType,
		OwnerID:   ws.OwnerID,
		Name:      ws.Name,
	})
}

type objectStorePlanner struct {
	revisionPolicy string
}

// ContentKey returns an opaque object key independent of user-visible names.
func (p objectStorePlanner) ContentKey(_ context.Context, _ *Service, _ treeScope, file database.WorkspaceFile, current database.WorkspaceFileContent, hasCurrent bool) (string, error) {
	suffix := "current"
	if p.UsesRevisions(file) {
		version := 1
		if hasCurrent {
			version = current.Version + 1
		}
		suffix = "versions/" + strconv.Itoa(version)
	}
	return path.Join("objects", strconv.FormatInt(file.WorkspaceID, 10), strconv.FormatInt(file.ID, 10), suffix), nil
}

// Relocations are unnecessary for opaque object keys because rename/move only
// changes metadata.
func (p objectStorePlanner) Relocations(context.Context, *Service, treeScope, database.WorkspaceFile, database.WorkspaceFile) ([]relocation, error) {
	return nil, nil
}

// Prune is a no-op for opaque object storage.
func (p objectStorePlanner) Prune(context.Context, *Service, treeScope, database.WorkspaceFile) {}

// UsesRevisions reports whether this file should write immutable versions.
func (p objectStorePlanner) UsesRevisions(file database.WorkspaceFile) bool {
	if p.revisionPolicy != RevisionPolicyVersioned {
		return false
	}
	return isTextLikeFile(file)
}

type workspaceDirectoryPlanner struct{}

// ContentKey mirrors the user-visible workspace file path on the byte store.
func (p workspaceDirectoryPlanner) ContentKey(ctx context.Context, svc *Service, scope treeScope, file database.WorkspaceFile, _ database.WorkspaceFileContent, _ bool) (string, error) {
	names, err := svc.db.WorkspaceFilePath(ctx, file)
	if err != nil {
		return "", err
	}
	segments := []string{"organizations", scope.OrgSlug, "workspaces", workspaceStorageSegment(scope.Workspace)}
	if file.Visibility == database.FileVisibilityPrivate {
		segments = append(segments, "my-files", strconv.FormatInt(*file.OwnerAccountID, 10))
	} else {
		segments = append(segments, "shared")
	}
	segments = append(segments, names...)
	return path.Join(segments...), nil
}

// Relocations plans content-key changes for all tracked descendants when the
// visible path of a file or folder changes.
func (p workspaceDirectoryPlanner) Relocations(ctx context.Context, svc *Service, scope treeScope, current, updated database.WorkspaceFile) ([]relocation, error) {
	if current.Name == updated.Name && sameNullableID(current.ParentID, updated.ParentID) {
		return nil, nil
	}
	oldRoot, err := p.ContentKey(ctx, svc, scope, current, database.WorkspaceFileContent{}, false)
	if err != nil {
		return nil, err
	}
	newRoot, err := p.ContentKey(ctx, svc, scope, updated, database.WorkspaceFileContent{}, false)
	if err != nil {
		return nil, err
	}
	contents, err := svc.db.ListWorkspaceFileSubtreeContents(ctx, current.ID)
	if err != nil {
		return nil, err
	}
	relocations := make([]relocation, 0, len(contents))
	for _, content := range contents {
		if content.StorageKey != oldRoot && !strings.HasPrefix(content.StorageKey, oldRoot+"/") {
			continue
		}
		backendID := content.StorageBackendID
		if backendID == "" {
			backendID = database.DefaultFileStorageBackendID
		}
		relocations = append(relocations, relocation{
			contentID: content.ID,
			backendID: backendID,
			oldKey:    content.StorageKey,
			newKey:    newRoot + strings.TrimPrefix(content.StorageKey, oldRoot),
		})
	}
	return relocations, nil
}

// Prune removes empty visible directories left behind after moves/deletes.
func (p workspaceDirectoryPlanner) Prune(ctx context.Context, svc *Service, scope treeScope, file database.WorkspaceFile) {
	store, err := svc.storeForBackend(ctx, svc.activeBackendID())
	if err != nil {
		return
	}
	pruner, ok := store.(filestore.EmptyDirectoryPruner)
	if !ok {
		return
	}
	key, err := p.ContentKey(ctx, svc, scope, file, database.WorkspaceFileContent{}, false)
	if err != nil {
		return
	}
	if file.ObjectType == database.FileObjectTypeFile {
		key = path.Dir(key)
	}
	_ = pruner.PruneEmptyDirectories(ctx, key)
}

// UsesRevisions is false for visible directories because the path is meant to be
// directly editable by users and hidden history is not implemented there.
func (p workspaceDirectoryPlanner) UsesRevisions(database.WorkspaceFile) bool {
	return false
}

type relocation struct {
	contentID int64
	backendID string
	oldKey    string
	newKey    string
	copied    bool
}

// stageRelocations copies tracked bytes to destination keys before metadata is
// updated, allowing rollback if the database update fails.
func (s *Service) stageRelocations(ctx context.Context, relocations []relocation) error {
	for i := range relocations {
		if relocations[i].oldKey == relocations[i].newKey {
			continue
		}
		store, err := s.storeForBackend(ctx, relocations[i].backendID)
		if err != nil {
			s.rollbackRelocations(ctx, relocations[:i])
			return err
		}
		existing, _, err := store.Get(ctx, relocations[i].newKey)
		if err == nil {
			_ = existing.Close()
			s.rollbackRelocations(ctx, relocations[:i])
			return ErrStorageDestinationExists
		}
		if !errors.Is(err, os.ErrNotExist) {
			s.rollbackRelocations(ctx, relocations[:i])
			return err
		}
		reader, _, err := store.Get(ctx, relocations[i].oldKey)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			s.rollbackRelocations(ctx, relocations[:i])
			return err
		}
		_, err = store.Put(ctx, relocations[i].newKey, reader)
		_ = reader.Close()
		if err != nil {
			s.rollbackRelocations(ctx, relocations[:i])
			return err
		}
		relocations[i].copied = true
	}
	return nil
}

// rollbackRelocations removes staged destination copies after a failed metadata
// update.
func (s *Service) rollbackRelocations(ctx context.Context, relocations []relocation) {
	for _, relocation := range relocations {
		if relocation.copied {
			if store, err := s.storeForBackend(ctx, relocation.backendID); err == nil {
				_ = store.Delete(ctx, relocation.newKey)
			}
		}
	}
}

// finishRelocations removes old tracked byte keys after metadata points at the
// new keys.
func (s *Service) finishRelocations(ctx context.Context, planner storagePlanner, scope treeScope, original database.WorkspaceFile, relocations []relocation) {
	for _, relocation := range relocations {
		if relocation.copied {
			if store, err := s.storeForBackend(ctx, relocation.backendID); err == nil {
				_ = store.Delete(ctx, relocation.oldKey)
			}
		}
	}
	planner.Prune(ctx, s, scope, original)
}

func workspaceStorageSegment(ws database.Workspace) string {
	const maxWorkspaceSlugLength = 64

	slug := slugify(ws.Name)
	if len(slug) > maxWorkspaceSlugLength {
		slug = slug[:maxWorkspaceSlugLength]
	}
	return strconv.FormatInt(ws.ID, 10) + "-" + slug
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func sameNullableID(left, right *int64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

// nameConflict marks a unique-constraint violation from the application database
// as ErrNameConflict and returns any other error unchanged.
func nameConflict(err error) error {
	if database.IsUniqueViolation(err) {
		return fmt.Errorf("%w: %w", ErrNameConflict, err)
	}
	return err
}
