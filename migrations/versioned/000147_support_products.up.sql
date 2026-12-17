-- The editor commits one product at a time. Keep its releases, module pins,
-- signatures and directional compatibility rules together in immutable JSON
-- revisions. Head rows are the compare-and-swap guard for concurrent edits.
CREATE TABLE support_products (
    tenant_id BIGINT NOT NULL,
    id VARCHAR(128) NOT NULL,
    code VARCHAR(128) NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, code)
);

CREATE TABLE support_product_revisions (
    tenant_id BIGINT NOT NULL,
    product_id VARCHAR(128) NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    body TEXT NOT NULL,
    created_by VARCHAR(128) NOT NULL,
    created_ms BIGINT NOT NULL,
    PRIMARY KEY (tenant_id, product_id, revision),
    FOREIGN KEY (tenant_id, product_id) REFERENCES support_products(tenant_id, id)
);

-- Only current KB links are projected here. Unbinding removes a link, never
-- the original knowledge base, its content or another product's links.
CREATE TABLE support_product_resources (
    tenant_id BIGINT NOT NULL,
    product_id VARCHAR(128) NOT NULL,
    resource_type VARCHAR(24) NOT NULL,
    resource_ref VARCHAR(36) NOT NULL REFERENCES knowledge_bases(id),
    purpose VARCHAR(24) NOT NULL,
    PRIMARY KEY (tenant_id, product_id, resource_type, resource_ref, purpose),
    FOREIGN KEY (tenant_id, product_id) REFERENCES support_products(tenant_id, id)
);
CREATE INDEX idx_support_product_kb ON support_product_resources (tenant_id, resource_ref);

-- Reviewed item fingerprints and scopes only. Content stays in its native KB.
CREATE TABLE support_publication_sets (
    tenant_id BIGINT NOT NULL,
    product_id VARCHAR(128) NOT NULL,
    kb_id VARCHAR(36) NOT NULL,
    purpose VARCHAR(24) NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    body TEXT NOT NULL,
    reviewed_by VARCHAR(128) NOT NULL,
    reviewed_ms BIGINT NOT NULL,
    PRIMARY KEY (tenant_id, product_id, kb_id, purpose),
    FOREIGN KEY (tenant_id, product_id) REFERENCES support_products(tenant_id, id)
);
