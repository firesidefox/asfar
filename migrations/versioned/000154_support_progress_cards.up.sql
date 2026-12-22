CREATE TABLE support_progress_cards (
    turn_id VARCHAR(36) PRIMARY KEY REFERENCES support_turns(id),
    template VARCHAR(255) NOT NULL,
    at_user_ids_cipher TEXT NOT NULL,
    status VARCHAR(20) NOT NULL,
    carrier_id VARCHAR(256) NOT NULL DEFAULT '',
    updated_ms BIGINT NOT NULL
);
