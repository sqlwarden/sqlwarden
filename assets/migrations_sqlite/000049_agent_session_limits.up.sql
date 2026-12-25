ALTER TABLE instance_settings ADD COLUMN agent_max_sessions_per_grant INTEGER NOT NULL DEFAULT 2 CHECK (agent_max_sessions_per_grant > 0);
ALTER TABLE instance_settings ADD COLUMN agent_max_sessions_per_account INTEGER NOT NULL DEFAULT 4 CHECK (agent_max_sessions_per_account > 0);
ALTER TABLE instance_settings ADD COLUMN agent_max_sessions_per_connection INTEGER NOT NULL DEFAULT 20 CHECK (agent_max_sessions_per_connection > 0);

ALTER TABLE organization_runtime_settings ADD COLUMN agent_max_sessions_per_grant INTEGER CHECK (agent_max_sessions_per_grant > 0);
ALTER TABLE organization_runtime_settings ADD COLUMN agent_max_sessions_per_account INTEGER CHECK (agent_max_sessions_per_account > 0);
ALTER TABLE organization_runtime_settings ADD COLUMN agent_max_sessions_per_connection INTEGER CHECK (agent_max_sessions_per_connection > 0);
