-- An escalation task is created as 'registered'. It is invisible to
-- delivery until its turn commits an exact decision on every matter.
ALTER TABLE support_delivery_tasks ADD COLUMN business_date VARCHAR(10) NOT NULL DEFAULT '';
ALTER TABLE support_delivery_tasks ADD COLUMN with_reply BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE support_delivery_tasks ADD COLUMN staff_json TEXT NOT NULL DEFAULT '';
ALTER TABLE support_delivery_tasks ADD COLUMN reason VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE support_delivery_tasks ADD COLUMN resolved_ms BIGINT NOT NULL DEFAULT 0;
ALTER TABLE support_delivery_tasks ADD COLUMN fallback_for VARCHAR(128) NOT NULL DEFAULT '';
ALTER TABLE support_delivery_tasks ADD COLUMN decision_revision BIGINT NOT NULL DEFAULT 1;

CREATE TABLE support_matters (
    id VARCHAR(36) PRIMARY KEY,
    event_id VARCHAR(36) NOT NULL REFERENCES support_delivery_tasks(id),
    case_id VARCHAR(36) NOT NULL,
    object_ref VARCHAR(128) NOT NULL,
    execution_epoch BIGINT NOT NULL,
    status VARCHAR(24) NOT NULL,
    supersedes VARCHAR(36) NOT NULL DEFAULT '',
    request_cipher TEXT NOT NULL,
    decision_cipher TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_support_matter_event ON support_matters(event_id, status);
CREATE INDEX idx_support_matter_case ON support_matters(case_id, event_id);

CREATE TABLE support_delivery_attempts (
    task_id VARCHAR(36) NOT NULL REFERENCES support_delivery_tasks(id),
    attempt_no BIGINT NOT NULL,
    decision_revision BIGINT NOT NULL,
    status VARCHAR(24) NOT NULL,
    reason VARCHAR(64) NOT NULL DEFAULT '',
    staff_json TEXT NOT NULL DEFAULT '',
    message_id VARCHAR(256) NOT NULL DEFAULT '',
    started_ms BIGINT NOT NULL,
    handed_ms BIGINT NOT NULL DEFAULT 0,
    finished_ms BIGINT NOT NULL DEFAULT 0,
    late_status VARCHAR(24) NOT NULL DEFAULT '',
    PRIMARY KEY(task_id, attempt_no)
);

CREATE TABLE support_delivery_actions (
    id VARCHAR(36) PRIMARY KEY,
    task_id VARCHAR(36) NOT NULL REFERENCES support_delivery_tasks(id),
    attempt_no BIGINT NOT NULL,
    actor VARCHAR(128) NOT NULL,
    action VARCHAR(24) NOT NULL,
    reason TEXT NOT NULL,
    created_ms BIGINT NOT NULL
);
CREATE INDEX idx_support_action_task ON support_delivery_actions(task_id,attempt_no);
