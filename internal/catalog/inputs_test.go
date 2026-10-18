package catalog

func updateInputFor(ref ConnRef, in UpdateInput) UpdateInput {
	in.Ref = ref
	return in
}

func updateEnvironmentInputFor(orgID, workspaceID, environmentID int64, in UpdateEnvironmentInput) UpdateEnvironmentInput {
	in.OrgID = orgID
	in.ScopeWorkspaceID = workspaceID
	in.EnvironmentID = environmentID
	return in
}

func updateWorkspaceInputFor(orgID, workspaceID int64, in UpdateWorkspaceInput) UpdateWorkspaceInput {
	in.ScopeOrgID = orgID
	in.WorkspaceID = workspaceID
	return in
}
