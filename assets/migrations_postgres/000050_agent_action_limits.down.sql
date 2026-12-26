ALTER TABLE instance_settings
    DROP COLUMN agent_max_action_seconds,
    DROP COLUMN agent_max_result_rows,
    DROP COLUMN agent_max_result_bytes,
    DROP COLUMN agent_max_actions_per_minute;

ALTER TABLE organization_runtime_settings
    DROP COLUMN agent_max_action_seconds,
    DROP COLUMN agent_max_result_rows,
    DROP COLUMN agent_max_result_bytes,
    DROP COLUMN agent_max_actions_per_minute;
