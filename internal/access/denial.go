package access

import "context"

// Reason codes a Denial carries. They are stable so audit queries can rely on
// them.
const (
	DenyReasonSubjectKind        = "subject_kind_not_allowed"
	DenyReasonOrgBinding         = "org_binding_mismatch"
	DenyReasonNotOrgMember       = "not_org_member"
	DenyReasonNotWorkspaceMember = "not_workspace_member"
	DenyReasonCeiling            = "credential_ceiling"
	DenyReasonMissingPermission  = "missing_permission"
	DenyReasonNotDelegated       = "operation_not_delegated"
	DenyReasonCredentialExpired  = "credential_expired"
	DenyReasonMCPDisabled        = "mcp_disabled"
	DenyReasonGrantLifetime      = "grant_lifetime_exceeded"
	DenyReasonGrantInvalid       = "grant_invalid"
	DenyReasonGrantRevoked       = "grant_revoked"
	DenyReasonGrantExpired       = "grant_expired"
	DenyReasonGrantOperation     = "grant_operation"
	DenyReasonGrantResource      = "grant_resource"
)

// Denial describes one refused authorization decision. Permission is empty
// for a membership denial and comma-joined when any of several permissions
// would have been enough. OrgID is zero when no organization is known, such as
// for an unknown grant.
type Denial struct {
	Principal    Principal
	OrgID        int64
	ResourceType string
	ResourceID   int64
	Permission   string
	Reason       string
}

// DenialRecorder receives every denial a Requirer decides. Recording is
// best-effort: it cannot change the decision, so implementations report their
// own failures instead of returning them.
type DenialRecorder interface {
	// RecordDenial records one refused operation. It cannot report a failure,
	// because recording must never change the outcome of the check.
	RecordDenial(ctx context.Context, d Denial)
}
