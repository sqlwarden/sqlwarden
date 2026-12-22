package files

import (
	"context"
	"time"

	"github.com/sqlwarden/internal/database"
)

// Store is the metadata persistence the file service needs. *database.DB
// satisfies it.
type Store interface {
	// IsEffectiveWorkspaceMember reports whether the account belongs to the
	// workspace directly or through a team.
	IsEffectiveWorkspaceMember(ctx context.Context, orgID, workspaceID, accountID int64) (bool, error)

	// InsertWorkspaceFile creates a file or folder and sets its id in file.
	InsertWorkspaceFile(ctx context.Context, file *database.WorkspaceFile) error
	// PurgeWorkspaceFile permanently removes a file and its content metadata,
	// to undo a create that failed later.
	PurgeWorkspaceFile(ctx context.Context, fileID int64) error
	// GetWorkspaceFile returns the file, or false when it does not exist.
	GetWorkspaceFile(ctx context.Context, id int64) (database.WorkspaceFile, bool, error)
	// ListWorkspaceFiles returns the direct children of a folder, or of the
	// tree's root when parentID is nil.
	ListWorkspaceFiles(ctx context.Context, workspaceID int64, visibility string, ownerAccountID *int64, parentID *int64) ([]database.WorkspaceFile, error)
	// ListRecentWorkspaceFiles returns recently updated files of a tree without
	// folders.
	ListRecentWorkspaceFiles(ctx context.Context, workspaceID int64, visibility string, ownerAccountID *int64, limit int) ([]database.WorkspaceFile, error)
	// ListAllWorkspaceFiles returns every file of a tree without folders.
	ListAllWorkspaceFiles(ctx context.Context, workspaceID int64, visibility string, ownerAccountID *int64) ([]database.WorkspaceFile, error)
	// WorkspaceFileAncestors returns the parents of file from the root down,
	// followed by file.
	WorkspaceFileAncestors(ctx context.Context, file database.WorkspaceFile) ([]database.WorkspaceFile, error)
	// WorkspaceFilePath returns the names on the path from the root to file.
	WorkspaceFilePath(ctx context.Context, file database.WorkspaceFile) ([]string, error)
	// ListWorkspaceFileSubtree returns a file or folder with its descendants,
	// leaving out deleted ones.
	ListWorkspaceFileSubtree(ctx context.Context, fileID int64) ([]database.WorkspaceFile, error)
	// ListWorkspaceFileSubtreeContents returns the content metadata of a
	// subtree, including old revisions.
	ListWorkspaceFileSubtreeContents(ctx context.Context, fileID int64) ([]database.WorkspaceFileContent, error)
	// UpdateWorkspaceFileLocation saves a rename or move with the new storage
	// keys, keyed by content id, in one transaction.
	UpdateWorkspaceFileLocation(ctx context.Context, file database.WorkspaceFile, actorID int64, storageKeys map[int64]string) (database.WorkspaceFile, error)
	// DeleteWorkspaceFileTree marks a file or folder and its descendants as
	// deleted.
	DeleteWorkspaceFileTree(ctx context.Context, fileID, actorID int64) error

	// CurrentWorkspaceFileContent returns the current content metadata, or
	// false when the file has no content.
	CurrentWorkspaceFileContent(ctx context.Context, file database.WorkspaceFile) (database.WorkspaceFileContent, bool, error)
	// ListWorkspaceFileContents returns the content metadata with the given ids
	// in no particular order. Missing ids are left out.
	ListWorkspaceFileContents(ctx context.Context, contentIDs []int64) ([]database.WorkspaceFileContent, error)
	// SaveWorkspaceFileContent makes content current. When versioned is false
	// it replaces the current revision instead of adding one.
	SaveWorkspaceFileContent(ctx context.Context, fileID, actorID int64, content database.WorkspaceFileContent, versioned bool) (database.WorkspaceFileContent, error)
	// ListWorkspaceFileContentRetentionCandidates returns the old revisions
	// beyond the newest keepLatest. The current content is never among them.
	ListWorkspaceFileContentRetentionCandidates(ctx context.Context, fileID int64, keepLatest int) ([]database.WorkspaceFileContent, error)
	// EnqueueWorkspaceFileContentDeletions queues the stored bytes of contents
	// for removal. Queued entries are left as they are.
	EnqueueWorkspaceFileContentDeletions(ctx context.Context, contents []database.WorkspaceFileContent) error
	// ListWorkspaceFileContentDeletionBatch returns up to limit queued
	// deletions that are due.
	ListWorkspaceFileContentDeletionBatch(ctx context.Context, limit int) ([]database.WorkspaceFileContentDeletion, error)
	// DeleteWorkspaceFileContentDeletion removes a finished deletion from the
	// queue.
	DeleteWorkspaceFileContentDeletion(ctx context.Context, deletionID int64) error
	// MarkWorkspaceFileContentDeletionFailed records a failed attempt and
	// schedules the next one after retryAfter.
	MarkWorkspaceFileContentDeletionFailed(ctx context.Context, deletionID int64, message string, retryAfter time.Duration) error
	// DeleteWorkspaceFileContentIfNotCurrent deletes content metadata and
	// reports whether it did. Current content is kept.
	DeleteWorkspaceFileContentIfNotCurrent(ctx context.Context, contentID int64) (bool, error)
}
