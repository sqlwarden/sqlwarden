package query

import (
	"context"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/execution"
)

// TransactionStatusInput names a database session of the caller.
type TransactionStatusInput struct {
	Ref access.ConnRef
	ID  execution.SessionID
}

// TransactionStatus reports the transaction state of the principal's database
// session.
func (s *Service) TransactionStatus(ctx context.Context, p access.Principal, in TransactionStatusInput) (execution.TxStatus, error) {
	ref := in.Ref
	id := in.ID

	if err := s.transactionSession(ctx, p, ref, id); err != nil {
		return execution.TxStatus{}, err
	}
	return s.deps.Runtime.Status(ctx, scope(p, ref), id)
}

// SetTransactionModeInput switches a database session of the caller to Mode,
// which is "auto" or "manual".
type SetTransactionModeInput struct {
	Ref  access.ConnRef
	ID   execution.SessionID
	Mode string
}

// SetTransactionMode switches the database session between auto-commit and
// manual commit mode. The session is confirmed open before the mode is
// validated.
func (s *Service) SetTransactionMode(ctx context.Context, p access.Principal, in SetTransactionModeInput) (execution.TxStatus, error) {
	ref := in.Ref
	id := in.ID
	mode := in.Mode

	if err := s.transactionSession(ctx, p, ref, id); err != nil {
		return execution.TxStatus{}, err
	}
	sc := scope(p, ref)
	if _, err := s.deps.Runtime.Get(ctx, sc, id); err != nil {
		return execution.TxStatus{}, err
	}
	if mode != string(execution.TxModeAuto) && mode != string(execution.TxModeManual) {
		return execution.TxStatus{}, &ValidationError{Fields: map[string]string{"mode": "Mode must be auto or manual."}}
	}
	return s.deps.Runtime.SetMode(ctx, sc, id, execution.TxMode(mode))
}

// CommitInput names a database session whose open transaction is committed.
type CommitInput struct {
	Ref access.ConnRef
	ID  execution.SessionID
}

// Commit commits the database session's open transaction.
func (s *Service) Commit(ctx context.Context, p access.Principal, in CommitInput) (execution.TxStatus, error) {
	ref := in.Ref
	id := in.ID

	if err := s.transactionSession(ctx, p, ref, id); err != nil {
		return execution.TxStatus{}, err
	}
	return s.deps.Runtime.Commit(ctx, scope(p, ref), id)
}

// RollbackInput names a database session whose open transaction is discarded.
type RollbackInput struct {
	Ref access.ConnRef
	ID  execution.SessionID
}

// Rollback rolls back the database session's open transaction. It requires
// workspace membership but no connection permission, so a principal whose
// access was revoked mid-transaction can still release it.
func (s *Service) Rollback(ctx context.Context, p access.Principal, in RollbackInput) (execution.TxStatus, error) {
	ref := in.Ref
	id := in.ID

	if _, _, err := s.deps.Requirer.ConnectionMember(ctx, p, ref); err != nil {
		return execution.TxStatus{}, err
	}
	if id == "" {
		return execution.TxStatus{}, ErrSessionRequired
	}
	return s.deps.Runtime.Rollback(ctx, scope(p, ref), id)
}

func (s *Service) transactionSession(ctx context.Context, p access.Principal, ref access.ConnRef, id execution.SessionID) error {
	if _, _, err := s.runtimeConnection(ctx, p, ref); err != nil {
		return err
	}
	if id == "" {
		return ErrSessionRequired
	}
	return nil
}
