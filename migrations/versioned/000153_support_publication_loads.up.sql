-- Loaded configuration only. No credentials, documents or message text.
CREATE TABLE support_publication_loads (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    channel_id VARCHAR(36) NOT NULL,
    binding_revision BIGINT NOT NULL,
    connection_epoch BIGINT NOT NULL,
    loaded_ms BIGINT NOT NULL,
    profile TEXT NOT NULL,
    manifest TEXT NOT NULL
);
CREATE INDEX idx_support_publication_loads ON support_publication_loads (tenant_id, channel_id, binding_revision, id);
