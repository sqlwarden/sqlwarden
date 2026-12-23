package query

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/safety"
	"github.com/sqlwarden/internal/execution"
)

const actionQueryExecuted = "query.executed"

// ExecuteInput is one statement submitted on a database session.
type ExecuteInput struct {
	Ref       access.ConnRef
	SessionID execution.SessionID
	SQL       string
	// Explain is empty, "plain" or "analyze".
	Explain string
	// PageSize and UseCursor apply to DQL only. A nil UseCursor means true.
	PageSize      *int
	UseCursor     *bool
	ConfirmUnsafe bool
}

// ExecuteOutput is the result of a statement with the transaction state after
// it.
type ExecuteOutput struct {
	Result      *result.ResultSet
	Transaction execution.TxStatus
}

// Execute classifies the statement, enforces the permission its class
// requires, and runs it on the principal's database session. Runtime failures
// are returned unchanged for the caller to map.
func (s *Service) Execute(ctx context.Context, p access.Principal, in ExecuteInput) (ExecuteOutput, error) {
	ref := in.Ref

	// Used for permission checks only, so the runtime never holds the facts.
	authz := access.BeginOperation(ctx)
	conn, ws, err := s.runtimeConnection(authz, p, ref)
	if err != nil {
		return ExecuteOutput{}, err
	}
	if err := validateExecute(in); err != nil {
		return ExecuteOutput{}, err
	}
	if in.SessionID == "" {
		return ExecuteOutput{}, ErrSessionRequired
	}
	policy, err := s.deps.Settings.ForWorkspace(ctx, ws)
	if err != nil {
		return ExecuteOutput{}, err
	}
	sc := scope(p, ref)
	session, err := s.deps.Runtime.Get(ctx, sc, in.SessionID)
	if err != nil {
		return ExecuteOutput{}, err
	}

	hasBroadExecute := s.can(authz, p, ref, ws, conn, access.PermConnExecute)
	classification, err := s.deps.Analyzers.Classifier(conn.Driver).Classify(ctx, classifier.Request{SQL: in.SQL})
	if err != nil {
		return ExecuteOutput{}, err
	}
	logAttrs := queryLogAttrs(p, ref, ws, conn, classification)
	if classification.Kind == classifier.KindUnknown {
		s.deps.Logger.WarnContext(ctx, "query classification unknown", logAttrs...)
	} else {
		s.deps.Logger.DebugContext(ctx, "query classified", logAttrs...)
	}

	// Permission and safety decisions always use the classification of the
	// caller's original SQL; EXPLAIN never changes what permission a statement
	// requires or whether it needs unsafe confirmation.
	explainMode := explain.Mode(in.Explain)
	plan, err := s.explainPlan(ctx, conn.Driver, in, logAttrs)
	if err != nil {
		return ExecuteOutput{}, err
	}

	if required, err := s.kindPermission(authz, p, ref, ws, conn, classification.Kind, hasBroadExecute); err != nil {
		if errors.Is(err, ErrForbidden) {
			s.deps.Logger.WarnContext(ctx, "query permission denied", append(logAttrs, "required_permission", required)...)
		}
		return ExecuteOutput{}, err
	}
	// Plain EXPLAIN only plans the statement and never runs it, so the
	// no-WHERE confirmation gate, which exists to stop real mutations, does
	// not apply. EXPLAIN ANALYZE runs the statement and stays gated. An unknown
	// script can contain DML, because one statement that the parser rejects, or a
	// mix of classes, makes the whole script unknown. Without a classifier even
	// a read is unknown, so that alone is no reason to ask.
	mayContainDML := classification.Kind == classifier.KindDML ||
		classification.Kind == classifier.KindUnknown && classification.Source != sourceNone
	if mayContainDML && !in.ConfirmUnsafe && explainMode != explain.ModePlain {
		if err := s.refuseUnsafe(ctx, conn.Driver, in.SQL, logAttrs); err != nil {
			return ExecuteOutput{}, err
		}
	}

	start := time.Now()
	out, err := s.runStatement(ctx, sc, session.ID, in, plan, classification, policy)
	if err != nil {
		s.logExecuteFailure(ctx, conn.Driver, err, start, logAttrs)
		return ExecuteOutput{}, err
	}
	if out.Result == nil {
		out.Result = &result.ResultSet{}
	}
	if classification.Kind != classifier.KindDML {
		out.Result.RowsAffected = nil
	}
	out.Result.DurationMs = time.Since(start).Milliseconds()
	s.deps.Logger.InfoContext(ctx, "query executed", append(logAttrs,
		"duration_ms", out.Result.DurationMs,
		slog.Group("result", "rows", len(out.Result.Rows), "columns", len(out.Result.Columns)),
		slog.String("query_cursor_id", out.Result.QueryCursorID),
	)...)
	if classification.Kind != classifier.KindDQL && explainMode != explain.ModePlain {
		s.emitExecuted(ctx, p, ref, conn, classification.Kind)
	}
	return out, nil
}

// explainPlan builds the plan statement for the requested explain mode. It
// returns nil when the caller did not ask for EXPLAIN.
func (s *Service) explainPlan(ctx context.Context, driver string, in ExecuteInput, logAttrs []any) (*explain.Plan, error) {
	if in.Explain == "" {
		return nil, nil
	}
	mode := explain.Mode(in.Explain)
	explainer, ok := s.deps.Analyzers.Explainer(driver)
	if !ok {
		return nil, ErrExplainUnsupported
	}
	if mode == explain.ModeAnalyze && !explainer.ExplainSpec().SupportsAnalyze {
		return nil, ErrExplainAnalyzeUnsupported
	}
	built, explainErr := explainer.Explain(in.SQL, mode)
	if explainErr != nil {
		switch {
		case errors.Is(explainErr, explain.ErrMultipleStatements):
			s.deps.Logger.WarnContext(ctx, "explain refused for multi-statement input", logAttrs...)
			return nil, ErrExplainMultiple
		case errors.Is(explainErr, explain.ErrAlreadyExplained):
			return nil, ErrExplainAlready
		default:
			return nil, explainErr
		}
	}
	return &built, nil
}

func (s *Service) refuseUnsafe(ctx context.Context, driver, sql string, logAttrs []any) error {
	checked, safetyErr := s.deps.Analyzers.SafetyChecker(driver).Check(ctx, safety.Request{SQL: sql})
	if safetyErr != nil {
		return safetyErr
	}
	if checked.Unsafe {
		s.deps.Logger.WarnContext(ctx, "unsafe query refused pending confirmation", append(logAttrs, "unsafe_statement_count", len(checked.Statements))...)
		return &UnsafeError{Statements: checked.Statements}
	}
	return nil
}

func (s *Service) runStatement(ctx context.Context, sc execution.Scope, sessionID execution.SessionID, in ExecuteInput, plan *explain.Plan, classification classifier.Result, policy Policy) (ExecuteOutput, error) {
	lim := limits(policy)
	switch {
	case plan != nil:
		// The plan statement always yields the plan as a result set, whatever
		// the underlying statement's class, and runs as an execution because
		// ANALYZE carries out the statement it plans.
		res, err := s.deps.Runtime.Execute(ctx, sc, execution.ExecuteRequest{SessionID: sessionID, Limits: lim, Explain: plan})
		return ExecuteOutput{Result: res.Result, Transaction: res.Transaction}, err
	case classification.Kind == classifier.KindDQL:
		res, err := s.deps.Runtime.Query(ctx, sc, execution.QueryRequest{
			SessionID: sessionID,
			SQL:       in.SQL,
			Limits:    lim,
			UseCursor: in.UseCursor == nil || *in.UseCursor,
			PageSize:  cursorPageSize(in.PageSize, policy),
		})
		return ExecuteOutput{Result: res.Result, Transaction: res.Transaction}, err
	default:
		res, err := s.deps.Runtime.Execute(ctx, sc, execution.ExecuteRequest{SessionID: sessionID, SQL: in.SQL, Limits: lim, ReturnsRows: classification.ReturnsRows})
		return ExecuteOutput{Result: res.Result, Transaction: res.Transaction}, err
	}
}

func (s *Service) logExecuteFailure(ctx context.Context, driver string, err error, start time.Time, logAttrs []any) {
	var failure *execution.Failure
	if (errors.As(err, &failure) && failure.Code == execution.FailureExecutionOutcomeUnknown) || isCanceled(ctx, err) {
		s.deps.Logger.WarnContext(ctx, "query cancelled", append(logAttrs, "duration_ms", time.Since(start).Milliseconds())...)
	} else {
		s.deps.Logger.WarnContext(ctx, "query execution failed", append(logAttrs, s.failureAttrs(driver, err, start)...)...)
	}
}

// failureAttrs describes a failed execution without its message: target errors
// can quote row values or SQL fragments, so only stable codes are logged.
func (s *Service) failureAttrs(driver string, err error, start time.Time) []any {
	failureCode := "target_error"
	var failure *execution.Failure
	if errors.As(err, &failure) {
		failureCode = string(failure.Code)
	}
	attrs := []any{"duration_ms", time.Since(start).Milliseconds(), "failure_code", failureCode}
	if extractor, ok := s.deps.Analyzers.ErrorCodes(driver); ok {
		if code, ok := extractor.ErrorCode(err); ok {
			attrs = append(attrs, "error_code", code)
		}
	}
	return attrs
}

func validateExecute(in ExecuteInput) error {
	fields := map[string]string{}
	if in.SQL == "" {
		fields["sql"] = "SQL is required."
	}
	if in.Explain != "" && in.Explain != string(explain.ModePlain) && in.Explain != string(explain.ModeAnalyze) {
		fields["explain"] = `Explain must be "plain" or "analyze".`
	}
	if in.PageSize != nil && *in.PageSize <= 0 {
		fields["page_size"] = "Page size must be greater than 0."
	}
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// kindPermission refuses, and records the denial, unless the principal holds
// the permission a statement class requires; it returns that permission.
// conn:execute covers every class, and a class the classifier cannot
// determine requires it.
func (s *Service) kindPermission(ctx context.Context, p access.Principal, ref access.ConnRef, ws access.Workspace, conn access.Connection, kind classifier.Kind, hasBroadExecute bool) (string, error) {
	required := access.PermConnExecute
	switch kind {
	case classifier.KindDQL:
		required = access.PermConnDQL
	case classifier.KindDML:
		required = access.PermConnDML
	case classifier.KindDDL:
		required = access.PermConnDDL
	}
	if hasBroadExecute {
		return required, nil
	}
	return required, s.deps.Requirer.Authorize(ctx, p, ref.OrgID, ws.OwnerType, "connection", conn.ID, required)
}

func (s *Service) can(ctx context.Context, p access.Principal, ref access.ConnRef, ws access.Workspace, conn access.Connection, permission string) bool {
	return s.deps.Requirer.Can(ctx, p, ref.OrgID, ws.OwnerType, "connection", conn.ID, permission)
}

// emitExecuted records a statement that may have changed the target. The
// record carries identifiers and the statement class only, never SQL. It is
// fail-open: the statement has already run, so an audit failure must not
// report the request as failed.
func (s *Service) emitExecuted(ctx context.Context, p access.Principal, ref access.ConnRef, conn access.Connection, kind classifier.Kind) {
	orgID := ref.OrgID
	err := audit.Emit(ctx, s.deps.Audit, audit.Event{
		OrgID:      &orgID,
		Actor:      audit.ActorFromPrincipal(p),
		Action:     actionQueryExecuted,
		Resource:   "connection",
		ResourceID: strconv.FormatInt(conn.ID, 10),
		Outcome:    audit.OutcomeSuccess,
		Metadata: audit.WithRequestMetadata(p, map[string]string{
			"workspace_id": strconv.FormatInt(ref.WorkspaceID, 10),
			"driver":       conn.Driver,
			"kind":         string(kind),
		}),
	})
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "query audit event failed",
			slog.Int64("connection_id", conn.ID),
			slog.String("query_kind", string(kind)),
			slog.String("error", err.Error()),
		)
	}
}

func queryLogAttrs(p access.Principal, ref access.ConnRef, ws access.Workspace, conn access.Connection, classification classifier.Result) []any {
	return []any{
		slog.Group("account", "id", p.Subject.ID),
		slog.Group("org", "id", ref.OrgID),
		slog.Group("workspace", "id", ws.ID, "owner_type", ws.OwnerType),
		slog.Group("connection", "id", conn.ID, "driver", conn.Driver),
		slog.Group("query", "kind", classification.Kind, "classifier", classification.Source),
	}
}

func isCanceled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil
}
