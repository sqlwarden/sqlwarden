ALTER TABLE instance_settings ADD COLUMN agent_max_action_seconds BIGINT NOT NULL DEFAULT 15 CHECK (agent_max_action_seconds BETWEEN 1 AND 9223372036);
ALTER TABLE instance_settings ADD COLUMN agent_max_result_rows INTEGER NOT NULL DEFAULT 500 CHECK (agent_max_result_rows > 0);
ALTER TABLE instance_settings ADD COLUMN agent_max_result_bytes BIGINT NOT NULL DEFAULT 10485760 CHECK (agent_max_result_bytes > 0);
ALTER TABLE instance_settings ADD COLUMN agent_max_actions_per_minute INTEGER NOT NULL DEFAULT 30 CHECK (agent_max_actions_per_minute > 0);

ALTER TABLE organization_runtime_settings ADD COLUMN agent_max_action_seconds BIGINT CHECK (agent_max_action_seconds BETWEEN 1 AND 9223372036);
ALTER TABLE organization_runtime_settings ADD COLUMN agent_max_result_rows INTEGER CHECK (agent_max_result_rows > 0);
ALTER TABLE organization_runtime_settings ADD COLUMN agent_max_result_bytes BIGINT CHECK (agent_max_result_bytes > 0);
ALTER TABLE organization_runtime_settings ADD COLUMN agent_max_actions_per_minute INTEGER CHECK (agent_max_actions_per_minute > 0);
