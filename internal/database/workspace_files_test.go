package database

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWorkspaceFilesValidateTreeAndContentPolicy(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "files-"+driver, "Files")
			if err != nil {
				t.Fatal(err)
			}
			ownerID := testUsers["alice"].id
			ws, err := db.InsertWorkspace(ctx, &org.ID, "org", org.ID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}

			folder := WorkspaceFile{
				WorkspaceID:    ws.ID,
				Visibility:     FileVisibilityPrivate,
				OwnerAccountID: &ownerID,
				ObjectType:     FileObjectTypeFolder,
				Name:           "queries",
				CreatedBy:      ownerID,
				UpdatedBy:      ownerID,
			}
			if err := db.InsertWorkspaceFile(ctx, &folder); err != nil {
				t.Fatal(err)
			}
			file := WorkspaceFile{
				WorkspaceID:    ws.ID,
				ParentID:       &folder.ID,
				Visibility:     FileVisibilityPrivate,
				OwnerAccountID: &ownerID,
				ObjectType:     FileObjectTypeFile,
				Name:           "query.sql",
				CreatedBy:      ownerID,
				UpdatedBy:      ownerID,
			}
			if err := db.InsertWorkspaceFile(ctx, &file); err != nil {
				t.Fatal(err)
			}

			shared := WorkspaceFile{
				WorkspaceID: ws.ID,
				ParentID:    &folder.ID,
				Visibility:  FileVisibilityShared,
				ObjectType:  FileObjectTypeFile,
				Name:        "invalid.sql",
				CreatedBy:   ownerID,
				UpdatedBy:   ownerID,
			}
			if err := db.InsertWorkspaceFile(ctx, &shared); err == nil {
				t.Fatal("expected shared file in private folder to fail")
			}

			first, err := db.SaveWorkspaceFileContent(ctx, file.ID, ownerID, WorkspaceFileContent{
				StorageKey:  "current",
				ContentHash: "first",
				SizeBytes:   5,
			}, false)
			if err != nil {
				t.Fatal(err)
			}
			if first.StorageBackendID != DefaultFileStorageBackendID {
				t.Fatalf("default storage backend = %q, want %q", first.StorageBackendID, DefaultFileStorageBackendID)
			}
			second, err := db.SaveWorkspaceFileContent(ctx, file.ID, ownerID, WorkspaceFileContent{
				StorageBackendID: "archive",
				StorageKey:       "current",
				ContentHash:      "second",
				SizeBytes:        6,
			}, false)
			if err != nil {
				t.Fatal(err)
			}
			if first.ID != second.ID || second.Version != 1 || second.StorageBackendID != "archive" {
				t.Fatalf("disabled revisions must replace current content: first=%+v second=%+v", first, second)
			}

			third, err := db.SaveWorkspaceFileContent(ctx, file.ID, ownerID, WorkspaceFileContent{
				StorageBackendID: "cold",
				StorageKey:       "versions/2",
				ContentHash:      "third",
				SizeBytes:        5,
			}, true)
			if err != nil {
				t.Fatal(err)
			}
			if third.ID == second.ID || third.Version != 2 || third.StorageBackendID != "cold" {
				t.Fatalf("versioned content must create next revision: %+v", third)
			}
			backendIDs, err := db.ListWorkspaceFileStorageBackendIDs(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(backendIDs) != 2 || backendIDs[0] != "archive" || backendIDs[1] != "cold" {
				t.Fatalf("storage backend IDs = %+v, want [archive cold]", backendIDs)
			}
			ancestors, err := db.WorkspaceFileAncestors(ctx, file)
			if err != nil {
				t.Fatal(err)
			}
			if len(ancestors) != 2 || ancestors[0].ID != folder.ID || ancestors[1].ID != file.ID {
				t.Fatalf("ancestors = %+v, want folder then file", ancestors)
			}
			recent, err := db.ListRecentWorkspaceFiles(ctx, ws.ID, FileVisibilityPrivate, &ownerID, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(recent) != 1 || recent[0].ID != file.ID {
				t.Fatalf("recent private files = %+v, want only query.sql", recent)
			}
			bobID := testUsers["bob"].id
			bobRecent, err := db.ListRecentWorkspaceFiles(ctx, ws.ID, FileVisibilityPrivate, &bobID, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(bobRecent) != 0 {
				t.Fatalf("recent files for another owner = %+v, want none", bobRecent)
			}
		})
	}
}

func TestWorkspaceFileContentRetentionCandidates(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "retention-"+driver, "Retention")
			if err != nil {
				t.Fatal(err)
			}
			ownerID := testUsers["alice"].id
			ws, err := db.InsertWorkspace(ctx, &org.ID, "org", org.ID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}
			file := WorkspaceFile{
				WorkspaceID:    ws.ID,
				Visibility:     FileVisibilityPrivate,
				OwnerAccountID: &ownerID,
				ObjectType:     FileObjectTypeFile,
				Name:           "query.sql",
				CreatedBy:      ownerID,
				UpdatedBy:      ownerID,
			}
			if err := db.InsertWorkspaceFile(ctx, &file); err != nil {
				t.Fatal(err)
			}
			other := WorkspaceFile{
				WorkspaceID:    ws.ID,
				Visibility:     FileVisibilityPrivate,
				OwnerAccountID: &ownerID,
				ObjectType:     FileObjectTypeFile,
				Name:           "other.sql",
				CreatedBy:      ownerID,
				UpdatedBy:      ownerID,
			}
			if err := db.InsertWorkspaceFile(ctx, &other); err != nil {
				t.Fatal(err)
			}

			var versions []WorkspaceFileContent
			for i := 1; i <= 5; i++ {
				content, err := db.SaveWorkspaceFileContent(ctx, file.ID, ownerID, WorkspaceFileContent{
					StorageKey:  "versions/" + string(rune('0'+i)),
					ContentHash: "hash-" + string(rune('0'+i)),
					SizeBytes:   int64(i),
				}, true)
				if err != nil {
					t.Fatal(err)
				}
				versions = append(versions, content)
			}
			if _, err := db.SaveWorkspaceFileContent(ctx, other.ID, ownerID, WorkspaceFileContent{
				StorageKey:  "versions/1",
				ContentHash: "other",
				SizeBytes:   1,
			}, true); err != nil {
				t.Fatal(err)
			}

			candidates, err := db.ListWorkspaceFileContentRetentionCandidates(ctx, file.ID, 2)
			if err != nil {
				t.Fatal(err)
			}
			if len(candidates) != 2 || candidates[0].ID != versions[1].ID || candidates[1].ID != versions[0].ID {
				t.Fatalf("candidates = %+v, want versions 2 then 1", candidates)
			}

			deleted, err := db.DeleteWorkspaceFileContentIfNotCurrent(ctx, versions[4].ID)
			if err != nil {
				t.Fatal(err)
			}
			if deleted {
				t.Fatal("expected current content delete to be ignored")
			}
			if _, found, err := db.GetWorkspaceFileContent(ctx, versions[4].ID); err != nil || !found {
				t.Fatalf("current content deleted or unavailable: found=%v err=%v", found, err)
			}
			deleted, err = db.DeleteWorkspaceFileContentIfNotCurrent(ctx, versions[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if !deleted {
				t.Fatal("expected old content to be deleted")
			}
			if _, found, err := db.GetWorkspaceFileContent(ctx, versions[0].ID); err != nil || found {
				t.Fatalf("old content found=%v err=%v, want deleted", found, err)
			}
		})
	}
}

func TestWorkspaceFileContentDeletionQueue(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "deletion-queue-"+driver, "Deletion Queue")
			if err != nil {
				t.Fatal(err)
			}
			ownerID := testUsers["alice"].id
			ws, err := db.InsertWorkspace(ctx, &org.ID, "org", org.ID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}
			file := WorkspaceFile{
				WorkspaceID:    ws.ID,
				Visibility:     FileVisibilityPrivate,
				OwnerAccountID: &ownerID,
				ObjectType:     FileObjectTypeFile,
				Name:           "query.sql",
				CreatedBy:      ownerID,
				UpdatedBy:      ownerID,
			}
			if err := db.InsertWorkspaceFile(ctx, &file); err != nil {
				t.Fatal(err)
			}
			first, err := db.SaveWorkspaceFileContent(ctx, file.ID, ownerID, WorkspaceFileContent{
				StorageKey:  "versions/1",
				ContentHash: "first",
				SizeBytes:   1,
			}, true)
			if err != nil {
				t.Fatal(err)
			}
			second, err := db.SaveWorkspaceFileContent(ctx, file.ID, ownerID, WorkspaceFileContent{
				StorageKey:  "versions/2",
				ContentHash: "second",
				SizeBytes:   1,
			}, true)
			if err != nil {
				t.Fatal(err)
			}

			if err := db.EnqueueWorkspaceFileContentDeletions(ctx, []WorkspaceFileContent{first, first, second}); err != nil {
				t.Fatal(err)
			}
			batch, err := db.ListWorkspaceFileContentDeletionBatch(ctx, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(batch) != 2 {
				t.Fatalf("deletion batch length = %d, want 2", len(batch))
			}
			if err := db.MarkWorkspaceFileContentDeletionFailed(ctx, batch[0].ID, "failed", time.Minute); err != nil {
				t.Fatal(err)
			}
			ready, err := db.ListWorkspaceFileContentDeletionBatch(ctx, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(ready) != 1 {
				t.Fatalf("ready deletion batch length = %d, want 1 after retry delay", len(ready))
			}
			if err := db.DeleteWorkspaceFileContentDeletion(ctx, ready[0].ID); err != nil {
				t.Fatal(err)
			}
			ready, err = db.ListWorkspaceFileContentDeletionBatch(ctx, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(ready) != 0 {
				t.Fatalf("ready deletion batch length = %d, want 0", len(ready))
			}
		})
	}
}

func TestWorkspaceFileMoveRejectsCyclesAndDeleteTombstonesSubtree(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "file-mutations-"+driver, "File Mutations")
			if err != nil {
				t.Fatal(err)
			}
			ownerID := testUsers["alice"].id
			ws, err := db.InsertWorkspace(ctx, &org.ID, "org", org.ID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}
			root := WorkspaceFile{WorkspaceID: ws.ID, Visibility: FileVisibilityPrivate, OwnerAccountID: &ownerID, ObjectType: FileObjectTypeFolder, Name: "root", CreatedBy: ownerID, UpdatedBy: ownerID}
			if err := db.InsertWorkspaceFile(ctx, &root); err != nil {
				t.Fatal(err)
			}
			child := WorkspaceFile{WorkspaceID: ws.ID, ParentID: &root.ID, Visibility: FileVisibilityPrivate, OwnerAccountID: &ownerID, ObjectType: FileObjectTypeFolder, Name: "child", CreatedBy: ownerID, UpdatedBy: ownerID}
			if err := db.InsertWorkspaceFile(ctx, &child); err != nil {
				t.Fatal(err)
			}
			file := WorkspaceFile{WorkspaceID: ws.ID, ParentID: &child.ID, Visibility: FileVisibilityPrivate, OwnerAccountID: &ownerID, ObjectType: FileObjectTypeFile, Name: "query.sql", CreatedBy: ownerID, UpdatedBy: ownerID}
			if err := db.InsertWorkspaceFile(ctx, &file); err != nil {
				t.Fatal(err)
			}

			root.ParentID = &child.ID
			if err := db.UpdateWorkspaceFileLocation(ctx, root, ownerID, nil); !errors.Is(err, ErrWorkspaceFileMoveCycle) {
				t.Fatalf("move folder into descendant error = %v, want cycle error", err)
			}
			if err := db.DeleteWorkspaceFileTree(ctx, root.ID, ownerID); err != nil {
				t.Fatal(err)
			}
			for _, id := range []int64{root.ID, child.ID, file.ID} {
				if _, found, err := db.GetWorkspaceFile(ctx, id); err != nil || found {
					t.Fatalf("deleted file %d: found=%v err=%v", id, found, err)
				}
			}
		})
	}
}

func TestListAllWorkspaceFiles(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "all-files-"+driver, "AllFiles")
			if err != nil {
				t.Fatal(err)
			}
			ownerID := testUsers["alice"].id
			ws, err := db.InsertWorkspace(ctx, &org.ID, "org", org.ID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}

			folder := WorkspaceFile{
				WorkspaceID:    ws.ID,
				Visibility:     FileVisibilityPrivate,
				OwnerAccountID: &ownerID,
				ObjectType:     FileObjectTypeFolder,
				Name:           "reports",
				CreatedBy:      ownerID,
				UpdatedBy:      ownerID,
			}
			if err := db.InsertWorkspaceFile(ctx, &folder); err != nil {
				t.Fatal(err)
			}
			nested := WorkspaceFile{
				WorkspaceID:    ws.ID,
				ParentID:       &folder.ID,
				Visibility:     FileVisibilityPrivate,
				OwnerAccountID: &ownerID,
				ObjectType:     FileObjectTypeFile,
				Name:           "orders.sql",
				CreatedBy:      ownerID,
				UpdatedBy:      ownerID,
			}
			if err := db.InsertWorkspaceFile(ctx, &nested); err != nil {
				t.Fatal(err)
			}
			root := WorkspaceFile{
				WorkspaceID:    ws.ID,
				Visibility:     FileVisibilityPrivate,
				OwnerAccountID: &ownerID,
				ObjectType:     FileObjectTypeFile,
				Name:           "customers.sql",
				CreatedBy:      ownerID,
				UpdatedBy:      ownerID,
			}
			if err := db.InsertWorkspaceFile(ctx, &root); err != nil {
				t.Fatal(err)
			}

			bobID := testUsers["bob"].id
			bobFile := WorkspaceFile{
				WorkspaceID:    ws.ID,
				Visibility:     FileVisibilityPrivate,
				OwnerAccountID: &bobID,
				ObjectType:     FileObjectTypeFile,
				Name:           "bob-only.sql",
				CreatedBy:      bobID,
				UpdatedBy:      bobID,
			}
			if err := db.InsertWorkspaceFile(ctx, &bobFile); err != nil {
				t.Fatal(err)
			}

			shared := WorkspaceFile{
				WorkspaceID: ws.ID,
				Visibility:  FileVisibilityShared,
				ObjectType:  FileObjectTypeFile,
				Name:        "team.sql",
				CreatedBy:   ownerID,
				UpdatedBy:   ownerID,
			}
			if err := db.InsertWorkspaceFile(ctx, &shared); err != nil {
				t.Fatal(err)
			}

			aliceFiles, err := db.ListAllWorkspaceFiles(ctx, ws.ID, FileVisibilityPrivate, &ownerID)
			if err != nil {
				t.Fatal(err)
			}
			if len(aliceFiles) != 2 || aliceFiles[0].ID != root.ID || aliceFiles[1].ID != nested.ID {
				t.Fatalf("alice's private files = %+v, want [customers.sql orders.sql] name-ordered, excluding the folder and bob's file", aliceFiles)
			}

			bobFiles, err := db.ListAllWorkspaceFiles(ctx, ws.ID, FileVisibilityPrivate, &bobID)
			if err != nil {
				t.Fatal(err)
			}
			if len(bobFiles) != 1 || bobFiles[0].ID != bobFile.ID {
				t.Fatalf("bob's private files = %+v, want only bob-only.sql", bobFiles)
			}

			sharedFiles, err := db.ListAllWorkspaceFiles(ctx, ws.ID, FileVisibilityShared, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(sharedFiles) != 1 || sharedFiles[0].ID != shared.ID {
				t.Fatalf("shared files = %+v, want only team.sql", sharedFiles)
			}
		})
	}
}

func TestListWorkspaceFileContents(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "file-contents-"+driver, "FileContents")
			if err != nil {
				t.Fatal(err)
			}
			ownerID := testUsers["alice"].id
			ws, err := db.InsertWorkspace(ctx, &org.ID, "org", org.ID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}
			want := map[int64]string{}
			var ids []int64
			for _, name := range []string{"a.sql", "b.sql", "not-requested.sql"} {
				file := WorkspaceFile{WorkspaceID: ws.ID, Visibility: FileVisibilityShared, ObjectType: FileObjectTypeFile, Name: name, CreatedBy: ownerID, UpdatedBy: ownerID}
				if err := db.InsertWorkspaceFile(ctx, &file); err != nil {
					t.Fatal(err)
				}
				content, err := db.SaveWorkspaceFileContent(ctx, file.ID, ownerID, WorkspaceFileContent{StorageKey: name, ContentHash: "hash-" + name, SizeBytes: 1}, false)
				if err != nil {
					t.Fatal(err)
				}
				if name != "not-requested.sql" {
					want[content.ID] = content.ContentHash
					ids = append(ids, content.ID)
				}
			}
			// A folder has no size limit, so the list must accept more IDs than
			// a statement accepts bound parameters. None of these has a row.
			for i := range 70000 {
				ids = append(ids, int64(1_000_000_000+i))
			}

			contents, err := db.ListWorkspaceFileContents(ctx, ids)
			if err != nil {
				t.Fatal(err)
			}
			if len(contents) != len(want) {
				t.Fatalf("got %d contents, want %d", len(contents), len(want))
			}
			for _, content := range contents {
				if hash, ok := want[content.ID]; !ok || hash != content.ContentHash {
					t.Fatalf("content %d has hash %q, want %q", content.ID, content.ContentHash, hash)
				}
			}

			none, err := db.ListWorkspaceFileContents(ctx, nil)
			if err != nil || len(none) != 0 {
				t.Fatalf("no IDs = %v, %v, want no contents", none, err)
			}
		})
	}
}
