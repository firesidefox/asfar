package database

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	sqlitemigrate "github.com/golang-migrate/migrate/v4/database/sqlite3"
	"github.com/stretchr/testify/require"
)

// Exercise the real previous schema and migrate driver, including transactional
// rollback. A handcrafted table would miss the old five-column unique index.
func beforeAfterSales(t *testing.T) *sql.DB {
	t.Helper()
	root := copySQLiteMigrationsThrough(t, sqliteRepoRoot(t), 58)
	path := filepath.Join(t.TempDir(), "tmp-20261217-channel-upgrade.db")
	require.NoError(t, RunMigrationsWithOptions("sqlite3://unused", MigrationOptions{
		SQLiteDBPath: path, MigrationsDir: filepath.Join(root, "migrations", "sqlite"),
	}))
	db := openSQLiteDB(t, path)
	_, err := db.Exec("INSERT INTO sessions(id, tenant_id) VALUES ('original', 1)")
	require.NoError(t, err)
	return db
}

func runAfterSalesSQL(t *testing.T, db *sql.DB, file string) error {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(sqliteRepoRoot(t), "migrations", "sqlite", file))
	require.NoError(t, err)
	driver, err := sqlitemigrate.WithInstance(db, &sqlitemigrate.Config{})
	require.NoError(t, err)
	return driver.Run(bytes.NewReader(data))
}

func addChannelMapping(db *sql.DB, id string, channel, agent any) error {
	_, err := db.Exec(`INSERT INTO im_channel_sessions
		(id, platform, user_id, chat_id, session_id, tenant_id, agent_id, im_channel_id)
		VALUES (?, 'dingtalk', 'alice', 'group', 'original', 1, ?, ?)`, id, agent, channel)
	return err
}

func TestSQLiteAfterSalesLegacyChannels(t *testing.T) {
	db := beforeAfterSales(t)
	// The old index legally permits NULL and '' for two different bots.
	require.NoError(t, addChannelMapping(db, "a", "bot-a", nil))
	require.NoError(t, addChannelMapping(db, "b", "bot-b", ""))
	require.NoError(t, addChannelMapping(db, "unbound", nil, nil))
	insertIMMapping(t, db, "thread", "alice", "topic", "agent", false)
	require.NoError(t, runAfterSalesSQL(t, db, "000059_im_user_channel.up.sql"))

	var channel, agent, session string
	require.NoError(t, db.QueryRow(`SELECT im_channel_id, agent_id, session_id
		FROM im_channel_sessions WHERE id = 'unbound'`).Scan(&channel, &agent, &session))
	require.Empty(t, channel, "never infer a bot from another mapping")
	require.Empty(t, agent)
	require.Equal(t, "original", session)
	require.ErrorContains(t, addChannelMapping(db, "duplicate", "bot-a", ""), "UNIQUE constraint failed")
	require.ErrorContains(t, addChannelMapping(db, "null-alias", nil, nil), "UNIQUE constraint failed")
	require.NoError(t, addChannelMapping(db, "c", "bot-c", ""))
	require.NoError(t, addChannelMapping(db, "another-agent", "bot-a", "other"))
	// The native shared-topic index still treats the creator as irrelevant.
	_, err := db.Exec(`INSERT INTO im_channel_sessions
		(id, platform, user_id, chat_id, session_id, tenant_id, agent_id, thread_id, im_channel_id)
		VALUES ('topic2', 'feishu', 'bob', 'group', 'original', 1, 'agent', 'topic', 'bot-c')`)
	require.ErrorContains(t, err, "UNIQUE constraint failed")
}

func TestSQLiteAfterSalesRejectsHistoryCollision(t *testing.T) {
	db := beforeAfterSales(t)
	require.NoError(t, addChannelMapping(db, "unknown", nil, nil))
	require.NoError(t, addChannelMapping(db, "empty", "", ""))
	require.ErrorContains(t, runAfterSalesSQL(t, db, "000059_im_user_channel.up.sql"), "UNIQUE constraint failed")
	var count int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM im_channel_sessions WHERE
		(id='unknown' AND im_channel_id IS NULL AND agent_id IS NULL) OR
		(id='empty' AND im_channel_id='' AND agent_id='')`).Scan(&count))
	require.Equal(t, 2, count, "both original rows must survive a failed upgrade")
	require.ErrorContains(t, addChannelMapping(db, "new", "bot-c", ""), "UNIQUE constraint failed")
	require.False(t, sqliteIndexExists(t, db, "idx_channel_upgrade_check"))
}

func TestSQLiteAfterSalesChannelRollback(t *testing.T) {
	db := beforeAfterSales(t)
	const up = "000059_im_user_channel.up.sql"
	const down = "000059_im_user_channel.down.sql"
	require.NoError(t, runAfterSalesSQL(t, db, up))
	require.NoError(t, addChannelMapping(db, "a", "bot-a", ""))
	require.NoError(t, addChannelMapping(db, "b", "bot-b", nil))
	require.ErrorContains(t, runAfterSalesSQL(t, db, down), "UNIQUE constraint failed")
	require.ErrorContains(t, addChannelMapping(db, "duplicate", "bot-b", ""), "UNIQUE constraint failed")
	require.NoError(t, addChannelMapping(db, "c", "bot-c", ""))
	// After an operator isolates the conflicting rows, rollback may proceed.
	_, err := db.Exec("UPDATE im_channel_sessions SET deleted_at=CURRENT_TIMESTAMP WHERE id IN ('b','c')")
	require.NoError(t, err)
	require.NoError(t, runAfterSalesSQL(t, db, down))
	require.ErrorContains(t, addChannelMapping(db, "d", "bot-d", ""), "UNIQUE constraint failed")
	require.NoError(t, runAfterSalesSQL(t, db, up))
	require.NoError(t, addChannelMapping(db, "d", "bot-d", ""))
	var count int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM im_channel_sessions").Scan(&count))
	require.Equal(t, 4, count)
}

func TestSQLiteAfterSalesInbox(t *testing.T) {
	db := beforeAfterSales(t)
	_, err := db.Exec(`INSERT INTO im_channels(id,tenant_id,agent_id,platform,name)
		VALUES('bot-a',1,'agent','dingtalk','原频道')`)
	require.NoError(t, err)
	require.NoError(t, runAfterSalesSQL(t, db, "000059_im_user_channel.up.sql"))
	const up = "000060_support_inbox.up.sql"
	require.NoError(t, runAfterSalesSQL(t, db, up))
	var scenario string
	var revision, epoch int
	require.NoError(t, db.QueryRow(`SELECT scenario,binding_revision,connection_epoch
		FROM im_channels WHERE id='bot-a'`).Scan(&scenario, &revision, &epoch))
	require.Empty(t, scenario, "existing bots must stay on their native pipeline")
	require.Equal(t, 1, revision)
	require.Equal(t, 1, epoch)
	require.NoError(t, runAfterSalesSQL(t, db, "000060_support_inbox.down.sql"))
	for _, table := range []string{"support_session_state", "support_turns", "support_delivery_tasks"} {
		require.False(t, sqliteTableExists(t, db, table))
	}
	for _, col := range []string{"scenario", "binding_revision", "connection_epoch"} {
		require.False(t, sqliteColumnExists(t, db, "im_channels", col))
	}
	var name string
	require.NoError(t, db.QueryRow("SELECT name FROM im_channels WHERE id='bot-a'").Scan(&name))
	require.Equal(t, "原频道", name)
	require.NoError(t, runAfterSalesSQL(t, db, up))

	const state = `INSERT INTO support_session_state(id,tenant_id,platform,channel_id,chat_id,user_id,agent_id)
		VALUES(?,1,'dingtalk',?,'group','alice','agent')`
	const turn = `INSERT INTO support_turns(id,tenant_id,platform,channel_id,chat_id,source_message_id,
		source_created_at,bot_identity,binding_revision,state_id,session_epoch,seq,kind,status,created_ms)
		VALUES(?,1,'dingtalk',?,'group',?,1,'bot',1,?,1,?,'message','queued',1)`
	const task = `INSERT INTO support_delivery_tasks(id,turn_id,kind,target,status)
		VALUES(?,'t1',?,?,'pending')`
	ok := func(query string, args ...any) {
		t.Helper()
		_, err := db.Exec(query, args...)
		require.NoError(t, err)
	}
	duplicate := func(query string, args ...any) {
		t.Helper()
		_, err := db.Exec(query, args...)
		require.ErrorContains(t, err, "UNIQUE constraint failed")
	}
	ok(state, "s1", "bot-a")
	ok(state, "s2", "bot-b")
	duplicate(state, "s3", "bot-a")
	ok(turn, "t1", "bot-a", "msg", "s1", 1)
	ok(turn, "t2", "bot-b", "msg", "s2", 1)
	duplicate(turn, "t3", "bot-a", "msg", "s1", 2)
	duplicate(turn, "t4", "bot-a", "other-msg", "s1", 1)
	ok(task, "reply", "reply", "ordinary")
	duplicate(task, "replay", "reply", "ordinary")
	ok(task, "e1", "escalation", "nsag")
	ok(task, "e2", "escalation", "ca")
	duplicate(task, "e3", "escalation", "nsag")
}
