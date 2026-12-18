-- Business history is independent of transient inbox payloads and runtime context.
ALTER TABLE support_turns ADD COLUMN ticket_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE support_turns ADD COLUMN archive_input_cipher TEXT NOT NULL DEFAULT '';
UPDATE support_turns SET ticket_id=id WHERE kind='question' AND status<>'ignored';
CREATE INDEX idx_support_ticket_turns ON support_turns(tenant_id, channel_id, ticket_id, seq);
ALTER TABLE support_delivery_attempts ADD COLUMN archive_reply_cipher TEXT NOT NULL DEFAULT '';

CREATE TABLE support_ticket_images (
    turn_id VARCHAR(36) NOT NULL REFERENCES support_turns(id),
    number INTEGER NOT NULL,
    data_cipher TEXT NOT NULL,
    PRIMARY KEY(turn_id, number)
);
CREATE TABLE support_ticket_resolutions (
    tenant_id BIGINT NOT NULL,
    channel_id VARCHAR(36) NOT NULL,
    ticket_id VARCHAR(36) NOT NULL,
    resolved_ms BIGINT NOT NULL,
    actor VARCHAR(128) NOT NULL,
    PRIMARY KEY(tenant_id, channel_id, ticket_id)
);
