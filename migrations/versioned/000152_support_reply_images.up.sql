-- Reply images belong to the exact delivery attempt, including retries.
CREATE TABLE support_ticket_reply_images (
    task_id VARCHAR(36) NOT NULL,
    attempt_no BIGINT NOT NULL,
    number INTEGER NOT NULL,
    data_cipher TEXT NOT NULL,
    PRIMARY KEY(task_id, attempt_no, number),
    FOREIGN KEY(task_id, attempt_no) REFERENCES support_delivery_attempts(task_id, attempt_no)
);
