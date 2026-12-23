package exports

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/resultstream"
	"github.com/sqlwarden/internal/files"
	"github.com/sqlwarden/internal/jobs"
)

const progressEveryRows int64 = 10000

// jobPrincipal is the owner of a queued export acting through the job runner.
// It carries no sign-in session, so every grant is re-evaluated against current
// policy.
func jobPrincipal(accountID int64) access.Principal {
	return access.Principal{
		Subject:    access.SubjectRef{Kind: access.SubjectAccount, ID: accountID},
		Credential: access.CredentialInfo{Kind: access.CredentialJob},
	}
}

// authorizeJob re-resolves the export's resources as the job owner. Resources
// that vanished or moved fail permanently, as does lost access.
func (s *Service) authorizeJob(ctx context.Context, p access.Principal, input JobInput) (access.Connection, access.Workspace, error) {
	notPermitted := jobs.Permanent("export_not_permitted", "You no longer have permission to export this query.")
	translate := func(err error, notFound error) error {
		switch {
		case errors.Is(err, access.ErrForbidden):
			return notPermitted
		case errors.Is(err, access.ErrNotFound):
			return notFound
		default:
			return err
		}
	}
	// The Requirer reports an owner who left the organization as ErrNotFound;
	// for the owner's own job that is lost access, not a missing connection.
	if _, err := s.deps.Requirer.Org(ctx, p, input.OrgID); err != nil {
		return access.Connection{}, access.Workspace{}, translate(err, notPermitted)
	}
	conn, ws, err := s.deps.Requirer.Connection(ctx, p, access.ConnRef{
		OrgID: input.OrgID, WorkspaceID: input.WorkspaceID, ConnectionID: input.ConnectionID,
	}, exportPermissions...)
	if err != nil {
		return access.Connection{}, access.Workspace{}, translate(err, jobs.Permanent("connection_not_found", "Connection was not found."))
	}
	return conn, ws, nil
}

// RunJob executes a queued export: it re-authorizes the owner, re-classifies
// the SQL, streams the result through an ephemeral database session into an
// export file.
func (s *Service) RunJob(ctx context.Context, runtime jobs.Runtime) (any, error) {
	var input JobInput
	if err := json.Unmarshal([]byte(runtime.Job.InputJSON), &input); err != nil {
		return nil, jobs.Permanent("invalid_export_input", "Export job input is invalid.")
	}
	if input.Format == "" {
		input.Format = resultstream.FormatCSV
	}
	if input.Format != resultstream.FormatCSV {
		return nil, jobs.Permanent("unsupported_export_format", "Export format is not supported.")
	}
	runtime.Events.Info(ctx, "export_started", "Export started.", nil)

	principal := jobPrincipal(input.AccountID)
	conn, ws, err := s.authorizeJob(ctx, principal, input)
	if err != nil {
		return nil, err
	}
	if err := s.classifyJob(ctx, conn.Driver, input.SQL); err != nil {
		return nil, err
	}

	scope := execScope(input.OrgID, ws.ID, input.AccountID, conn.ID)
	session, err := s.deps.Runtime.Open(ctx, execution.OpenRequest{Scope: scope, Ephemeral: true})
	if err != nil {
		return nil, openError(err)
	}
	defer func() {
		if err := s.deps.Runtime.Close(context.WithoutCancel(ctx), scope, session.ID); err != nil {
			s.deps.Logger.WarnContext(ctx, "export session close failed",
				slog.Int64("connection_id", conn.ID), slog.String("session_id", string(session.ID)), slog.Any("error", err))
		}
	}()
	// A revocation between the check above and Open found no session to end. From
	// here on it finds this one.
	if _, _, err := s.authorizeJob(ctx, principal, input); err != nil {
		return nil, err
	}
	runtime.Events.Info(ctx, "target_connected", "Connected to database.", nil)
	policy, err := s.deps.Settings.ForWorkspace(ctx, ws)
	if err != nil {
		return nil, err
	}

	fileScope := files.Scope{OrgID: input.OrgID, WorkspaceID: ws.ID, Visibility: database.FileVisibilityPrivate}
	file, err := s.createFile(ctx, principal, fileScope, input.Filename)
	if err != nil {
		return nil, err
	}
	runtime.Events.Info(ctx, "file_created", "Export file created.", map[string]any{"file_id": file.ID, "filename": file.Name})

	streamed, err := s.streamToFile(ctx, runtime, principal, fileTarget{
		scope:   scope,
		session: session.ID,
		connID:  conn.ID,
		request: execution.StreamRequest{
			Format: input.Format,
			SQL:    input.SQL,
			Limits: execution.Limits{MaxBytes: policy.BackgroundMaxBytes},
		},
		fileScope: fileScope,
		fileID:    file.ID,
	})
	if err != nil {
		return nil, err
	}
	runtime.Events.Info(ctx, "export_succeeded", "Export completed.", map[string]any{"file_id": file.ID, "rows": streamed.Rows, "bytes": streamed.Bytes})
	return JobOutput{FileID: file.ID, Filename: file.Name, Format: input.Format, RowCount: streamed.Rows, ByteCount: streamed.Bytes}, nil
}

// classifyJob is classify with the refusals a queued job reports. They are
// permanent, because the stored SQL does not change between attempts.
func (s *Service) classifyJob(ctx context.Context, driver, sql string) error {
	err := s.classify(ctx, driver, sql)
	switch {
	case errors.Is(err, ErrClassifierUnavailable):
		return jobs.Permanent("export_classifier_unavailable", messageClassifierUnavailable)
	case errors.Is(err, errNotReadQuery):
		return jobs.Permanent("export_not_read_query", messageNotReadQuery)
	case errors.Is(err, errMultiStatement):
		return jobs.Permanent("export_multi_statement", messageMultiStatement)
	default:
		return err
	}
}

// fileTarget is one stream of a query result into a stored file.
type fileTarget struct {
	scope     execution.Scope
	session   execution.SessionID
	connID    int64
	request   execution.StreamRequest
	fileScope files.Scope
	fileID    int64
}

// streamToFile runs the query and writes its result as the file's content. It
// returns only after the stream has stopped, so the caller may close the
// session.
func (s *Service) streamToFile(ctx context.Context, runtime jobs.Runtime, principal access.Principal, target fileTarget) (resultstream.StreamResult, error) {
	var lastProgress int64
	target.request.OnProgress = func(rows int64, bytes int64) {
		if rows-lastProgress >= progressEveryRows {
			lastProgress = rows
			runtime.Events.Info(ctx, "rows_streamed", "Rows exported.", map[string]any{"rows": rows, "bytes": bytes})
		}
	}

	reader, writer := io.Pipe()
	defer func() { _ = reader.Close() }()
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	var streamed resultstream.StreamResult
	streamErr := make(chan error, 1)
	go func() {
		defer func() { _ = writer.Close() }()
		var err error
		streamed, err = s.deps.Runtime.Stream(streamCtx, target.scope, target.session, target.request, writer)
		if err != nil {
			_ = writer.CloseWithError(err)
		}
		streamErr <- err
	}()
	_, writeErr := s.deps.Files.WriteContent(ctx, principal, files.WriteContentInput{Scope: target.fileScope, FileID: target.fileID, Content: reader})
	if writeErr != nil {
		_ = reader.Close()
		// Cancelling stops a target query that is not currently writing, so
		// it cannot keep running until it next fills the pipe.
		cancelStream()
	}
	err := <-streamErr
	if err != nil && writeErr != nil && streamAbandoned(ctx, err) {
		s.deps.Logger.DebugContext(ctx, "export stream stopped after the file write ended early",
			slog.String("job_id", runtime.Job.ID), slog.Int64("connection_id", target.connID))
		return resultstream.StreamResult{}, writeErr
	}
	if err != nil {
		s.logStreamAbort(ctx, runtime.Job.ID, target.connID, target.request.Limits.MaxBytes, err)
		return resultstream.StreamResult{}, streamError(err)
	}
	return streamed, writeErr
}

// streamAbandoned reports whether a stream failed only because its file write
// had already failed, which makes the write failure the root cause.
func streamAbandoned(ctx context.Context, err error) bool {
	return errors.Is(err, io.ErrClosedPipe) || (errors.Is(err, context.Canceled) && ctx.Err() == nil)
}

func (s *Service) logStreamAbort(ctx context.Context, jobID string, connectionID, maxBytes int64, err error) {
	if errors.Is(err, resultstream.ErrByteLimitExceeded) {
		s.deps.Logger.DebugContext(ctx, "export job aborted at byte limit",
			slog.String("job_id", jobID), slog.Int64("connection_id", connectionID), slog.Int64("max_bytes", maxBytes))
	}
}

func (s *Service) createFile(ctx context.Context, principal access.Principal, scope files.Scope, requested string) (database.WorkspaceFile, error) {
	folder, err := s.ensureExportsFolder(ctx, principal, scope)
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	name := safeFilename(requested, s.deps.Now())
	for attempt := 0; attempt < 100; attempt++ {
		file, err := s.deps.Files.Create(ctx, principal, files.CreateInput{
			Scope:     scope,
			Name:      uniqueName(name, attempt),
			ParentID:  &folder.ID,
			MediaType: "text/csv; charset=utf-8",
			FileKind:  "export",
		})
		if err == nil {
			return file, nil
		}
		if !database.IsUniqueViolation(err) {
			return database.WorkspaceFile{}, err
		}
	}
	return database.WorkspaceFile{}, fmt.Errorf("could not allocate export filename")
}

func findExportsFolder(children []database.WorkspaceFile) (database.WorkspaceFile, bool) {
	for _, child := range children {
		if child.ObjectType == database.FileObjectTypeFolder && strings.EqualFold(child.Name, "Exports") {
			return child, true
		}
	}
	return database.WorkspaceFile{}, false
}

func (s *Service) ensureExportsFolder(ctx context.Context, principal access.Principal, scope files.Scope) (database.WorkspaceFile, error) {
	children, err := s.deps.Files.List(ctx, principal, files.ListInput{Scope: scope})
	if err != nil {
		return database.WorkspaceFile{}, err
	}
	if folder, ok := findExportsFolder(children); ok {
		return folder, nil
	}
	folder, err := s.deps.Files.Create(ctx, principal, files.CreateInput{Scope: scope, Name: "Exports", ObjectType: database.FileObjectTypeFolder})
	if err == nil {
		return folder, nil
	}
	if database.IsUniqueViolation(err) {
		children, listErr := s.deps.Files.List(ctx, principal, files.ListInput{Scope: scope})
		if listErr != nil {
			return database.WorkspaceFile{}, listErr
		}
		if folder, ok := findExportsFolder(children); ok {
			return folder, nil
		}
	}
	return database.WorkspaceFile{}, err
}
