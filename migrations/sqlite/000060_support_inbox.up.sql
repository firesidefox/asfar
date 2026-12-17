-- Opt-in only. Existing channels stay on the native IM pipeline.
ALTER TABLE im_channels ADD COLUMN scenario VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE im_channels ADD COLUMN binding_revision BIGINT NOT NULL DEFAULT 1;
ALTER TABLE im_channels ADD COLUMN connection_epoch BIGINT NOT NULL DEFAULT 1;

-- Retained separately from the replaceable native session mapping.
CREATE TABLE support_session_state (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    platform VARCHAR(20) NOT NULL,
    channel_id VARCHAR(36) NOT NULL,
    chat_id VARCHAR(128) NOT NULL,
    user_id VARCHAR(128) NOT NULL,
    agent_id VARCHAR(36) NOT NULL,
    active_session_id VARCHAR(36) NOT NULL DEFAULT '',
    session_epoch BIGINT NOT NULL DEFAULT 1,
    clear_cutoff BIGINT NOT NULL DEFAULT 0,
    latest_at BIGINT NOT NULL DEFAULT 0,
    next_seq BIGINT NOT NULL DEFAULT 0,
    context_cipher TEXT NOT NULL DEFAULT '',
    UNIQUE(tenant_id, platform, channel_id, chat_id, user_id, agent_id)
);

-- All times below are Unix milliseconds. Private input and staged results
-- are encrypted before persistence, including attachment and reply references.
CREATE TABLE support_turns (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    platform VARCHAR(20) NOT NULL,
    channel_id VARCHAR(36) NOT NULL,
    chat_id VARCHAR(128) NOT NULL,
    source_message_id VARCHAR(256) NOT NULL,
    source_created_at BIGINT NOT NULL,
    bot_identity VARCHAR(255) NOT NULL,
    binding_revision BIGINT NOT NULL,
    state_id VARCHAR(36) NOT NULL REFERENCES support_session_state(id),
    session_epoch BIGINT NOT NULL,
    seq BIGINT NOT NULL,
    kind VARCHAR(24) NOT NULL,
    target_turn_id VARCHAR(36) NOT NULL DEFAULT '',
    status VARCHAR(20) NOT NULL,
    failure_code VARCHAR(32) NOT NULL DEFAULT '',
    execution_epoch BIGINT NOT NULL DEFAULT 0,
    lease_until BIGINT NOT NULL DEFAULT 0,
    input_cipher TEXT NOT NULL DEFAULT '',
    result_cipher TEXT NOT NULL DEFAULT '',
    created_ms BIGINT NOT NULL,
    UNIQUE(tenant_id, platform, channel_id, chat_id, source_message_id),
    UNIQUE(state_id, seq)
);
CREATE INDEX idx_support_queue ON support_turns(tenant_id, channel_id, status, created_ms);

CREATE TABLE support_delivery_tasks (
    id VARCHAR(36) PRIMARY KEY,
    turn_id VARCHAR(36) NOT NULL REFERENCES support_turns(id),
    kind VARCHAR(20) NOT NULL,
    target VARCHAR(128) NOT NULL,
    status VARCHAR(20) NOT NULL,
    attempt_no BIGINT NOT NULL DEFAULT 0,
    started_ms BIGINT NOT NULL DEFAULT 0,
    message_id VARCHAR(256) NOT NULL DEFAULT '',
    UNIQUE(turn_id, kind, target)
);
CREATE INDEX idx_support_ready ON support_delivery_tasks(status, turn_id);
