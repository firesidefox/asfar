-- Read-only DingTalk snapshots and a durable manual/daily sync trigger.
CREATE TABLE support_directory_sync (
    tenant_id BIGINT NOT NULL,
    channel_id VARCHAR(36) NOT NULL REFERENCES im_channels(id),
    bot_identity VARCHAR(255) NOT NULL,
    requested_ms BIGINT NOT NULL DEFAULT 0,
    started_ms BIGINT NOT NULL DEFAULT 0,
    finished_ms BIGINT NOT NULL DEFAULT 0,
    lease_until BIGINT NOT NULL DEFAULT 0,
    connection_epoch BIGINT NOT NULL DEFAULT 0,
    snapshot_json TEXT NOT NULL DEFAULT '{}',
    PRIMARY KEY (tenant_id, channel_id, bot_identity)
);
