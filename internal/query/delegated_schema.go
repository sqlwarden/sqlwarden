package query

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/schema"
)

const maxLookupObjects = 20

// authorizeSchemaLookup decides whether a delegated principal may load metadata
// from the target now. The bounds are those of a read without its result limits.
func (s *Service) authorizeSchemaLookup(ctx context.Context, p access.Principal, ref access.ConnRef) (DelegatedRead, error) {
	authz := access.BeginOperation(ctx)
	p, err := s.deps.Requirer.Delegate(authz, p, access.OperationSchemaRead)
	if err != nil {
		return DelegatedRead{}, err
	}
	grant, ok := p.Grant()
	if !ok {
		return DelegatedRead{}, ErrForbidden
	}
	conn, ws, err := s.runtimeConnection(authz, p, ref)
	if err != nil {
		return DelegatedRead{}, err
	}
	policy, err := s.deps.Settings.ForWorkspace(ctx, ws)
	if err != nil {
		return DelegatedRead{}, err
	}
	duration := policy.AgentMaxDuration
	if duration <= 0 {
		return DelegatedRead{}, ErrForbidden
	}
	if grant.MaxDuration > 0 {
		duration = min(duration, grant.MaxDuration)
	}
	return DelegatedRead{
		driver:       conn.Driver,
		agentLimits:  policy.AgentLimits,
		Ref:          ref,
		AccountID:    p.Subject.ID,
		CredentialID: p.Credential.ID,
		GrantID:      grant.ID,
		MaxDuration:  duration,
		Deadline:     grant.ExpiresAt,
	}, nil
}

// runSchemaLookup runs load on an agent session of its own, with the time limits,
// the second authorization and the audit event of RunDelegatedRead. start is when
// the caller's request began. load returns how many items or objects it found.
//
// The session is read-only, so it refuses every statement except metadata loading.
// Engines without read-only support can open it, because that loading does not use
// the target's read-only mode.
func (s *Service) runSchemaLookup(ctx context.Context, p access.Principal, req *schemaRequest, start time.Time, load func(ctx context.Context, live schema.Live) (int, error)) (err error) {
	tree, ok := s.navigatorTree(req.conn.Driver)
	if !ok {
		return ErrSchemaNavigatorUnsupported
	}
	ref := req.ref
	lookup, err := s.authorizeSchemaLookup(ctx, p, ref)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithDeadline(ctx, lookup.end(start))
	defer cancel()
	sc := req.scope
	sc.GrantID = lookup.GrantID
	logAttrs := []any{
		slog.Int64("connection_id", ref.ConnectionID), slog.String("grant_id", lookup.GrantID), slog.String("credential_id", lookup.CredentialID),
	}
	session, err := s.deps.Runtime.Open(ctx, execution.OpenRequest{Scope: sc, Ephemeral: true, ReadOnly: true, AgentLimits: lookup.agentLimits})
	if err != nil {
		if !errors.Is(err, execution.ErrAgentSessionLimit) {
			s.deps.Logger.WarnContext(ctx, "schema lookup connect failed", append(logAttrs, "code", "connect_failed")...)
		}
		return err
	}
	logAttrs = append(logAttrs, slog.String("session_id", string(session.ID)))
	var rows int
	var ran bool
	defer func() {
		cleanup := context.WithoutCancel(ctx)
		if closeErr := s.deps.Runtime.Close(cleanup, sc, session.ID); closeErr != nil {
			s.deps.Logger.WarnContext(cleanup, "schema lookup session close failed", logAttrs...)
		}
		if ran {
			s.emitAgentAction(cleanup, p, lookup, access.OperationSchemaRead, &result.ResultSet{RowsReturned: rows}, err, time.Since(start))
		}
	}()
	// See RunDelegatedRead: only this recheck ignores the expiry of the token.
	admitted := p
	admitted.Credential.ExpiresAt, _ = ctx.Deadline()
	lookup, err = s.authorizeSchemaLookup(ctx, admitted, ref)
	if err != nil {
		return err
	}
	ctx, cancel = context.WithDeadline(ctx, lookup.end(start))
	defer cancel()
	ran = true
	rows, err = load(ctx, execution.NewLive(s.deps.Runtime, sc, session.ID, tree))
	if err != nil {
		attrs := append(logAttrs, "reason", agentActionReason(err))
		s.deps.Logger.WarnContext(ctx, "schema lookup failed", append(attrs, s.failureAttrs(lookup.driver, err, start)...)...)
		return s.schemaReadError(ctx, req, err)
	}
	s.deps.Logger.InfoContext(ctx, "schema lookup finished", append(logAttrs, "duration_ms", time.Since(start).Milliseconds(), "rows", rows)...)
	return nil
}

func (s *Service) delegatedSchemaObjects(ctx context.Context, p access.Principal, req *schemaRequest, refs []metadata.ObjectRef, start time.Time) ([]metadata.Object, error) {
	if len(refs) > maxLookupObjects {
		return nil, &ValidationError{Fields: map[string]string{"refs": fmt.Sprintf("Ask for at most %d objects at a time.", maxLookupObjects)}}
	}
	objects, err := s.schemaObjects(ctx, req, refs)
	if errors.Is(err, ErrSchemaSessionRequired) {
		err = s.runSchemaLookup(ctx, p, req, start, func(ctx context.Context, live schema.Live) (int, error) {
			nav, err := s.navigatorConnection(ctx, req.conn)
			if err != nil {
				return 0, err
			}
			objects, err = s.deps.Navigator.Objects(ctx, nav, live, refs)
			return len(objects), err
		})
	}
	if err != nil {
		return nil, err
	}
	withoutSources(objects)
	return objects, nil
}

// withoutSources removes the source text of objects, which a delegated principal
// may not read. The descriptors are shared with the cache, so it copies them.
func withoutSources(objects []metadata.Object) {
	for i := range objects {
		objects[i].Descriptors = slices.DeleteFunc(slices.Clone(objects[i].Descriptors), func(d metadata.Descriptor) bool { return d.Kind == "source" })
	}
}
