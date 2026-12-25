ALTER TABLE instance_settings
    DROP COLUMN agent_max_sessions_per_grant,
    DROP COLUMN agent_max_sessions_per_account,
    DROP COLUMN agent_max_sessions_per_connection;

ALTER TABLE organization_runtime_settings
    DROP COLUMN agent_max_sessions_per_grant,
    DROP COLUMN agent_max_sessions_per_account,
    DROP COLUMN agent_max_sessions_per_connection;
