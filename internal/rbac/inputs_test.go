package rbac_test

import "github.com/sqlwarden/internal/rbac"

func listRolesInputFor(orgID int64, in rbac.ListRolesInput) rbac.ListRolesInput {
	in.OrgID = orgID
	return in
}
func createRoleInputFor(orgID int64, in rbac.CreateRoleInput) rbac.CreateRoleInput {
	in.OrgID = orgID
	return in
}
func updateRoleInputFor(orgID, roleID int64, in rbac.UpdateRoleInput) rbac.UpdateRoleInput {
	in.OrgID, in.RoleID = orgID, roleID
	return in
}
func grantPolicyInputFor(orgID int64, in rbac.GrantPolicyInput) rbac.GrantPolicyInput {
	in.OrgID = orgID
	return in
}
func listWorkspaceRolesInputFor(orgID, workspaceID int64, in rbac.ListWorkspaceRolesInput) rbac.ListWorkspaceRolesInput {
	in.OrgID, in.WorkspaceID = orgID, workspaceID
	return in
}
func createWorkspaceRoleInputFor(orgID, workspaceID int64, in rbac.CreateWorkspaceRoleInput) rbac.CreateWorkspaceRoleInput {
	in.OrgID, in.WorkspaceID = orgID, workspaceID
	return in
}
func grantWorkspacePolicyInputFor(orgID, workspaceID int64, in rbac.GrantWorkspacePolicyInput) rbac.GrantWorkspacePolicyInput {
	in.OrgID, in.WorkspaceID = orgID, workspaceID
	return in
}
func updateWorkspaceRoleInputFor(orgID, workspaceID, roleID int64, in rbac.UpdateRoleInput) rbac.UpdateWorkspaceRoleInput {
	return rbac.UpdateWorkspaceRoleInput{OrgID: orgID, WorkspaceID: workspaceID, RoleID: roleID, UpdateRoleInput: in}
}
