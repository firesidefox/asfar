package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/database"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func databaseFixture(t *testing.T) (string, *gorm.DB) {
	t.Helper()
	t.Setenv("SYSTEM_AES_KEY", strings.Repeat("z", 32))
	t.Setenv("WEKNORA_SUPPORT_KEY", strings.Repeat("af", 32))
	t.Setenv("WEKNORA_DINGTALK_SECRET", "secret-local")
	path := filepath.Join(t.TempDir(), "tmp-20261217-support-bot.sqlite")
	require.NoError(t, database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: path}))
	db, err := gorm.Open(sqlite.Open(path+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.Exec(`INSERT INTO custom_agents(id,tenant_id,name,config) VALUES ('agent',42,'售后','{"agent_mode":"smart-reasoning"}'), ('normal',42,'普通','{"agent_mode":"normal"}')`).Error)
	return path, db
}

type state struct {
	ChannelID string `json:"channel_id"`
	Revision  int64  `json:"binding_revision"`
	Epoch     int64  `json:"connection_epoch"`
	Enabled   bool   `json:"enabled"`
}

func cli(t *testing.T, path, mode, channel string, success bool, args ...string) state {
	t.Helper()
	cmd := []string{"-mode", mode, "-db", path, "-tenant", "42", "-agent", "agent", "-bot", "app", "-corp", "org", "-channel", channel}
	var buf bytes.Buffer
	err := run(context.Background(), append(cmd, args...), &buf)
	if !success {
		require.Error(t, err)
		require.NotContains(t, err.Error(), "secret-")
		require.Empty(t, buf.String())
		return state{}
	}
	require.NoError(t, err)
	require.NotContains(t, buf.String(), "secret-")
	var s state
	require.NoError(t, json.Unmarshal(buf.Bytes(), &s))
	return s
}

func TestProvisionCheckRotateAndPause(t *testing.T) {
	path, db := databaseFixture(t)
	cli(t, path, "provision", "", false, "-agent", "normal")
	cli(t, path, "provision", "", false, "-tenant", "1")
	s := cli(t, path, "provision", "", true)
	require.NotEmpty(t, s.ChannelID)
	require.True(t, s.Enabled)
	require.Equal(t, int64(1), s.Revision)
	require.Equal(t, int64(1), s.Epoch)
	cli(t, path, "provision", "", false)
	cli(t, path, "serve", s.ChannelID, false) // no model, channel limits or SDK
	require.Equal(t, s, cli(t, path, "check", s.ChannelID, true))
	cli(t, path, "check", s.ChannelID, false, "-chat", "unknown")
	require.NoError(t, db.Exec(`INSERT INTO support_roster_revisions(tenant_id,channel_id,revision,bot_identity,groups_json,edited_by,edited_ms)
 VALUES (42,?,1,'dingtalk:app','[{"chat_id":"room","enabled":true}]','admin',1)`, s.ChannelID).Error)
	require.Equal(t, s, cli(t, path, "check", s.ChannelID, true, "-chat", "room"))
	var raw string
	require.NoError(t, db.Raw("SELECT credentials FROM im_channels WHERE id=?", s.ChannelID).Scan(&raw).Error)
	require.NotContains(t, raw, "client_secret")
	require.NotContains(t, raw, "secret-local")
	for _, mode := range []string{"check", "rotate", "disable"} {
		for _, flag := range []string{"-bot", "-corp", "-agent", "-tenant"} {
			cli(t, path, mode, s.ChannelID, false, flag, "7")
		}
	}
	t.Setenv("WEKNORA_DINGTALK_SECRET", "secret-rotated")
	cli(t, path, "check", s.ChannelID, false)
	next := cli(t, path, "rotate", s.ChannelID, true)
	require.Equal(t, s.Revision, next.Revision)
	require.Equal(t, s.Epoch+1, next.Epoch)
	require.Equal(t, next, cli(t, path, "check", s.ChannelID, true))
	t.Setenv("WEKNORA_SUPPORT_KEY", strings.Repeat("ab", 32))
	cli(t, path, "rotate", s.ChannelID, false)
	t.Setenv("WEKNORA_SUPPORT_KEY", strings.Repeat("af", 32))
	off := cli(t, path, "disable", s.ChannelID, true)
	require.False(t, off.Enabled)
	require.Equal(t, s.Revision+1, off.Revision)
	on := cli(t, path, "enable", s.ChannelID, true)
	require.True(t, on.Enabled)
	require.Equal(t, off.Revision+1, on.Revision)
	require.Equal(t, off.Epoch+1, on.Epoch)
}

func TestDisableAtomicallyBlocksOnlyUnsentWork(t *testing.T) {
	path, db := databaseFixture(t)
	ch := cli(t, path, "provision", "", true)
	insert := func(query string, args ...any) {
		t.Helper()
		require.NoError(t, db.Exec(query, args...).Error)
	}
	insert(`INSERT INTO support_session_state(id,tenant_id,platform,channel_id,chat_id,user_id,agent_id)
 VALUES ('s',42,'dingtalk',?,'room','asker','agent')`, ch.ChannelID)
	now := time.Now().UnixMilli()
	rows := []struct {
		id, turn, job, want string
		handed              int64
	}{
		{"queued", "queued", "", "", 0},
		{"running", "running", "registered", "blocked", 0},
		{"reopened", "running", "reopened", "blocked", 0},
		{"committed", "committed", "pending", "blocked", 0},
		{"claimed", "committed", "sending", "blocked", 0},
		{"handed", "committed", "sending", "sending", now},
		{"expired", "committed", "sending", "unknown", now - 180000},
		{"done", "sent", "sent", "sent", now},
		{"uncertain", "unknown", "unknown", "unknown", now},
		{"rejected", "failed", "failed", "failed", now},
		{"other-binding", "committed", "sending", "sending", 0},
	}
	for i, row := range rows {
		insert(`INSERT INTO support_turns(id,tenant_id,platform,channel_id,chat_id,source_message_id,source_created_at,bot_identity,binding_revision,state_id,session_epoch,seq,kind,status,created_ms)
 VALUES (?,42,'dingtalk',?,'room',?,1,'dingtalk:app',1,'s',1,?,'question',?,1)`, row.id, ch.ChannelID, row.id, i, row.turn)
		if row.job == "" {
			continue
		}
		insert(`INSERT INTO support_delivery_tasks(id,turn_id,kind,target,status,attempt_no) VALUES (?,?,'escalation','nsag',?,1)`, row.id, row.id, row.job)
		insert(`INSERT INTO support_matters(id,event_id,case_id,object_ref,execution_epoch,status,request_cipher) VALUES (?,?,'case','nsag',1,?,'sealed')`, row.id, row.id, row.job)
		if row.job == "sending" {
			insert(`INSERT INTO support_delivery_attempts(task_id,attempt_no,decision_revision,status,started_ms,handed_ms) VALUES (?,1,1,'sending',1,?)`, row.id, row.handed)
		}
	}
	insert("UPDATE support_turns SET binding_revision=7 WHERE id='other-binding'")
	insert(`CREATE TRIGGER reject_disable BEFORE UPDATE ON support_matters BEGIN SELECT RAISE(ABORT,'reject'); END`)
	cli(t, path, "disable", ch.ChannelID, false)
	require.Equal(t, ch, cli(t, path, "check", ch.ChannelID, true))
	insert("DROP TRIGGER reject_disable")
	cli(t, path, "disable", ch.ChannelID, true)
	check := func(table, column, id, want string) {
		t.Helper()
		var status string
		require.NoError(t, db.Table(table).Select("status").Where(column+"=?", id).Scan(&status).Error)
		require.Equal(t, want, status, "%s %s", table, id)
	}
	for _, row := range rows {
		want := row.turn
		if row.id != "other-binding" && (want == "running" || want == "queued" || want == "committed") {
			want = "blocked"
		}
		check("support_turns", "id", row.id, want)
		if row.job == "" {
			continue
		}
		check("support_delivery_tasks", "id", row.id, row.want)
		check("support_matters", "id", row.id, row.want)
		if row.job == "sending" {
			check("support_delivery_attempts", "task_id", row.id, row.want)
		}
	}
}

func TestProvisionNeverTakesNativeChannel(t *testing.T) {
	path, db := databaseFixture(t)
	require.NoError(t, db.Exec("INSERT INTO im_channels(id,tenant_id,platform,agent_id,bot_identity) VALUES ('native',42,'dingtalk','agent','dingtalk:app')").Error)
	cli(t, path, "provision", "", false)
	for _, mode := range []string{"check", "rotate", "disable"} {
		cli(t, path, mode, "native", false)
	}
}
