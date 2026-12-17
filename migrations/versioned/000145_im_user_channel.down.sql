-- Preflight the old unique key before dropping the channel-aware guard.
CREATE UNIQUE INDEX idx_channel_rollback_check
    ON im_channel_sessions (platform, user_id, chat_id, tenant_id, (COALESCE(agent_id, '')))
    WHERE deleted_at IS NULL AND thread_id = '';
DROP INDEX idx_channel_lookup;
CREATE UNIQUE INDEX idx_channel_lookup
    ON im_channel_sessions (platform, user_id, chat_id, tenant_id, agent_id)
    WHERE deleted_at IS NULL AND thread_id = '';
DROP INDEX idx_channel_rollback_check;
