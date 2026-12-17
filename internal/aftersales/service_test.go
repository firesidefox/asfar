package aftersales_test

import (
	"context"
	"path/filepath"
	"testing"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/database"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setup(t *testing.T) a.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tmp-20261217-support-test.db")
	require.NoError(t, database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: path}))
	db, err := gorm.Open(sqlite.Open(path+"?_busy_timeout=5000&_foreign_keys=on&_txlock=immediate"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.Exec(`INSERT INTO custom_agents(id,tenant_id,name,config) VALUES ('agent',1,'售后','{"agent_mode":"smart-reasoning"}')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO im_channels
        (id,tenant_id,platform,agent_id,bot_identity,scenario,binding_revision,connection_epoch)
        VALUES ('channel',1,'dingtalk','agent','dingtalk:bot','after_sales',1,1)`).Error)
	return a.Config{DB: db, Key: make([]byte, 32), Binding: a.Binding{TenantID: 1, ChannelID: "channel", BotID: "bot", AgentID: "agent", Revision: 1, Connection: 1}, Snapshot: "pilot-1"}
}
func open(t *testing.T, c a.Config) *a.Service {
	t.Helper()
	s, err := a.New(c)
	require.NoError(t, err)
	return s
}
func message(id, user, text string, at int64) ingress.Message {
	m := ingress.Message{ID: id, UserID: user, ChatID: "room", CreatedAt: at, Mentioned: true, Text: text}
	if text == "/new" || text == "/clear" || text == "/stop" {
		m.Command = text
	}
	return m
}
func receive(t *testing.T, s *a.Service, m ingress.Message) a.Receipt {
	t.Helper()
	got, err := s.Receive(context.Background(), m)
	require.NoError(t, err)
	return got
}

func TestInboxClearSurvivesRestart(t *testing.T) {
	c := setup(t)
	s := open(t, c)
	m := message("first", "alice", "图在这里", 100)
	first := receive(t, s, m)
	require.Equal(t, "queued", first.Status)
	receive(t, s, message("other", "bob", "问题", 101))
	clear := message("clear", "alice", "/clear", 102)
	require.Equal(t, "committed", receive(t, s, clear).Status)
	s = open(t, c)
	require.Equal(t, "cancelled", receive(t, s, m).Status)
	require.Equal(t, "queued", receive(t, s, message("other", "bob", "问题", 101)).Status)
	require.Equal(t, "ignored", receive(t, s, message("old", "alice", "旧图", 99)).Status)
	next := message("next", "alice", "新问题", 103)
	require.Equal(t, "queued", receive(t, s, next).Status)
	require.True(t, receive(t, s, clear).Duplicate)
	require.Equal(t, "queued", receive(t, s, next).Status)
}
