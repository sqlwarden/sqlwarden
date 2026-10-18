package settings_test

import "github.com/sqlwarden/internal/settings"

func updateOrgInputFor(orgID int64, in settings.UpdateOrgInput) settings.UpdateOrgInput {
	in.OrgID = orgID
	return in
}
