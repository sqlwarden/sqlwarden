package services

import (
	"context"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
)

// orgSessionStore is the metadata surface the Requirer reads organization
// access sessions and the sign-in session revocation setting through.
type orgSessionStore interface {
	GetInstanceSettings(ctx context.Context) (database.InstanceSettings, bool, error)
	GetOrgAccessSession(ctx context.Context, authSessionID string, orgID, accountID int64) (database.OrgAccessSession, bool, error)
}

type orgSessionsAdapter struct {
	store orgSessionStore
}

var _ access.OrgSessions = orgSessionsAdapter{}

// OrgSession reports enforcement off when the instance settings row is
// missing, matching organization entry, which reads the same setting.
func (a orgSessionsAdapter) OrgSession(ctx context.Context, authSessionID string, orgID, accountID int64) (access.OrgSession, bool, bool, error) {
	if a.store == nil {
		return access.OrgSession{}, false, false, errDirectoryStoreNotConfigured
	}
	in, found, err := a.store.GetInstanceSettings(ctx)
	if err != nil {
		return access.OrgSession{}, false, false, err
	}
	if !found || !in.SessionsRevocationEnabled {
		return access.OrgSession{}, false, false, nil
	}
	session, found, err := a.store.GetOrgAccessSession(ctx, authSessionID, orgID, accountID)
	if err != nil || !found {
		return access.OrgSession{}, false, true, err
	}
	return access.OrgSession{RevokedAt: session.RevokedAt, ExpiresAt: session.ExpiresAt}, true, true, nil
}
