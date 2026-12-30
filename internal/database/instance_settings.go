package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
)

// Defaults of the instance settings, used until an administrator changes them.
// A background export limit of zero means no limit.
const (
	DefaultJWTAccessTokenTTLSeconds      int64 = 86400
	DefaultAgentMaxSessionsPerGrant            = 2
	DefaultAgentMaxSessionsPerAccount          = 4
	DefaultAgentMaxSessionsPerConnection       = 20
	DefaultAgentMaxActionSeconds               = 60
	DefaultAgentSessionIdleSeconds             = 600
	DefaultAgentTransactionIdleSeconds         = 120
	DefaultAgentMaxResultRows                  = 500
	DefaultAgentMaxResultBytes                 = 10485760
	DefaultAgentMaxActionsPerMinute            = 500
	DefaultQueryMaxResultRows                  = 10000
	DefaultQueryCursorPageSize                 = 200
	DefaultQueryMaxResultBytes           int64 = 26214400
	DefaultExportsSyncMaxBytes           int64 = 104857600
	DefaultExportsBackgroundMaxBytes     int64 = 0
	DefaultFileRevisionsKeepLatest             = 50
	DefaultJobsWorkerCount                     = 16
	DefaultJobsPollIntervalSeconds       int64 = 1
	DefaultJobsClaimLeaseSeconds         int64 = 300
	DefaultJobsCompletedRetentionSeconds int64 = 604800
	DefaultSMTPPort                            = 25
	DefaultQueryHistoryRetentionCount          = 500
	DefaultQueryHistoryRetentionCountMax       = 5000
)

// InstanceSettings is the single row of settings that administrators change at
// run time.
type InstanceSettings struct {
	ID                            int64     `bun:",pk" json:"-"`
	InstanceName                  string    `json:"instance_name"`
	InstanceDescription           string    `json:"instance_description"`
	SupportEmail                  string    `json:"support_email"`
	BaseURL                       string    `json:"base_url"`
	JWTAccessTokenTTLSeconds      int64     `bun:",notnull" json:"jwt_access_token_ttl_seconds"`
	SessionsRevocationEnabled     bool      `bun:",notnull" json:"sessions_revocation_enabled"`
	AgentMaxSessionsPerGrant      int       `bun:",notnull" json:"agent_max_sessions_per_grant"`
	AgentMaxSessionsPerAccount    int       `bun:",notnull" json:"agent_max_sessions_per_account"`
	AgentMaxSessionsPerConnection int       `bun:",notnull" json:"agent_max_sessions_per_connection"`
	AgentMaxActionSeconds         int64     `bun:",notnull" json:"agent_max_action_seconds"`
	AgentSessionIdleSeconds       int64     `bun:",notnull" json:"agent_session_idle_seconds"`
	AgentTransactionIdleSeconds   int64     `bun:",notnull" json:"agent_transaction_idle_seconds"`
	AgentMaxResultRows            int       `bun:",notnull" json:"agent_max_result_rows"`
	AgentMaxResultBytes           int64     `bun:",notnull" json:"agent_max_result_bytes"`
	AgentMaxActionsPerMinute      int       `bun:",notnull" json:"agent_max_actions_per_minute"`
	QueryMaxResultRows            int       `bun:",notnull" json:"query_max_result_rows"`
	QueryCursorPageSize           int       `bun:",notnull" json:"query_cursor_page_size"`
	QueryMaxResultBytes           int64     `bun:",notnull" json:"query_max_result_bytes"`
	ExportsSyncMaxBytes           int64     `bun:",notnull" json:"exports_sync_max_bytes"`
	ExportsBackgroundMaxBytes     int64     `bun:",notnull" json:"exports_background_max_bytes"`
	FileRevisionsEnabled          bool      `bun:",notnull" json:"file_revisions_enabled"`
	FileRevisionsKeepLatest       int       `bun:",notnull" json:"file_revisions_keep_latest"`
	ErrorNotificationEmail        string    `bun:",notnull" json:"error_notification_email"`
	LogLevel                      string    `bun:",notnull" json:"log_level"`
	DatabaseQueryTracingEnabled   bool      `bun:",notnull" json:"database_query_tracing_enabled"`
	AccessLogsEnabled             bool      `bun:",notnull" json:"access_logs_enabled"`
	JobsWorkerCount               int       `bun:",notnull" json:"jobs_worker_count"`
	JobsPollIntervalSeconds       int64     `bun:",notnull" json:"jobs_poll_interval_seconds"`
	JobsClaimLeaseSeconds         int64     `bun:",notnull" json:"jobs_claim_lease_seconds"`
	JobsCompletedRetentionSeconds int64     `bun:",notnull" json:"jobs_completed_retention_seconds"`
	SMTPEnabled                   bool      `bun:",notnull" json:"smtp_enabled"`
	SMTPHost                      string    `bun:",notnull" json:"smtp_host"`
	SMTPPort                      int       `bun:",notnull" json:"smtp_port"`
	SMTPUsername                  string    `bun:",notnull" json:"smtp_username"`
	SMTPPasswordEncrypted         string    `bun:",notnull" json:"-"`
	SMTPFrom                      string    `bun:",notnull" json:"smtp_from"`
	QueryHistoryMode              string    `bun:",notnull" json:"query_history_mode"`
	QueryHistoryRetentionCount    int       `bun:",notnull" json:"query_history_retention_count"`
	QueryHistoryRetentionCountMax int       `bun:",notnull" json:"query_history_retention_count_max"`
	QueryFavoritesMode            string    `bun:",notnull" json:"query_favorites_mode"`
	SQLiteLocalTargetsEnabled     bool      `bun:"sqlite_local_targets_enabled,notnull" json:"sqlite_local_targets_enabled"`
	SQLiteInMemoryTargetsEnabled  bool      `bun:"sqlite_memory_targets_enabled,notnull" json:"sqlite_memory_targets_enabled"`
	CreatedAt                     time.Time `bun:",notnull" json:"created_at"`
	UpdatedAt                     time.Time `bun:",notnull" json:"updated_at"`
}

// OrganizationRuntimeSettings holds an organization's overrides of the instance
// settings. A nil field inherits the instance value.
type OrganizationRuntimeSettings struct {
	bun.BaseModel `bun:"table:organization_runtime_settings"`

	OrgID int64 `bun:",pk" json:"-"`

	AgentMaxSessionsPerGrant      *int   `json:"agent_max_sessions_per_grant"`
	AgentMaxSessionsPerAccount    *int   `json:"agent_max_sessions_per_account"`
	AgentMaxSessionsPerConnection *int   `json:"agent_max_sessions_per_connection"`
	AgentMaxActionSeconds         *int64 `json:"agent_max_action_seconds"`
	AgentSessionIdleSeconds       *int64 `json:"agent_session_idle_seconds"`
	AgentTransactionIdleSeconds   *int64 `json:"agent_transaction_idle_seconds"`
	AgentMaxResultRows            *int   `json:"agent_max_result_rows"`
	AgentMaxResultBytes           *int64 `json:"agent_max_result_bytes"`
	AgentMaxActionsPerMinute      *int   `json:"agent_max_actions_per_minute"`

	QueryMaxResultRows         *int      `json:"query_max_result_rows"`
	QueryMaxResultBytes        *int64    `json:"query_max_result_bytes"`
	ExportsSyncMaxBytes        *int64    `json:"exports_sync_max_bytes"`
	ExportsBackgroundMaxBytes  *int64    `json:"exports_background_max_bytes"`
	FileRevisionsEnabled       *bool     `json:"file_revisions_enabled"`
	FileRevisionsKeepLatest    *int      `json:"file_revisions_keep_latest"`
	QueryHistoryMode           *string   `json:"query_history_mode"`
	QueryHistoryRetentionCount *int      `json:"query_history_retention_count"`
	QueryFavoritesMode         *string   `json:"query_favorites_mode"`
	CreatedAt                  time.Time `bun:",notnull" json:"created_at"`
	UpdatedAt                  time.Time `bun:",notnull" json:"updated_at"`
}

// DefaultInstanceSettings returns the settings of an instance that has stored
// none.
func DefaultInstanceSettings() InstanceSettings {
	return InstanceSettings{
		ID:                            1,
		InstanceName:                  "SQLWarden",
		JWTAccessTokenTTLSeconds:      DefaultJWTAccessTokenTTLSeconds,
		SessionsRevocationEnabled:     true,
		AgentMaxSessionsPerGrant:      DefaultAgentMaxSessionsPerGrant,
		AgentMaxSessionsPerAccount:    DefaultAgentMaxSessionsPerAccount,
		AgentMaxSessionsPerConnection: DefaultAgentMaxSessionsPerConnection,
		AgentMaxActionSeconds:         DefaultAgentMaxActionSeconds,
		AgentSessionIdleSeconds:       DefaultAgentSessionIdleSeconds,
		AgentTransactionIdleSeconds:   DefaultAgentTransactionIdleSeconds,
		AgentMaxResultRows:            DefaultAgentMaxResultRows,
		AgentMaxResultBytes:           DefaultAgentMaxResultBytes,
		AgentMaxActionsPerMinute:      DefaultAgentMaxActionsPerMinute,
		QueryMaxResultRows:            DefaultQueryMaxResultRows,
		QueryCursorPageSize:           DefaultQueryCursorPageSize,
		QueryMaxResultBytes:           DefaultQueryMaxResultBytes,
		ExportsSyncMaxBytes:           DefaultExportsSyncMaxBytes,
		ExportsBackgroundMaxBytes:     DefaultExportsBackgroundMaxBytes,
		FileRevisionsEnabled:          true,
		FileRevisionsKeepLatest:       DefaultFileRevisionsKeepLatest,
		LogLevel:                      "info",
		JobsWorkerCount:               DefaultJobsWorkerCount,
		JobsPollIntervalSeconds:       DefaultJobsPollIntervalSeconds,
		JobsClaimLeaseSeconds:         DefaultJobsClaimLeaseSeconds,
		JobsCompletedRetentionSeconds: DefaultJobsCompletedRetentionSeconds,
		SMTPPort:                      DefaultSMTPPort,
		QueryHistoryMode:              "backend",
		QueryHistoryRetentionCount:    DefaultQueryHistoryRetentionCount,
		QueryHistoryRetentionCountMax: DefaultQueryHistoryRetentionCountMax,
		QueryFavoritesMode:            "backend",
		SQLiteLocalTargetsEnabled:     true,
	}
}

// GetInstanceSettings returns the stored settings, or false when none have been
// saved.
func (db *DB) GetInstanceSettings(ctx context.Context) (InstanceSettings, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return getInstanceSettings(ctx, db)
}

func getInstanceSettings(ctx context.Context, idb bun.IDB) (InstanceSettings, bool, error) {
	var settings InstanceSettings
	err := idb.NewSelect().Model(&settings).Where("id = 1").Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return InstanceSettings{}, false, nil
	}
	if err != nil {
		return InstanceSettings{}, false, err
	}
	return settings, true, nil
}

// UpsertInstanceSettings replaces the stored settings and returns the saved
// row.
func (db *DB) UpsertInstanceSettings(ctx context.Context, settings InstanceSettings) (InstanceSettings, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return upsertInstanceSettings(ctx, db, settings)
}

// UpdateInstanceSettings reads the instance settings, passes them to fn, and
// stores what fn returns, in one transaction that holds the instance settings
// write lock, so concurrent updates apply one after another instead of the
// later one overwriting the earlier one with a stale read. found reports
// whether the row exists. An error from fn rolls back and is returned as is.
func (db *DB) UpdateInstanceSettings(ctx context.Context, fn func(current InstanceSettings, found bool) (InstanceSettings, error)) (InstanceSettings, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	lock, err := db.writeLock()
	if err != nil {
		return InstanceSettings{}, err
	}
	var stored InstanceSettings
	err = db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lock.InstanceSettings(ctx, tx); err != nil {
			return err
		}
		current, found, err := getInstanceSettings(ctx, tx)
		if err != nil {
			return err
		}
		next, err := fn(current, found)
		if err != nil {
			return err
		}
		stored, err = upsertInstanceSettings(ctx, tx, next)
		return err
	})
	if err != nil {
		return InstanceSettings{}, err
	}
	return stored, nil
}

func upsertInstanceSettings(ctx context.Context, idb bun.IDB, settings InstanceSettings) (InstanceSettings, error) {
	settings.ID = 1
	now := time.Now()
	settings.CreatedAt = now
	settings.UpdatedAt = now

	_, err := idb.NewInsert().
		Model(&settings).
		On("CONFLICT (id) DO UPDATE").
		Set("instance_name = EXCLUDED.instance_name").
		Set("instance_description = EXCLUDED.instance_description").
		Set("support_email = EXCLUDED.support_email").
		Set("base_url = EXCLUDED.base_url").
		Set("jwt_access_token_ttl_seconds = EXCLUDED.jwt_access_token_ttl_seconds").
		Set("sessions_revocation_enabled = EXCLUDED.sessions_revocation_enabled").
		Set("agent_max_sessions_per_grant = EXCLUDED.agent_max_sessions_per_grant").
		Set("agent_max_sessions_per_account = EXCLUDED.agent_max_sessions_per_account").
		Set("agent_max_sessions_per_connection = EXCLUDED.agent_max_sessions_per_connection").
		Set("agent_max_action_seconds = EXCLUDED.agent_max_action_seconds").
		Set("agent_session_idle_seconds = EXCLUDED.agent_session_idle_seconds").
		Set("agent_transaction_idle_seconds = EXCLUDED.agent_transaction_idle_seconds").
		Set("agent_max_result_rows = EXCLUDED.agent_max_result_rows").
		Set("agent_max_result_bytes = EXCLUDED.agent_max_result_bytes").
		Set("agent_max_actions_per_minute = EXCLUDED.agent_max_actions_per_minute").
		Set("query_max_result_rows = EXCLUDED.query_max_result_rows").
		Set("query_cursor_page_size = EXCLUDED.query_cursor_page_size").
		Set("query_max_result_bytes = EXCLUDED.query_max_result_bytes").
		Set("exports_sync_max_bytes = EXCLUDED.exports_sync_max_bytes").
		Set("exports_background_max_bytes = EXCLUDED.exports_background_max_bytes").
		Set("file_revisions_enabled = EXCLUDED.file_revisions_enabled").
		Set("file_revisions_keep_latest = EXCLUDED.file_revisions_keep_latest").
		Set("error_notification_email = EXCLUDED.error_notification_email").
		Set("log_level = EXCLUDED.log_level").
		Set("database_query_tracing_enabled = EXCLUDED.database_query_tracing_enabled").
		Set("access_logs_enabled = EXCLUDED.access_logs_enabled").
		Set("jobs_worker_count = EXCLUDED.jobs_worker_count").
		Set("jobs_poll_interval_seconds = EXCLUDED.jobs_poll_interval_seconds").
		Set("jobs_claim_lease_seconds = EXCLUDED.jobs_claim_lease_seconds").
		Set("jobs_completed_retention_seconds = EXCLUDED.jobs_completed_retention_seconds").
		Set("smtp_enabled = EXCLUDED.smtp_enabled").
		Set("smtp_host = EXCLUDED.smtp_host").
		Set("smtp_port = EXCLUDED.smtp_port").
		Set("smtp_username = EXCLUDED.smtp_username").
		Set("smtp_password_encrypted = EXCLUDED.smtp_password_encrypted").
		Set("smtp_from = EXCLUDED.smtp_from").
		Set("query_history_mode = EXCLUDED.query_history_mode").
		Set("query_history_retention_count = EXCLUDED.query_history_retention_count").
		Set("query_history_retention_count_max = EXCLUDED.query_history_retention_count_max").
		Set("query_favorites_mode = EXCLUDED.query_favorites_mode").
		Set("sqlite_local_targets_enabled = EXCLUDED.sqlite_local_targets_enabled").
		Set("sqlite_memory_targets_enabled = EXCLUDED.sqlite_memory_targets_enabled").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)
	if err != nil {
		return InstanceSettings{}, err
	}

	current, _, err := getInstanceSettings(ctx, idb)
	if err != nil {
		return InstanceSettings{}, err
	}
	return current, nil
}

// InitializeInstanceBaseURL persists the deployment bootstrap URL exactly once.
// The conditional update keeps the database authoritative when multiple nodes start together.
func (db *DB) InitializeInstanceBaseURL(ctx context.Context, baseURL string) (InstanceSettings, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	_, err := db.NewUpdate().
		Table("instance_settings").
		Set("base_url = ?", baseURL).
		Set("updated_at = ?", time.Now()).
		Where("id = 1").
		Where("base_url = ''").
		Exec(ctx)
	if err != nil {
		return InstanceSettings{}, err
	}

	settings, found, err := db.GetInstanceSettings(ctx)
	if err != nil {
		return InstanceSettings{}, err
	}
	if !found {
		return InstanceSettings{}, sql.ErrNoRows
	}
	return settings, nil
}

// GetOrganizationRuntimeSettings returns the overrides of the organization, or
// false when it has none.
func (db *DB) GetOrganizationRuntimeSettings(ctx context.Context, orgID int64) (OrganizationRuntimeSettings, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return getOrganizationRuntimeSettings(ctx, db, orgID)
}

func getOrganizationRuntimeSettings(ctx context.Context, idb bun.IDB, orgID int64) (OrganizationRuntimeSettings, bool, error) {
	var settings OrganizationRuntimeSettings
	err := idb.NewSelect().Model(&settings).Where("org_id = ?", orgID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return OrganizationRuntimeSettings{OrgID: orgID}, false, nil
	}
	if err != nil {
		return OrganizationRuntimeSettings{}, false, err
	}
	return settings, true, nil
}

// UpsertOrganizationRuntimeSettings replaces the overrides of the organization
// and returns the saved row.
func (db *DB) UpsertOrganizationRuntimeSettings(ctx context.Context, settings OrganizationRuntimeSettings) (OrganizationRuntimeSettings, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return upsertOrganizationRuntimeSettings(ctx, db, settings)
}

// UpdateOrganizationRuntimeSettings reads orgID's overrides, passes them to
// fn, and stores what fn returns, in one transaction that holds orgID's
// settings write lock. found reports whether a row exists; when it does not,
// current carries only OrgID. An error from fn rolls back and is returned as
// is.
func (db *DB) UpdateOrganizationRuntimeSettings(ctx context.Context, orgID int64, fn func(current OrganizationRuntimeSettings, found bool) (OrganizationRuntimeSettings, error)) (OrganizationRuntimeSettings, error) {
	var stored OrganizationRuntimeSettings
	err := db.withOrgSettings(ctx, orgID, func(ctx context.Context, tx bun.Tx) error {
		current, found, err := getOrganizationRuntimeSettings(ctx, tx, orgID)
		if err != nil {
			return err
		}
		next, err := fn(current, found)
		if err != nil {
			return err
		}
		next.OrgID = orgID
		stored, err = upsertOrganizationRuntimeSettings(ctx, tx, next)
		return err
	})
	if err != nil {
		return OrganizationRuntimeSettings{}, err
	}
	return stored, nil
}

func (db *DB) withOrgSettings(ctx context.Context, orgID int64, fn func(context.Context, bun.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	lock, err := db.writeLock()
	if err != nil {
		return err
	}
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lock.OrgSettings(ctx, tx, orgID); err != nil {
			return err
		}
		return fn(ctx, tx)
	})
}

// MCPPolicy returns the organization's current policy, including defaults when no overrides exist.
func (db *DB) MCPPolicy(ctx context.Context, orgID int64) (access.MCPPolicy, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	return mcpPolicy(ctx, db, orgID)
}

func mcpPolicy(ctx context.Context, db bun.IDB, orgID int64) (access.MCPPolicy, error) {
	var p access.MCPPolicy
	err := db.QueryRowContext(ctx, `
        SELECT mcp_enabled, mcp_read_only, mcp_native_execution, mcp_max_lifetime_days
        FROM organization_runtime_settings WHERE org_id = ?`, orgID).
		Scan(&p.Enabled, &p.ReadOnly, &p.NativeExecution, &p.MaxLifetimeDays)
	if errors.Is(err, sql.ErrNoRows) {
		return access.MCPPolicy{MaxLifetimeDays: access.MaxGrantLifetimeDays}, nil
	}
	return p, err
}

// UpdateMCPPolicy applies change under the organization's settings lock without
// changing other overrides. An unchanged policy performs no write.
func (db *DB) UpdateMCPPolicy(ctx context.Context, orgID int64, change func(access.MCPPolicy) access.MCPPolicy) error {
	return db.withOrgSettings(ctx, orgID, func(ctx context.Context, tx bun.Tx) error {
		current, err := mcpPolicy(ctx, tx, orgID)
		if err != nil {
			return err
		}
		next := change(current)
		if next == current {
			return nil
		}
		_, err = tx.ExecContext(ctx, `
            INSERT INTO organization_runtime_settings (org_id, mcp_enabled, mcp_read_only, mcp_native_execution, mcp_max_lifetime_days)
            VALUES (?, ?, ?, ?, ?)
            ON CONFLICT (org_id) DO UPDATE SET
                mcp_enabled = EXCLUDED.mcp_enabled,
                mcp_read_only = EXCLUDED.mcp_read_only,
                mcp_native_execution = EXCLUDED.mcp_native_execution,
                mcp_max_lifetime_days = EXCLUDED.mcp_max_lifetime_days,
                updated_at = CURRENT_TIMESTAMP`, orgID, next.Enabled, next.ReadOnly, next.NativeExecution, next.MaxLifetimeDays)
		return err
	})
}

func upsertOrganizationRuntimeSettings(ctx context.Context, idb bun.IDB, settings OrganizationRuntimeSettings) (OrganizationRuntimeSettings, error) {
	now := time.Now()
	settings.CreatedAt = now
	settings.UpdatedAt = now
	_, err := idb.NewInsert().Model(&settings).
		On("CONFLICT (org_id) DO UPDATE").
		Set("agent_max_sessions_per_grant = EXCLUDED.agent_max_sessions_per_grant").
		Set("agent_max_sessions_per_account = EXCLUDED.agent_max_sessions_per_account").
		Set("agent_max_sessions_per_connection = EXCLUDED.agent_max_sessions_per_connection").
		Set("agent_max_action_seconds = EXCLUDED.agent_max_action_seconds").
		Set("agent_session_idle_seconds = EXCLUDED.agent_session_idle_seconds").
		Set("agent_transaction_idle_seconds = EXCLUDED.agent_transaction_idle_seconds").
		Set("agent_max_result_rows = EXCLUDED.agent_max_result_rows").
		Set("agent_max_result_bytes = EXCLUDED.agent_max_result_bytes").
		Set("agent_max_actions_per_minute = EXCLUDED.agent_max_actions_per_minute").
		Set("query_max_result_rows = EXCLUDED.query_max_result_rows").
		Set("query_max_result_bytes = EXCLUDED.query_max_result_bytes").
		Set("exports_sync_max_bytes = EXCLUDED.exports_sync_max_bytes").
		Set("exports_background_max_bytes = EXCLUDED.exports_background_max_bytes").
		Set("file_revisions_enabled = EXCLUDED.file_revisions_enabled").
		Set("file_revisions_keep_latest = EXCLUDED.file_revisions_keep_latest").
		Set("query_history_mode = EXCLUDED.query_history_mode").
		Set("query_history_retention_count = EXCLUDED.query_history_retention_count").
		Set("query_favorites_mode = EXCLUDED.query_favorites_mode").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)
	if err != nil {
		return OrganizationRuntimeSettings{}, err
	}
	current, _, err := getOrganizationRuntimeSettings(ctx, idb, settings.OrgID)
	return current, err
}
