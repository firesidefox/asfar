-- Preflight legacy collisions before dropping the existing guard. Different
-- channels are allowed to normalize an absent agent to the same empty string.
CREATE UNIQUE INDEX idx_channel_upgrade_check
    ON im_channel_sessions (tenant_id, platform, (COALESCE(im_channel_id, '')), chat_id, user_id, (COALESCE(agent_id, '')))
    WHERE deleted_at IS NULL AND thread_id = '';
DROP INDEX IF EXISTS idx_channel_lookup;
CREATE UNIQUE INDEX idx_channel_lookup
    ON im_channel_sessions (tenant_id, platform, (COALESCE(im_channel_id, '')), chat_id, user_id, (COALESCE(agent_id, '')))
    WHERE deleted_at IS NULL AND thread_id = '';
DROP INDEX idx_channel_upgrade_check;
-- Unknown channel IDs remain unbound. Never guess which bot owns a session.
UPDATE im_channel_sessions SET im_channel_id = '' WHERE im_channel_id IS NULL AND thread_id = '';
UPDATE im_channel_sessions SET agent_id = '' WHERE agent_id IS NULL AND thread_id = '';
