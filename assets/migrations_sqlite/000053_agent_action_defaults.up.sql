ALTER TABLE instance_settings RENAME COLUMN agent_max_action_seconds TO saved_seconds;
ALTER TABLE instance_settings RENAME COLUMN agent_max_actions_per_minute TO saved_rate;
ALTER TABLE instance_settings ADD COLUMN agent_max_action_seconds BIGINT NOT NULL DEFAULT 60 CHECK (agent_max_action_seconds BETWEEN 1 AND 9223372036);
ALTER TABLE instance_settings ADD COLUMN agent_max_actions_per_minute INTEGER NOT NULL DEFAULT 500 CHECK (agent_max_actions_per_minute > 0);
UPDATE instance_settings SET agent_max_action_seconds = saved_seconds, agent_max_actions_per_minute = saved_rate;
ALTER TABLE instance_settings DROP COLUMN saved_seconds;
ALTER TABLE instance_settings DROP COLUMN saved_rate;
