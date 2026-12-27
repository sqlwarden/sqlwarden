ALTER TABLE organization_runtime_settings ADD COLUMN mcp_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE organization_runtime_settings ADD COLUMN mcp_read_only BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE organization_runtime_settings ADD COLUMN mcp_max_lifetime_days INTEGER NOT NULL DEFAULT 366 CHECK (mcp_max_lifetime_days BETWEEN 1 AND 366);
