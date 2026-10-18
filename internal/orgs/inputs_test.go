package orgs_test

import "github.com/sqlwarden/internal/orgs"

func createTeamInputFor(orgID int64, in orgs.CreateTeamInput) orgs.CreateTeamInput {
	in.OrgID = orgID
	return in
}

func updateTeamInputFor(orgID int64, slug string, in orgs.UpdateTeamInput) orgs.UpdateTeamInput {
	in.OrganizationID = orgID
	in.TeamSlug = slug
	return in
}
