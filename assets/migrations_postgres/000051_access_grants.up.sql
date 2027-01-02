CREATE TABLE instance_identity (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    instance_id TEXT NOT NULL
);

INSERT INTO instance_identity (singleton, instance_id) VALUES (1, replace(gen_random_uuid()::text, '-', ''));

CREATE TABLE access_grants (
    id TEXT PRIMARY KEY NOT NULL,
    account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id BIGINT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    resource TEXT NOT NULL,
    client_id TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    max_rows INTEGER NOT NULL DEFAULT 0,
    max_bytes BIGINT NOT NULL DEFAULT 0,
    max_duration_ns BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX access_grants_account ON access_grants(account_id);
CREATE INDEX access_grants_org ON access_grants(org_id);

CREATE TABLE grant_selections (
    grant_id TEXT NOT NULL REFERENCES access_grants(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    resource_id BIGINT NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
    PRIMARY KEY (grant_id, kind, resource_id)
);

CREATE INDEX grant_selections_resource ON grant_selections(resource_id);

CREATE TABLE grant_permissions (
    grant_id TEXT NOT NULL REFERENCES access_grants(id) ON DELETE CASCADE,
    permission TEXT NOT NULL,
    PRIMARY KEY (grant_id, permission)
);

-- A personal access token inherits its grant's expiry.
CREATE TABLE personal_access_tokens (
    id TEXT PRIMARY KEY NOT NULL,
    grant_id TEXT NOT NULL REFERENCES access_grants(id) ON DELETE CASCADE,
    label TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    suffix TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    last_used_at TIMESTAMPTZ
);

CREATE INDEX personal_access_tokens_grant ON personal_access_tokens(grant_id);
