package query

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/execution"
)

const maxLookupObjects = 20

// authorizeSchemaLookup decides whether a delegated principal may load metadata
// from the target now. The bounds are those of a read without its result limits.
func (s *Service) authorizeSchemaLookup(ctx context.Context, p access.Principal, ref access.ConnRef) (agentAuthorization, error) {
	authz := access.BeginOperation(ctx)
	p, err := s.deps.Requirer.DelegateMetadata(authz, p)
	if err != nil {
		return agentAuthorization{}, err
	}
	grant, ok := p.Grant()
	if !ok {
		return agentAuthorization{}, ErrForbidden
	}
	conn, ws, err := s.runtimeConnection(authz, p, ref)
	if err != nil {
		return agentAuthorization{}, err
	}
	return s.agentBounds(ctx, p, ref, conn, ws, grant, true)
}

// runSchemaLookup runs load on an agent session of its own, with the time limits,
// the second authorization and the audit event of RunDelegatedRead. start is when
// the caller's request began. load returns how many items or objects it found.
//
// The session is read-only, so it refuses every statement except metadata loading.
// Engines without read-only support can open it, because that loading does not use
// the target's read-only mode.
func (s *Service) runSchemaLookup(ctx context.Context, p access.Principal, req *schemaRequest, start time.Time, load func(ctx context.Context, lookup *schemaRequest) (int, error)) error {
	tree, ok := s.navigatorTree(req.conn.Driver)
	if !ok {
		return ErrSchemaNavigatorUnsupported
	}
	action := agentAction{operation: "schema:read", ref: req.ref, readOnly: true, metadataOnly: true, authorize: s.authorizeSchemaLookup}
	return s.runAgentAction(ctx, p, action, start, func(ctx context.Context, session agentSession) (int, bool, error) {
		agent := *req
		agent.scope = session.scope
		agent.session = &schemaSession{id: session.info.ID, caps: execution.SessionCapabilities{Schema: &tree}}
		rows, err := load(ctx, &agent)
		if err != nil {
			attrs := append(session.logAttrs, "reason", agentActionReason(err))
			s.deps.Logger.WarnContext(ctx, "schema lookup failed", append(attrs, s.failureAttrs(session.info.Driver, err, start)...)...)
			return 0, false, s.schemaReadError(ctx, req, err)
		}
		s.deps.Logger.InfoContext(ctx, "schema lookup finished", append(session.logAttrs, "duration_ms", time.Since(start).Milliseconds(), "rows", rows)...)
		return rows, false, nil
	})
}

func (s *Service) delegatedSchemaObjects(ctx context.Context, p access.Principal, req *schemaRequest, refs []metadata.ObjectRef, start time.Time) ([]metadata.Object, error) {
	if len(refs) > maxLookupObjects {
		return nil, &ValidationError{Fields: map[string]string{"refs": fmt.Sprintf("Ask for at most %d objects at a time.", maxLookupObjects)}}
	}
	objects, err := s.schemaObjects(ctx, req, refs)
	if errors.Is(err, ErrSchemaSessionRequired) {
		err = s.runSchemaLookup(ctx, p, req, start, func(ctx context.Context, lookup *schemaRequest) (int, error) {
			nav, err := s.navigatorConnection(ctx, req.conn)
			if err != nil {
				return 0, err
			}
			objects, err = s.deps.Navigator.Objects(ctx, nav, s.sessionLive(lookup), refs)
			return len(objects), err
		})
	}
	if err != nil {
		return nil, err
	}
	return objects, nil
}
