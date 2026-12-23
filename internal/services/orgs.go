package services

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/orgs"
	"github.com/sqlwarden/internal/platform/smtp"
	"github.com/sqlwarden/internal/settings"
	"github.com/uptrace/bun"
)

// orgStore adapts the application database and the enforcer's seeding to the
// orgs service store.
type orgStore struct {
	*database.DB
	enforcer *access.Enforcer
}

// CreateOwnedOrg creates the organization with its builtin roles and owner in
// one transaction.
func (s orgStore) CreateOwnedOrg(ctx context.Context, slug, name string, ownerAccountID int64) (database.Organization, error) {
	var org database.Organization
	err := s.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var err error
		org, err = createOwnedOrgWithExecutor(ctx, s.DB, s.enforcer, tx, slug, name, ownerAccountID)
		return err
	})
	if err != nil {
		return database.Organization{}, err
	}
	return org, nil
}

// AcceptOrganizationInvitation creates the account when newAccount is set, adds
// the member and marks the invitation accepted, all in one transaction.
func (s orgStore) AcceptOrganizationInvitation(ctx context.Context, invitation database.OrganizationInvitation, accountID int64, newAccount *orgs.InvitedAccount) (database.Account, error) {
	var account database.Account
	err := s.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		account = database.Account{ID: accountID}
		if newAccount != nil {
			hash := newAccount.PasswordHash
			created, err := s.InsertAccountWithExecutor(ctx, tx, newAccount.Email, newAccount.Name, &hash)
			if err != nil {
				return err
			}
			account = created
		}
		if err := s.AddOrgMemberWithExecutor(ctx, tx, invitation.OrgID, account.ID); err != nil {
			return err
		}
		accepted, err := s.MarkOrganizationInvitationAcceptedWithExecutor(ctx, tx, invitation.ID, account.ID)
		if err != nil {
			return err
		}
		if !accepted {
			return orgs.ErrInvitationUnavailable
		}
		return nil
	})
	if err != nil {
		return database.Account{}, err
	}
	return account, nil
}

// invitationMailer reports disabled delivery as orgs.ErrMailDisabled.
type invitationMailer struct{ live *settings.LiveMailer }

// SendOnce implements [orgs.Mailer].
func (m invitationMailer) SendOnce(recipient string, data any, templates ...string) error {
	err := m.live.SendOnce(recipient, data, templates...)
	if errors.Is(err, smtp.ErrDisabled) {
		return orgs.ErrMailDisabled
	}
	return err
}

// instanceBaseURL reads the public base URL from the current instance
// settings, so links follow runtime changes.
type instanceBaseURL struct{ settings *settings.Service }

// BaseURL implements [orgs.BaseURLSource].
func (b instanceBaseURL) BaseURL(ctx context.Context) (string, error) {
	in, err := b.settings.Instance(ctx)
	if err != nil {
		return "", err
	}
	return in.BaseURL, nil
}

// createOwnedOrgWithExecutor inserts an organization, adds the owner as a
// member, and seeds its builtin roles and owner binding through exec, so
// callers such as first-run setup can compose it into a larger transaction.
// The caller invalidates the organization's cached policy after commit.
func createOwnedOrgWithExecutor(ctx context.Context, db *database.DB, enforcer *access.Enforcer, exec bun.IDB, slug, name string, ownerAccountID int64) (database.Organization, error) {
	org, err := db.InsertOrgWithExecutor(ctx, exec, slug, name)
	if err != nil {
		return database.Organization{}, err
	}
	if err := db.AddOrgMemberWithExecutor(ctx, exec, org.ID, ownerAccountID); err != nil {
		return database.Organization{}, err
	}
	if err := enforcer.SeedOrgWithExecutor(ctx, exec, org.ID, ownerAccountID); err != nil {
		return database.Organization{}, err
	}
	return org, nil
}
