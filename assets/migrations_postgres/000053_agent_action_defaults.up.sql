ALTER TABLE instance_settings
    ALTER COLUMN agent_max_action_seconds SET DEFAULT 60,
    ALTER COLUMN agent_max_actions_per_minute SET DEFAULT 500;
