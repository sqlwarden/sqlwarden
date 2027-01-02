package settings

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/revocation"
	"github.com/sqlwarden/internal/validator"
)

// MCPPolicy returns the organization's controls only to holders of org:write.
func (s *Service) MCPPolicy(ctx context.Context, p access.Principal, orgID int64) (access.MCPPolicy, error) {
	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return access.MCPPolicy{}, err
	}
	return s.store.MCPPolicy(ctx, orgID)
}

// MCPChanges leaves omitted controls unchanged.
type MCPChanges struct {
	Enabled, ReadOnly, NativeExecution *bool
	MaxLifetimeDays                    *int
}

// MCPUpdate pairs the committed controls with the result of session cleanup.
type MCPUpdate struct {
	Policy     access.MCPPolicy
	Revocation revocation.Status
}

// UpdateMCPPolicy requires org:write. It commits the controls before stopping
// affected agent sessions and reports pending when cleanup is not confirmed.
func (s *Service) UpdateMCPPolicy(ctx context.Context, p access.Principal, orgID int64, in MCPChanges) (MCPUpdate, error) {
	result, changed, err := s.applyMCPPolicy(ctx, p, orgID, in)
	if err == nil && len(changed) > 0 {
		s.emitMCPPolicy(ctx, p, orgID, changed)
	}
	return result, err
}

// A relaxation must not admit sessions that an earlier restriction is about
// to sweep. The database lock ends at commit, before the runtime starts cleanup.
func (s *Service) lockMCPUpdate(ctx context.Context, orgID int64) (func(), error) {
	done := make(chan struct{})
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		current, busy := s.mcpUpdates.LoadOrStore(orgID, done)
		if !busy {
			return func() {
				s.mcpUpdates.Delete(orgID)
				close(done)
			}, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-current.(chan struct{}):
		}
	}
}

func (s *Service) applyMCPPolicy(ctx context.Context, p access.Principal, orgID int64, in MCPChanges) (MCPUpdate, []string, error) {
	unlock, err := s.lockMCPUpdate(ctx, orgID)
	if err != nil {
		return MCPUpdate{}, nil, err
	}
	defer unlock()
	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return MCPUpdate{}, nil, err
	}
	var v validator.Validator
	v.Check(in.Enabled != nil || in.ReadOnly != nil || in.NativeExecution != nil || in.MaxLifetimeDays != nil, "At least one setting is required.")
	if days := in.MaxLifetimeDays; days != nil {
		v.Check(*days >= 1 && *days <= access.MaxGrantLifetimeDays, "Choose 1 to 366 days.")
	}
	if v.HasErrors() {
		return MCPUpdate{}, nil, &ValidationError{Validator: v}
	}
	var result MCPUpdate
	var changed []string
	err = s.store.UpdateMCPPolicy(ctx, orgID, func(m access.MCPPolicy) access.MCPPolicy {
		if in.Enabled != nil && *in.Enabled != m.Enabled {
			m.Enabled = *in.Enabled
			changed = append(changed, "mcp_enabled")
		}
		if in.ReadOnly != nil && *in.ReadOnly != m.ReadOnly {
			m.ReadOnly = *in.ReadOnly
			changed = append(changed, "mcp_read_only")
		}
		if in.NativeExecution != nil && *in.NativeExecution != m.NativeExecution {
			m.NativeExecution = *in.NativeExecution
			changed = append(changed, "mcp_native_execution")
		}
		if in.MaxLifetimeDays != nil && *in.MaxLifetimeDays != m.MaxLifetimeDays {
			m.MaxLifetimeDays = *in.MaxLifetimeDays
			changed = append(changed, "mcp_max_lifetime_days")
		}
		result.Policy = m
		return m
	})
	if err != nil {
		return MCPUpdate{}, nil, err
	}
	// Repeating a restriction also waits for sessions still closing on a prior attempt.
	disable := in.Enabled != nil && !*in.Enabled
	if disable || (in.ReadOnly != nil && *in.ReadOnly) {
		result.Revocation = s.stopAgents(ctx, strconv.FormatInt(orgID, 10), !disable)
	} else if in.NativeExecution != nil && !*in.NativeExecution && s.stopNativeAgents != nil {
		result.Revocation = s.stopNativeAgents(ctx, strconv.FormatInt(orgID, 10))
	}
	return result, changed, nil
}

func (s *Service) emitMCPPolicy(ctx context.Context, p access.Principal, orgID int64, changed []string) {
	event := audit.Event{
		OccurredAt: time.Now().UTC(), Actor: audit.ActorFromPrincipal(p), OrgID: &orgID,
		Action: "org_settings.mcp_updated", Resource: "settings", ResourceID: strconv.FormatInt(orgID, 10),
		Outcome: audit.OutcomeSuccess, Metadata: map[string]string{"changed": strings.Join(changed, ",")},
	}
	if err := audit.Emit(context.WithoutCancel(ctx), s.audit, event); err != nil {
		s.logger.WarnContext(ctx, "audit write failed", "action", event.Action)
	}
}
