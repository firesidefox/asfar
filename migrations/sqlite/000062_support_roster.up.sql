-- One immutable revision per channel edit. Commit the group settings,
-- directory and calendar together so a dispatcher never reads a partial swap.
CREATE TABLE support_roster_revisions (
    tenant_id BIGINT NOT NULL,
    channel_id VARCHAR(36) NOT NULL REFERENCES im_channels(id),
    revision BIGINT NOT NULL CHECK (revision > 0),
    bot_identity VARCHAR(255) NOT NULL,
    groups_json TEXT NOT NULL,
    edited_by VARCHAR(128) NOT NULL,
    edited_ms BIGINT NOT NULL,
    PRIMARY KEY (tenant_id, channel_id, revision)
);

CREATE TABLE support_developers (
    tenant_id BIGINT NOT NULL,
    channel_id VARCHAR(36) NOT NULL,
    revision BIGINT NOT NULL,
    staff_id VARCHAR(128) NOT NULL,
    name VARCHAR(128) NOT NULL,
    enabled BOOLEAN NOT NULL,
    PRIMARY KEY (tenant_id, channel_id, revision, staff_id),
    FOREIGN KEY (tenant_id, channel_id, revision)
        REFERENCES support_roster_revisions(tenant_id, channel_id, revision)
);

CREATE TABLE support_duties (
    tenant_id BIGINT NOT NULL,
    channel_id VARCHAR(36) NOT NULL,
    revision BIGINT NOT NULL,
    product_id VARCHAR(128) NOT NULL,
    duty_date VARCHAR(10) NOT NULL,
    staff_id VARCHAR(128) NOT NULL,
    PRIMARY KEY (tenant_id, channel_id, revision, product_id, duty_date, staff_id),
    FOREIGN KEY (tenant_id, channel_id, revision, staff_id)
        REFERENCES support_developers(tenant_id, channel_id, revision, staff_id),
    FOREIGN KEY (tenant_id, product_id) REFERENCES support_products(tenant_id, id)
);
