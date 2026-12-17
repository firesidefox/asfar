DROP TABLE support_delivery_tasks;
DROP TABLE support_turns;
DROP TABLE support_session_state;
ALTER TABLE im_channels DROP COLUMN connection_epoch;
ALTER TABLE im_channels DROP COLUMN binding_revision;
ALTER TABLE im_channels DROP COLUMN scenario;
