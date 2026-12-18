DROP TABLE support_ticket_resolutions;
DROP TABLE support_ticket_images;
ALTER TABLE support_delivery_attempts DROP COLUMN archive_reply_cipher;
DROP INDEX idx_support_ticket_turns;
ALTER TABLE support_turns DROP COLUMN archive_input_cipher;
ALTER TABLE support_turns DROP COLUMN ticket_id;
