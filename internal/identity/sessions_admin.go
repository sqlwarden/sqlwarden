package identity

import (
	"context"
	"strings"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
)

// ListInstanceSessionsInput selects a page of any account's sign-in sessions.
type ListInstanceSessionsInput struct {
	AccountID int64
	Page      Page
}

// ListInstanceSessions lists any account's sign-in sessions to an instance
// administrator.
func (s *Service) ListInstanceSessions(ctx context.Context, p access.Principal, in ListInstanceSessionsInput) (pagination.Page[database.AuthSession], error) {
	accountID := in.AccountID
	page := in.Page

	if err := access.RequireInstanceAdmin(p); err != nil {
		return pagination.Page[database.AuthSession]{}, err
	}
	if _, err := s.loadAccount(ctx, accountID); err != nil {
		return pagination.Page[database.AuthSession]{}, err
	}
	return s.listSessions(ctx, accountID, page)
}

// RevokeInstanceSessionInput names one sign-in session of an account.
type RevokeInstanceSessionInput struct {
	AccountID int64
	SessionID string
}

// RevokeInstanceSession lets an instance administrator revoke one sign-in
// session of an account. A session of another account is reported as not found.
func (s *Service) RevokeInstanceSession(ctx context.Context, p access.Principal, in RevokeInstanceSessionInput) error {
	accountID := in.AccountID
	sessionID := in.SessionID

	if err := access.RequireInstanceAdmin(p); err != nil {
		return err
	}
	return s.revokeSession(ctx, accountID, sessionID, p.Subject.ID, "instance_admin_revoked")
}

// RevokeInstanceSessionsInput names an account whose sign-in sessions all end.
type RevokeInstanceSessionsInput struct {
	AccountID int64
}

// RevokeInstanceSessions lets an instance administrator revoke every sign-in
// session of an account.
func (s *Service) RevokeInstanceSessions(ctx context.Context, p access.Principal, in RevokeInstanceSessionsInput) error {
	accountID := in.AccountID

	if err := access.RequireInstanceAdmin(p); err != nil {
		return err
	}
	if _, err := s.loadAccount(ctx, accountID); err != nil {
		return err
	}
	revokedBy := p.Subject.ID
	if err := s.store.RevokeAuthSessionsForAccount(ctx, accountID, &revokedBy, "instance_admin_revoked_all"); err != nil {
		return err
	}
	return nil
}

// ListOrgMemberAccessSessionsInput selects a page of a member's organization
// access sessions in one organization.
type ListOrgMemberAccessSessionsInput struct {
	OrgID     int64
	AccountID int64
	Page      Page
}

// ListOrgMemberAccessSessions lists a member's organization access sessions to
// a caller holding org:write on it.
func (s *Service) ListOrgMemberAccessSessions(ctx context.Context, p access.Principal, in ListOrgMemberAccessSessionsInput) (pagination.Page[database.OrgAccessSession], error) {
	orgID := in.OrgID
	accountID := in.AccountID
	page := in.Page

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return pagination.Page[database.OrgAccessSession]{}, err
	}
	member, err := s.store.IsOrgMember(ctx, orgID, accountID)
	if err != nil {
		return pagination.Page[database.OrgAccessSession]{}, err
	}
	if !member {
		return pagination.Page[database.OrgAccessSession]{}, ErrNotFound
	}
	return s.store.ListOrgAccessSessionsPage(ctx, orgID, accountID, page.Page, page.PageSize)
}

// RevokeOrgMemberAccessSessionInput names one organization access session of a
// member.
type RevokeOrgMemberAccessSessionInput struct {
	OrgID     int64
	AccountID int64
	SessionID string
}

// RevokeOrgMemberAccessSession revokes one of a member's organization access
// sessions. It requires org:write; a session of another account or
// organization is reported as not found.
func (s *Service) RevokeOrgMemberAccessSession(ctx context.Context, p access.Principal, in RevokeOrgMemberAccessSessionInput) error {
	orgID := in.OrgID
	accountID := in.AccountID
	sessionID := in.SessionID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return err
	}
	session, found, err := s.store.GetOrgAccessSessionByID(ctx, strings.TrimSpace(sessionID), orgID, accountID)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	revokedBy := p.Subject.ID
	if err := s.store.RevokeOrgAccessSession(ctx, session.ID, orgID, &revokedBy, "org_admin_revoked"); err != nil {
		return err
	}
	return nil
}
