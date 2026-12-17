DROP TABLE support_delivery_actions;
DROP TABLE support_delivery_attempts;
DROP TABLE support_matters;
-- Earlier binaries cannot safely deliver a multi-product result.
UPDATE support_turns SET status='blocked' WHERE status IN ('running','committed')
    AND id IN (SELECT turn_id FROM support_delivery_tasks WHERE kind='escalation');
UPDATE support_delivery_tasks SET status='blocked' WHERE kind='escalation' AND status IN ('registered','pending','sending');
ALTER TABLE support_delivery_tasks DROP COLUMN business_date;
ALTER TABLE support_delivery_tasks DROP COLUMN with_reply;
ALTER TABLE support_delivery_tasks DROP COLUMN staff_json;
ALTER TABLE support_delivery_tasks DROP COLUMN reason;
ALTER TABLE support_delivery_tasks DROP COLUMN resolved_ms;
ALTER TABLE support_delivery_tasks DROP COLUMN fallback_for;
ALTER TABLE support_delivery_tasks DROP COLUMN decision_revision;
