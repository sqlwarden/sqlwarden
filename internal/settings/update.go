package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/validator"
)

// Audit actions of settings changes.
const (
	ActionInstanceSettingsUpdated = "instance_settings.updated"
	ActionOrgSettingsUpdated      = "org_settings.updated"
	ActionOrgHistoryPurged        = "org_settings.history_purged"
	ActionOrgFavoritesPurged      = "org_settings.favorites_purged"
)

// ErrValidation is wrapped by every ValidationError.
var ErrValidation = errors.New("settings validation failed")

// ValidationError carries the field and general messages of a rejected
// update. Messages never include submitted values.
type ValidationError struct {
	Validator validator.Validator
}

func (e *ValidationError) Error() string { return ErrValidation.Error() }
func (e *ValidationError) Unwrap() error { return ErrValidation }

// Patch is a field that distinguishes absent (Set false), explicit null
// (Set true, Value nil), and a value.
type Patch[T any] struct {
	Set   bool
	Value *T
}

// UnmarshalJSON implements [json.Unmarshaler]. The decoder calls it only for a
// field that is present.
func (p *Patch[T]) UnmarshalJSON(data []byte) error {
	p.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		p.Value = nil
		return nil
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	p.Value = &value
	return nil
}

// UpdateInstanceInput changes the fields that are non-nil. SMTPPassword
// clears the stored password when set to null or empty.
type UpdateInstanceInput struct {
	InstanceName                  *string
	InstanceDescription           *string
	SupportEmail                  *string
	BaseURL                       *string
	JWTAccessTokenTTLSeconds      *int64
	SessionsRevocationEnabled     *bool
	AgentMaxSessionsPerGrant      *int
	AgentMaxSessionsPerAccount    *int
	AgentMaxSessionsPerConnection *int
	AgentMaxActionSeconds         *int64
	AgentSessionIdleSeconds       *int64
	AgentTransactionIdleSeconds   *int64
	AgentMaxResultRows            *int
	AgentMaxResultBytes           *int64
	AgentMaxActionsPerMinute      *int
	QueryMaxResultRows            *int
	QueryCursorPageSize           *int
	QueryMaxResultBytes           *int64
	ExportsSyncMaxBytes           *int64
	ExportsBackgroundMaxBytes     *int64
	FileRevisionsEnabled          *bool
	FileRevisionsKeepLatest       *int
	ErrorNotificationEmail        *string
	LogLevel                      *string
	DatabaseQueryTracingEnabled   *bool
	AccessLogsEnabled             *bool
	JobsWorkerCount               *int
	JobsPollIntervalSeconds       *int64
	JobsClaimLeaseSeconds         *int64
	JobsCompletedRetentionSeconds *int64
	SMTPEnabled                   *bool
	SMTPHost                      *string
	SMTPPort                      *int
	SMTPUsername                  *string
	SMTPPassword                  Patch[string]
	SMTPFrom                      *string
	QueryHistoryMode              *string
	QueryHistoryRetentionCount    *int
	QueryHistoryRetentionCountMax *int
	QueryFavoritesMode            *string
	SQLiteLocalTargetsEnabled     *bool
	SQLiteInMemoryTargetsEnabled  *bool
}

func (in UpdateInstanceInput) hasPatch() bool {
	return in.InstanceName != nil || in.InstanceDescription != nil || in.SupportEmail != nil ||
		in.BaseURL != nil || in.JWTAccessTokenTTLSeconds != nil || in.SessionsRevocationEnabled != nil ||
		in.AgentMaxSessionsPerGrant != nil ||
		in.AgentMaxSessionsPerAccount != nil ||
		in.AgentMaxSessionsPerConnection != nil ||
		in.AgentMaxActionSeconds != nil ||
		in.AgentSessionIdleSeconds != nil ||
		in.AgentTransactionIdleSeconds != nil ||
		in.AgentMaxResultRows != nil ||
		in.AgentMaxResultBytes != nil ||
		in.AgentMaxActionsPerMinute != nil ||
		in.QueryMaxResultRows != nil || in.QueryCursorPageSize != nil || in.QueryMaxResultBytes != nil ||
		in.ExportsSyncMaxBytes != nil || in.ExportsBackgroundMaxBytes != nil ||
		in.FileRevisionsEnabled != nil || in.FileRevisionsKeepLatest != nil ||
		in.ErrorNotificationEmail != nil || in.LogLevel != nil ||
		in.DatabaseQueryTracingEnabled != nil || in.AccessLogsEnabled != nil || in.JobsWorkerCount != nil ||
		in.JobsPollIntervalSeconds != nil || in.JobsClaimLeaseSeconds != nil ||
		in.JobsCompletedRetentionSeconds != nil || in.SMTPEnabled != nil ||
		in.SMTPHost != nil || in.SMTPPort != nil || in.SMTPUsername != nil ||
		in.SMTPPassword.Set || in.SMTPFrom != nil ||
		in.QueryHistoryMode != nil || in.QueryHistoryRetentionCount != nil ||
		in.QueryHistoryRetentionCountMax != nil || in.QueryFavoritesMode != nil ||
		in.SQLiteLocalTargetsEnabled != nil || in.SQLiteInMemoryTargetsEnabled != nil
}

// UpdateOrgInput changes the overrides that are Set. A null value clears the
// override so the organization inherits the instance value.
type UpdateOrgInput struct {
	OrgID int64

	AgentMaxSessionsPerGrant      Patch[int]
	AgentMaxSessionsPerAccount    Patch[int]
	AgentMaxSessionsPerConnection Patch[int]
	AgentMaxActionSeconds         Patch[int64]
	AgentSessionIdleSeconds       Patch[int64]
	AgentTransactionIdleSeconds   Patch[int64]
	AgentMaxResultRows            Patch[int]
	AgentMaxResultBytes           Patch[int64]
	AgentMaxActionsPerMinute      Patch[int]

	QueryMaxResultRows         Patch[int]
	QueryMaxResultBytes        Patch[int64]
	ExportsSyncMaxBytes        Patch[int64]
	ExportsBackgroundMaxBytes  Patch[int64]
	FileRevisionsEnabled       Patch[bool]
	FileRevisionsKeepLatest    Patch[int]
	QueryHistoryMode           Patch[string]
	QueryHistoryRetentionCount Patch[int]
	QueryFavoritesMode         Patch[string]
}

func (in UpdateOrgInput) hasPatch() bool {
	return in.AgentMaxSessionsPerGrant.Set ||
		in.AgentMaxSessionsPerAccount.Set ||
		in.AgentMaxSessionsPerConnection.Set ||
		in.AgentMaxActionSeconds.Set ||
		in.AgentSessionIdleSeconds.Set ||
		in.AgentTransactionIdleSeconds.Set ||
		in.AgentMaxResultRows.Set ||
		in.AgentMaxResultBytes.Set ||
		in.AgentMaxActionsPerMinute.Set ||
		in.QueryMaxResultRows.Set || in.QueryMaxResultBytes.Set ||
		in.ExportsSyncMaxBytes.Set || in.ExportsBackgroundMaxBytes.Set ||
		in.FileRevisionsEnabled.Set || in.FileRevisionsKeepLatest.Set ||
		in.QueryHistoryMode.Set || in.QueryHistoryRetentionCount.Set || in.QueryFavoritesMode.Set
}

// OrgView is an organization's stored overrides, the settings in force for
// it, and the instance settings that bound the overrides.
type OrgView struct {
	Overrides OrgOverrides
	Effective Effective
	Instance  Instance
}

// OrgUpdate is the result of UpdateOrg. The RowsRemain flags report stored
// history or favorites left behind when the effective mode stopped being
// backend.
type OrgUpdate struct {
	OrgView
	HistoryRowsRemain   bool
	FavoritesRowsRemain bool
}

// GetInstance returns the instance settings to an instance administrator.
func (s *Service) GetInstance(ctx context.Context, p access.Principal) (Instance, error) {
	if err := access.RequireInstanceAdmin(p); err != nil {
		return Instance{}, err
	}
	return s.Instance(ctx)
}

// UpdateInstance validates and stores an instance administrator's changes, then
// publishes the change on the instance settings topic.
func (s *Service) UpdateInstance(ctx context.Context, p access.Principal, in UpdateInstanceInput) (Instance, error) {
	if err := access.RequireInstanceAdmin(p); err != nil {
		return Instance{}, err
	}
	var v validator.Validator
	v.Check(in.hasPatch(), "At least one setting is required.")
	in.InstanceName = trimmed(in.InstanceName)
	in.InstanceDescription = trimmed(in.InstanceDescription)
	in.SupportEmail = trimmed(in.SupportEmail)
	in.BaseURL = trimmed(in.BaseURL)
	in.ErrorNotificationEmail = trimmed(in.ErrorNotificationEmail)
	in.SMTPHost = trimmed(in.SMTPHost)
	in.SMTPUsername = trimmed(in.SMTPUsername)
	in.SMTPFrom = trimmed(in.SMTPFrom)
	if in.LogLevel != nil {
		level := strings.ToLower(strings.TrimSpace(*in.LogLevel))
		in.LogLevel = &level
	}
	checkInstanceInput(&v, in)
	if v.HasErrors() {
		return Instance{}, &ValidationError{Validator: v}
	}

	if s == nil || s.store == nil {
		return Instance{}, ErrUnavailable
	}
	stored, err := s.store.UpdateInstanceSettings(ctx, func(row database.InstanceSettings, found bool) (database.InstanceSettings, error) {
		current, err := storedInstance(row, found)
		if err != nil {
			return database.InstanceSettings{}, err
		}
		next, err := s.applyInstanceInput(current, in)
		if err != nil {
			return database.InstanceSettings{}, err
		}
		if err := Validate(next); err != nil {
			v.AddError(err.Error())
		}
		if s.fileStorageMode == config.FilesStorageModeFile && next.FileRevisionsEnabled {
			v.AddFieldError("file_revisions_enabled", "File revisions are not supported with file storage mode.")
		}
		if v.HasErrors() {
			return database.InstanceSettings{}, &ValidationError{Validator: v}
		}
		return database.InstanceSettings(next), nil
	})
	if err != nil {
		return Instance{}, err
	}
	s.publishInstanceChange(ctx)
	s.emit(ctx, p, nil, ActionInstanceSettingsUpdated, InstanceKey, in.changedKeys())
	return Instance(stored), nil
}

// emit records a success event on a best-effort basis; the change already
// committed. changed names the settings touched and never carries values.
func (s *Service) emit(ctx context.Context, p access.Principal, orgID *int64, action, resourceID string, changed []string) {
	if s.audit == nil {
		return
	}
	event := audit.Event{
		OrgID:      orgID,
		Actor:      audit.ActorFromPrincipal(p),
		Action:     action,
		Resource:   "settings",
		ResourceID: resourceID,
		Outcome:    audit.OutcomeSuccess,
	}
	if len(changed) > 0 {
		event.Metadata = map[string]string{"changed": strings.Join(changed, ",")}
	}
	event.Metadata = audit.WithRequestMetadata(p, event.Metadata)
	if err := audit.Emit(ctx, s.audit, event); err != nil {
		s.logger.WarnContext(ctx, "settings audit failed", slog.String("action", action), slog.Any("error", err))
	}
}

// changedKeys names the settings the input sets, in a stable order.
func (in UpdateInstanceInput) changedKeys() []string {
	var keys []string
	for _, f := range []struct {
		key     string
		changed bool
	}{
		{"instance_name", in.InstanceName != nil},
		{"instance_description", in.InstanceDescription != nil},
		{"support_email", in.SupportEmail != nil},
		{"base_url", in.BaseURL != nil},
		{"jwt_access_token_ttl_seconds", in.JWTAccessTokenTTLSeconds != nil},
		{"sessions_revocation_enabled", in.SessionsRevocationEnabled != nil},
		{"agent_max_sessions_per_grant", in.AgentMaxSessionsPerGrant != nil},
		{"agent_max_sessions_per_account", in.AgentMaxSessionsPerAccount != nil},
		{"agent_max_sessions_per_connection", in.AgentMaxSessionsPerConnection != nil},
		{"agent_max_action_seconds", in.AgentMaxActionSeconds != nil},
		{"agent_session_idle_seconds", in.AgentSessionIdleSeconds != nil},
		{"agent_transaction_idle_seconds", in.AgentTransactionIdleSeconds != nil},
		{"agent_max_result_rows", in.AgentMaxResultRows != nil},
		{"agent_max_result_bytes", in.AgentMaxResultBytes != nil},
		{"agent_max_actions_per_minute", in.AgentMaxActionsPerMinute != nil},
		{"query_max_result_rows", in.QueryMaxResultRows != nil},
		{"query_cursor_page_size", in.QueryCursorPageSize != nil},
		{"query_max_result_bytes", in.QueryMaxResultBytes != nil},
		{"exports_sync_max_bytes", in.ExportsSyncMaxBytes != nil},
		{"exports_background_max_bytes", in.ExportsBackgroundMaxBytes != nil},
		{"file_revisions_enabled", in.FileRevisionsEnabled != nil},
		{"file_revisions_keep_latest", in.FileRevisionsKeepLatest != nil},
		{"error_notification_email", in.ErrorNotificationEmail != nil},
		{"log_level", in.LogLevel != nil},
		{"database_query_tracing_enabled", in.DatabaseQueryTracingEnabled != nil},
		{"access_logs_enabled", in.AccessLogsEnabled != nil},
		{"jobs_worker_count", in.JobsWorkerCount != nil},
		{"jobs_poll_interval_seconds", in.JobsPollIntervalSeconds != nil},
		{"jobs_claim_lease_seconds", in.JobsClaimLeaseSeconds != nil},
		{"jobs_completed_retention_seconds", in.JobsCompletedRetentionSeconds != nil},
		{"smtp_enabled", in.SMTPEnabled != nil},
		{"smtp_host", in.SMTPHost != nil},
		{"smtp_port", in.SMTPPort != nil},
		{"smtp_username", in.SMTPUsername != nil},
		{"smtp_password", in.SMTPPassword.Set},
		{"smtp_from", in.SMTPFrom != nil},
		{"query_history_mode", in.QueryHistoryMode != nil},
		{"query_history_retention_count", in.QueryHistoryRetentionCount != nil},
		{"query_history_retention_count_max", in.QueryHistoryRetentionCountMax != nil},
		{"query_favorites_mode", in.QueryFavoritesMode != nil},
		{"sqlite_local_targets_enabled", in.SQLiteLocalTargetsEnabled != nil},
		{"sqlite_in_memory_targets_enabled", in.SQLiteInMemoryTargetsEnabled != nil},
	} {
		if f.changed {
			keys = append(keys, f.key)
		}
	}
	return keys
}

// changedKeys names the overrides the input sets, in a stable order.
func (in UpdateOrgInput) changedKeys() []string {
	var keys []string
	for _, f := range []struct {
		key     string
		changed bool
	}{
		{"agent_max_sessions_per_grant", in.AgentMaxSessionsPerGrant.Set},
		{"agent_max_sessions_per_account", in.AgentMaxSessionsPerAccount.Set},
		{"agent_max_sessions_per_connection", in.AgentMaxSessionsPerConnection.Set},
		{"agent_max_action_seconds", in.AgentMaxActionSeconds.Set},
		{"agent_session_idle_seconds", in.AgentSessionIdleSeconds.Set},
		{"agent_transaction_idle_seconds", in.AgentTransactionIdleSeconds.Set},
		{"agent_max_result_rows", in.AgentMaxResultRows.Set},
		{"agent_max_result_bytes", in.AgentMaxResultBytes.Set},
		{"agent_max_actions_per_minute", in.AgentMaxActionsPerMinute.Set},
		{"query_max_result_rows", in.QueryMaxResultRows.Set},
		{"query_max_result_bytes", in.QueryMaxResultBytes.Set},
		{"exports_sync_max_bytes", in.ExportsSyncMaxBytes.Set},
		{"exports_background_max_bytes", in.ExportsBackgroundMaxBytes.Set},
		{"file_revisions_enabled", in.FileRevisionsEnabled.Set},
		{"file_revisions_keep_latest", in.FileRevisionsKeepLatest.Set},
		{"query_history_mode", in.QueryHistoryMode.Set},
		{"query_history_retention_count", in.QueryHistoryRetentionCount.Set},
		{"query_favorites_mode", in.QueryFavoritesMode.Set},
	} {
		if f.changed {
			keys = append(keys, f.key)
		}
	}
	return keys
}

func trimmed(value *string) *string {
	if value == nil {
		return nil
	}
	out := strings.TrimSpace(*value)
	return &out
}

func checkInstanceInput(v *validator.Validator, in UpdateInstanceInput) {
	checkGeneralInput(v, in)
	checkQueryAndExportInput(v, in)
	checkJobsInput(v, in)
	checkSMTPInput(v, in)
}

func checkGeneralInput(v *validator.Validator, in UpdateInstanceInput) {
	if in.InstanceName != nil {
		v.CheckField(*in.InstanceName != "", "instance_name", "Instance name is required.")
		v.CheckField(validator.MaxRunes(*in.InstanceName, 120), "instance_name", "Instance name must be 120 characters or fewer.")
	}
	if in.InstanceDescription != nil {
		v.CheckField(validator.MaxRunes(*in.InstanceDescription, 500), "instance_description", "Description must be 500 characters or fewer.")
	}
	if in.SupportEmail != nil {
		v.CheckField(*in.SupportEmail == "" || validator.IsEmail(*in.SupportEmail), "support_email", "Support email must be a valid email address.")
	}
	if in.BaseURL != nil {
		v.CheckField(*in.BaseURL != "" && validator.IsURL(*in.BaseURL), "base_url", "Base URL must be a valid URL.")
	}
	if in.JWTAccessTokenTTLSeconds != nil {
		v.CheckField(*in.JWTAccessTokenTTLSeconds > 0 && *in.JWTAccessTokenTTLSeconds <= MaxDurationSeconds, "jwt_access_token_ttl_seconds", "Access token lifetime is outside the supported range.")
	}
	if in.FileRevisionsKeepLatest != nil {
		v.CheckField(*in.FileRevisionsKeepLatest >= 0, "file_revisions_keep_latest", "Revision retention must be 0 or greater.")
	}
	if in.ErrorNotificationEmail != nil {
		v.CheckField(*in.ErrorNotificationEmail == "" || validator.IsEmail(*in.ErrorNotificationEmail), "error_notification_email", "Error notification email must be a valid email address.")
	}
	if in.LogLevel != nil {
		v.CheckField(config.IsSupportedLogLevel(*in.LogLevel), "log_level", "Log level must be debug, info, warn, or error.")
	}
}

func checkQueryAndExportInput(v *validator.Validator, in UpdateInstanceInput) {
	if in.AgentMaxSessionsPerGrant != nil {
		v.CheckField(*in.AgentMaxSessionsPerGrant > 0, "agent_max_sessions_per_grant", "Agent session limit per grant must be greater than 0.")
	}
	if in.AgentMaxSessionsPerAccount != nil {
		v.CheckField(*in.AgentMaxSessionsPerAccount > 0, "agent_max_sessions_per_account", "Agent session limit per account must be greater than 0.")
	}
	if in.AgentMaxSessionsPerConnection != nil {
		v.CheckField(*in.AgentMaxSessionsPerConnection > 0, "agent_max_sessions_per_connection", "Agent session limit per connection must be greater than 0.")
	}
	if in.AgentMaxActionSeconds != nil {
		v.CheckField(*in.AgentMaxActionSeconds > 0 && *in.AgentMaxActionSeconds <= MaxDurationSeconds, "agent_max_action_seconds", "Time limit for an agent action is outside the supported range.")
	}
	if in.AgentSessionIdleSeconds != nil {
		v.CheckField(*in.AgentSessionIdleSeconds > 0 && *in.AgentSessionIdleSeconds <= MaxDurationSeconds, "agent_session_idle_seconds", "Time limit for an idle agent session is outside the supported range.")
	}
	if in.AgentTransactionIdleSeconds != nil {
		v.CheckField(*in.AgentTransactionIdleSeconds > 0 && *in.AgentTransactionIdleSeconds <= MaxDurationSeconds, "agent_transaction_idle_seconds", "Time limit for an idle agent transaction is outside the supported range.")
	}
	if in.AgentMaxResultRows != nil {
		v.CheckField(*in.AgentMaxResultRows > 0, "agent_max_result_rows", "Row limit for an agent action must be greater than 0.")
	}
	if in.AgentMaxResultBytes != nil {
		v.CheckField(*in.AgentMaxResultBytes > 0, "agent_max_result_bytes", "Byte limit for an agent action must be greater than 0.")
	}
	if in.AgentMaxActionsPerMinute != nil {
		v.CheckField(*in.AgentMaxActionsPerMinute > 0, "agent_max_actions_per_minute", "Agent actions per minute must be greater than 0.")
	}
	if in.QueryMaxResultRows != nil {
		v.CheckField(*in.QueryMaxResultRows > 0, "query_max_result_rows", "Query row limit must be greater than 0.")
	}
	if in.QueryCursorPageSize != nil {
		v.CheckField(*in.QueryCursorPageSize > 0, "query_cursor_page_size", "Query cursor page size must be greater than 0.")
	}
	if in.QueryMaxResultBytes != nil {
		v.CheckField(*in.QueryMaxResultBytes > 0, "query_max_result_bytes", "Query byte limit must be greater than 0.")
	}
	if in.ExportsSyncMaxBytes != nil {
		v.CheckField(*in.ExportsSyncMaxBytes > 0, "exports_sync_max_bytes", "Synchronous export limit must be greater than 0.")
	}
	if in.ExportsBackgroundMaxBytes != nil {
		v.CheckField(*in.ExportsBackgroundMaxBytes >= 0, "exports_background_max_bytes", "Background export limit must be 0 or greater.")
	}
	if in.QueryHistoryMode != nil {
		v.CheckField(IsSupportedHistoryMode(*in.QueryHistoryMode), "query_history_mode", "Query history mode must be backend, local, or off.")
	}
	if in.QueryHistoryRetentionCount != nil {
		v.CheckField(*in.QueryHistoryRetentionCount >= 1, "query_history_retention_count", "Retention count must be at least 1.")
	}
	if in.QueryHistoryRetentionCountMax != nil {
		v.CheckField(*in.QueryHistoryRetentionCountMax >= 1, "query_history_retention_count_max", "Retention count maximum must be at least 1.")
	}
	if in.QueryFavoritesMode != nil {
		v.CheckField(IsSupportedHistoryMode(*in.QueryFavoritesMode), "query_favorites_mode", "Query favorites mode must be backend, local, or off.")
	}
}

func checkJobsInput(v *validator.Validator, in UpdateInstanceInput) {
	if in.JobsWorkerCount != nil {
		v.CheckField(*in.JobsWorkerCount > 0 && *in.JobsWorkerCount <= 256, "jobs_worker_count", "Worker count must be between 1 and 256.")
	}
	if in.JobsPollIntervalSeconds != nil {
		v.CheckField(*in.JobsPollIntervalSeconds > 0 && *in.JobsPollIntervalSeconds <= 3600, "jobs_poll_interval_seconds", "Poll interval must be between 1 and 3600 seconds.")
	}
	if in.JobsClaimLeaseSeconds != nil {
		v.CheckField(*in.JobsClaimLeaseSeconds > 0 && *in.JobsClaimLeaseSeconds <= 86400, "jobs_claim_lease_seconds", "Claim lease must be between 1 and 86400 seconds.")
	}
	if in.JobsCompletedRetentionSeconds != nil {
		v.CheckField(*in.JobsCompletedRetentionSeconds > 0 && *in.JobsCompletedRetentionSeconds <= 31536000, "jobs_completed_retention_seconds", "Completed job retention must be between 1 and 31536000 seconds.")
	}
}

func checkSMTPInput(v *validator.Validator, in UpdateInstanceInput) {
	if in.SMTPHost != nil {
		v.CheckField(validator.MaxRunes(*in.SMTPHost, 253), "smtp_host", "SMTP host must be 253 characters or fewer.")
	}
	if in.SMTPPort != nil {
		v.CheckField(*in.SMTPPort > 0 && *in.SMTPPort <= 65535, "smtp_port", "SMTP port must be between 1 and 65535.")
	}
	if in.SMTPUsername != nil {
		v.CheckField(validator.MaxRunes(*in.SMTPUsername, 320), "smtp_username", "SMTP username must be 320 characters or fewer.")
	}
	if in.SMTPPassword.Value != nil {
		v.CheckField(validator.MaxRunes(*in.SMTPPassword.Value, 4096), "smtp_password", "SMTP password is too long.")
	}
	if in.SMTPFrom != nil {
		v.CheckField(validator.MaxRunes(*in.SMTPFrom, 500), "smtp_from", "SMTP sender must be 500 characters or fewer.")
	}
}

func setIf[T any](dst *T, value *T) {
	if value != nil {
		*dst = *value
	}
}

func applyAgentSettings(next *Instance, in UpdateInstanceInput) {
	setIf(&next.AgentMaxSessionsPerGrant, in.AgentMaxSessionsPerGrant)
	setIf(&next.AgentMaxSessionsPerAccount, in.AgentMaxSessionsPerAccount)
	setIf(&next.AgentMaxSessionsPerConnection, in.AgentMaxSessionsPerConnection)
	setIf(&next.AgentMaxActionSeconds, in.AgentMaxActionSeconds)
	setIf(&next.AgentSessionIdleSeconds, in.AgentSessionIdleSeconds)
	setIf(&next.AgentTransactionIdleSeconds, in.AgentTransactionIdleSeconds)
	setIf(&next.AgentMaxResultRows, in.AgentMaxResultRows)
	setIf(&next.AgentMaxResultBytes, in.AgentMaxResultBytes)
	setIf(&next.AgentMaxActionsPerMinute, in.AgentMaxActionsPerMinute)
}

// applyInstanceInput returns current with in applied. A new SMTP password is
// sealed before it leaves this function and is never returned in plaintext.
func (s *Service) applyInstanceInput(current Instance, in UpdateInstanceInput) (Instance, error) {
	next := current
	setIf(&next.InstanceName, in.InstanceName)
	setIf(&next.InstanceDescription, in.InstanceDescription)
	setIf(&next.SupportEmail, in.SupportEmail)
	setIf(&next.BaseURL, in.BaseURL)
	setIf(&next.JWTAccessTokenTTLSeconds, in.JWTAccessTokenTTLSeconds)
	setIf(&next.SessionsRevocationEnabled, in.SessionsRevocationEnabled)
	applyAgentSettings(&next, in)
	setIf(&next.QueryMaxResultRows, in.QueryMaxResultRows)
	setIf(&next.QueryCursorPageSize, in.QueryCursorPageSize)
	setIf(&next.QueryMaxResultBytes, in.QueryMaxResultBytes)
	setIf(&next.ExportsSyncMaxBytes, in.ExportsSyncMaxBytes)
	setIf(&next.ExportsBackgroundMaxBytes, in.ExportsBackgroundMaxBytes)
	setIf(&next.FileRevisionsEnabled, in.FileRevisionsEnabled)
	setIf(&next.FileRevisionsKeepLatest, in.FileRevisionsKeepLatest)
	setIf(&next.ErrorNotificationEmail, in.ErrorNotificationEmail)
	setIf(&next.LogLevel, in.LogLevel)
	setIf(&next.DatabaseQueryTracingEnabled, in.DatabaseQueryTracingEnabled)
	setIf(&next.AccessLogsEnabled, in.AccessLogsEnabled)
	setIf(&next.JobsWorkerCount, in.JobsWorkerCount)
	setIf(&next.JobsPollIntervalSeconds, in.JobsPollIntervalSeconds)
	setIf(&next.JobsClaimLeaseSeconds, in.JobsClaimLeaseSeconds)
	setIf(&next.JobsCompletedRetentionSeconds, in.JobsCompletedRetentionSeconds)
	setIf(&next.SMTPEnabled, in.SMTPEnabled)
	setIf(&next.SMTPHost, in.SMTPHost)
	setIf(&next.SMTPPort, in.SMTPPort)
	setIf(&next.SMTPUsername, in.SMTPUsername)
	setIf(&next.SMTPFrom, in.SMTPFrom)
	if in.SMTPPassword.Set {
		next.SMTPPasswordEncrypted = ""
		if in.SMTPPassword.Value != nil && *in.SMTPPassword.Value != "" {
			if s.sealer == nil {
				return Instance{}, errors.New("settings: secret sealer is not configured")
			}
			sealed, err := s.sealer.Encrypt(*in.SMTPPassword.Value)
			if err != nil {
				return Instance{}, err
			}
			next.SMTPPasswordEncrypted = sealed
		}
	}
	setIf(&next.QueryHistoryMode, in.QueryHistoryMode)
	setIf(&next.QueryHistoryRetentionCount, in.QueryHistoryRetentionCount)
	setIf(&next.QueryHistoryRetentionCountMax, in.QueryHistoryRetentionCountMax)
	setIf(&next.QueryFavoritesMode, in.QueryFavoritesMode)
	setIf(&next.SQLiteLocalTargetsEnabled, in.SQLiteLocalTargetsEnabled)
	setIf(&next.SQLiteInMemoryTargetsEnabled, in.SQLiteInMemoryTargetsEnabled)
	return next, nil
}

// GetOrgInput names the organization whose settings are read.
type GetOrgInput struct {
	OrgID int64
}

// GetOrg returns an organization's runtime settings to a member holding
// org:read.
func (s *Service) GetOrg(ctx context.Context, p access.Principal, in GetOrgInput) (OrgView, error) {
	orgID := in.OrgID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgRead); err != nil {
		return OrgView{}, err
	}
	overrides, _, err := s.store.GetOrganizationRuntimeSettings(ctx, orgID)
	if err != nil {
		return OrgView{}, err
	}
	instance, err := s.Instance(ctx)
	if err != nil {
		return OrgView{}, err
	}
	effective := applyOrgOverrides(EffectiveFromInstance(instance), OrgOverrides(overrides))
	return OrgView{Overrides: OrgOverrides(overrides), Effective: effective, Instance: instance}, nil
}

// UpdateOrg validates and stores a member's override changes. The member must
// hold org:write.
func (s *Service) UpdateOrg(ctx context.Context, p access.Principal, in UpdateOrgInput) (OrgUpdate, error) {
	orgID := in.OrgID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return OrgUpdate{}, err
	}
	var v validator.Validator
	v.Check(in.hasPatch(), "At least one setting is required.")
	if v.HasErrors() {
		return OrgUpdate{}, &ValidationError{Validator: v}
	}

	instance, err := s.Instance(ctx)
	if err != nil {
		return OrgUpdate{}, err
	}
	validateOrgOverrides(&v, in.applyTo(OrgOverrides{}), instance)
	if v.HasErrors() {
		return OrgUpdate{}, &ValidationError{Validator: v}
	}
	var previous Effective
	stored, err := s.store.UpdateOrganizationRuntimeSettings(ctx, orgID, func(row database.OrganizationRuntimeSettings, _ bool) (database.OrganizationRuntimeSettings, error) {
		overrides := in.applyTo(OrgOverrides(row))
		previous = applyOrgOverrides(EffectiveFromInstance(instance), OrgOverrides(row))
		return database.OrganizationRuntimeSettings(overrides), nil
	})
	if err != nil {
		return OrgUpdate{}, err
	}
	s.emit(ctx, p, &orgID, ActionOrgSettingsUpdated, strconv.FormatInt(orgID, 10), in.changedKeys())
	effective := applyOrgOverrides(EffectiveFromInstance(instance), OrgOverrides(stored))
	out := OrgUpdate{OrgView: OrgView{Overrides: OrgOverrides(stored), Effective: effective, Instance: instance}}
	if previous.QueryHistoryMode == HistoryModeBackend && effective.QueryHistoryMode != HistoryModeBackend {
		if out.HistoryRowsRemain, err = s.store.QueryHistoryHasRowsForOrg(ctx, orgID); err != nil {
			return OrgUpdate{}, err
		}
	}
	if previous.QueryFavoritesMode == HistoryModeBackend && effective.QueryFavoritesMode != HistoryModeBackend {
		if out.FavoritesRowsRemain, err = s.store.QueryFavoritesHasRowsForOrg(ctx, orgID); err != nil {
			return OrgUpdate{}, err
		}
	}
	return out, nil
}

func (in UpdateOrgInput) applyTo(overrides OrgOverrides) OrgOverrides {
	overrides.OrgID = in.OrgID
	applyPatch(&overrides.AgentMaxSessionsPerGrant, in.AgentMaxSessionsPerGrant)
	applyPatch(&overrides.AgentMaxSessionsPerAccount, in.AgentMaxSessionsPerAccount)
	applyPatch(&overrides.AgentMaxSessionsPerConnection, in.AgentMaxSessionsPerConnection)
	applyPatch(&overrides.AgentMaxActionSeconds, in.AgentMaxActionSeconds)
	applyPatch(&overrides.AgentSessionIdleSeconds, in.AgentSessionIdleSeconds)
	applyPatch(&overrides.AgentTransactionIdleSeconds, in.AgentTransactionIdleSeconds)
	applyPatch(&overrides.AgentMaxResultRows, in.AgentMaxResultRows)
	applyPatch(&overrides.AgentMaxResultBytes, in.AgentMaxResultBytes)
	applyPatch(&overrides.AgentMaxActionsPerMinute, in.AgentMaxActionsPerMinute)
	applyPatch(&overrides.QueryMaxResultRows, in.QueryMaxResultRows)
	applyPatch(&overrides.QueryMaxResultBytes, in.QueryMaxResultBytes)
	applyPatch(&overrides.ExportsSyncMaxBytes, in.ExportsSyncMaxBytes)
	applyPatch(&overrides.ExportsBackgroundMaxBytes, in.ExportsBackgroundMaxBytes)
	applyPatch(&overrides.FileRevisionsEnabled, in.FileRevisionsEnabled)
	applyPatch(&overrides.FileRevisionsKeepLatest, in.FileRevisionsKeepLatest)
	applyPatch(&overrides.QueryHistoryMode, in.QueryHistoryMode)
	applyPatch(&overrides.QueryHistoryRetentionCount, in.QueryHistoryRetentionCount)
	applyPatch(&overrides.QueryFavoritesMode, in.QueryFavoritesMode)
	return overrides
}

func applyPatch[T any](dst **T, patch Patch[T]) {
	if patch.Set {
		*dst = patch.Value
	}
}

// PurgeOrgHistoryInput names the organization whose stored query history is
// deleted for every account.
type PurgeOrgHistoryInput struct {
	OrgID int64
}

// PurgeOrgHistory deletes every backend-stored query history row of the
// organization, typically after its history mode stopped being backend. The
// member must hold org:write.
func (s *Service) PurgeOrgHistory(ctx context.Context, p access.Principal, in PurgeOrgHistoryInput) error {
	orgID := in.OrgID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return err
	}
	if err := s.store.ClearQueryHistoryForOrg(ctx, orgID); err != nil {
		return err
	}
	s.emit(ctx, p, &orgID, ActionOrgHistoryPurged, strconv.FormatInt(orgID, 10), nil)
	return nil
}

// PurgeOrgFavoritesInput names the organization whose stored favorites are
// deleted for every account.
type PurgeOrgFavoritesInput struct {
	OrgID int64
}

// PurgeOrgFavorites deletes every backend-stored query favorite of the
// organization. The member must hold org:write.
func (s *Service) PurgeOrgFavorites(ctx context.Context, p access.Principal, in PurgeOrgFavoritesInput) error {
	orgID := in.OrgID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return err
	}
	if err := s.store.ClearQueryFavoritesForOrg(ctx, orgID); err != nil {
		return err
	}
	s.emit(ctx, p, &orgID, ActionOrgFavoritesPurged, strconv.FormatInt(orgID, 10), nil)
	return nil
}
