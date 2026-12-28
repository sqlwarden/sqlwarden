ALTER TABLE instance_settings ADD COLUMN agent_session_idle_seconds BIGINT NOT NULL DEFAULT 600 CHECK (agent_session_idle_seconds BETWEEN 1 AND 9223372036);
ALTER TABLE organization_runtime_settings ADD COLUMN agent_session_idle_seconds BIGINT CHECK (agent_session_idle_seconds BETWEEN 1 AND 9223372036);
ALTER TABLE instance_settings ADD COLUMN agent_transaction_idle_seconds BIGINT NOT NULL DEFAULT 120 CHECK (agent_transaction_idle_seconds BETWEEN 1 AND 9223372036);
ALTER TABLE organization_runtime_settings ADD COLUMN agent_transaction_idle_seconds BIGINT CHECK (agent_transaction_idle_seconds BETWEEN 1 AND 9223372036);
