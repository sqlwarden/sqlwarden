// Package revocation closes the database sessions that an access change no
// longer allows. Services call Revoke after the change committed; the
// Revoker behind it retries a failed revocation in the background and reports
// that through Status.Pending.
package revocation

import (
	"context"
	"log/slog"
	"strconv"
	"sync"

	"golang.org/x/sync/errgroup"
)

// Status is the outcome of revoking database sessions after an access change.
type Status struct {
	// Revoked counts the database sessions closed synchronously.
	Revoked int
	// Pending reports that some database sessions could not be closed
	// synchronously. They can no longer be used but are still closing, or a retry
	// was queued for them, or, when even that failed, they close only when they
	// next fail authorization or expire.
	Pending bool
}

// Merge combines the outcomes of several revocations.
func (s Status) Merge(other Status) Status {
	return Status{Revoked: s.Revoked + other.Revoked, Pending: s.Pending || other.Pending}
}

// Revoker closes database sessions. Its methods are called concurrently. An error means the sessions are still open
// and no retry could be arranged.
type Revoker interface {
	// RevokeConnection closes every database session on the connection.
	RevokeConnection(ctx context.Context, connectionID string) (Status, error)
	// RevokeWorkspaceAccount closes the account's database sessions in the
	// workspace.
	RevokeWorkspaceAccount(ctx context.Context, workspaceID, accountID string) (Status, error)
	// RevokeOrgAccount closes the account's database sessions in the organization.
	RevokeOrgAccount(ctx context.Context, orgID, accountID string) (Status, error)
	// RevokeGrant closes the database sessions opened under the grant.
	RevokeGrant(ctx context.Context, grantID string) (Status, error)
}

type kind uint8

const (
	kindConnection kind = iota + 1
	kindWorkspaceAccount
	kindOrgAccount
	kindGrant
)

// Target names the database sessions to close.
type Target struct {
	kind      kind
	scopeID   int64
	accountID int64
	grantID   string
}

// Connection targets every database session on a connection.
func Connection(connectionID int64) Target {
	return Target{kind: kindConnection, scopeID: connectionID}
}

// WorkspaceAccount targets an account's database sessions in a workspace.
func WorkspaceAccount(workspaceID, accountID int64) Target {
	return Target{kind: kindWorkspaceAccount, scopeID: workspaceID, accountID: accountID}
}

// OrgAccount targets an account's database sessions in an organization.
func OrgAccount(orgID, accountID int64) Target {
	return Target{kind: kindOrgAccount, scopeID: orgID, accountID: accountID}
}

// Grant targets the database sessions opened under a grant.
func Grant(grantID string) Target {
	return Target{kind: kindGrant, grantID: grantID}
}

func (t Target) apply(ctx context.Context, r Revoker) (Status, error) {
	scope := strconv.FormatInt(t.scopeID, 10)
	account := strconv.FormatInt(t.accountID, 10)
	switch t.kind {
	case kindConnection:
		return r.RevokeConnection(ctx, scope)
	case kindWorkspaceAccount:
		return r.RevokeWorkspaceAccount(ctx, scope, account)
	case kindOrgAccount:
		return r.RevokeOrgAccount(ctx, scope, account)
	case kindGrant:
		return r.RevokeGrant(ctx, t.grantID)
	default:
		return Status{}, nil
	}
}

func (t Target) logAttrs() []any {
	switch t.kind {
	case kindConnection:
		return []any{slog.Int64("connection_id", t.scopeID)}
	case kindWorkspaceAccount:
		return []any{slog.Int64("workspace_id", t.scopeID), slog.Int64("target_account_id", t.accountID)}
	case kindOrgAccount:
		return []any{slog.Int64("org_id", t.scopeID), slog.Int64("target_account_id", t.accountID)}
	case kindGrant:
		return []any{slog.String("grant_id", t.grantID)}
	default:
		return nil
	}
}

// maxParallelTargets bounds how many targets one Revoke works on at a time.
const maxParallelTargets = 16

// Revoke closes the database sessions of every target, skipping duplicates. It
// works on several targets at a time, so that a session that is slow to close
// does not keep the sessions of other targets open. It runs after the access
// change committed, so the caller's cancellation does not skip it, and a failure
// never fails the change: the target is reported as pending instead. A nil
// Revoker revokes nothing.
func Revoke(ctx context.Context, r Revoker, logger *slog.Logger, targets ...Target) Status {
	var status Status
	if r == nil {
		return status
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	ctx = context.WithoutCancel(ctx)
	var (
		mu    sync.Mutex
		group errgroup.Group
		seen  = make(map[Target]bool, len(targets))
	)
	group.SetLimit(maxParallelTargets)
	for _, target := range targets {
		if seen[target] {
			continue
		}
		seen[target] = true
		group.Go(func() error {
			result, err := target.apply(ctx, r)
			if err != nil {
				logger.ErrorContext(ctx, "session revocation failed and no retry is queued", append(target.logAttrs(), slog.Any("error", err))...)
				result.Pending = true
			}
			mu.Lock()
			defer mu.Unlock()
			status = status.Merge(result)
			return nil
		})
	}
	_ = group.Wait() // failures are part of the status
	return status
}
