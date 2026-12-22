package aftersales_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/database"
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

func TestWarmPublicationsRetriesAndRechecksEveryTurn(t *testing.T) {
	c := setup(t)
	c.ProductDB = c.DB
	var reads atomic.Int32
	readError := errors.New("publication temporarily unavailable")
	require.NoError(t, c.DB.Callback().Query().After("gorm:query").Register("test:publication_reads", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "support_products") && reads.Add(1) == 1 {
			tx.AddError(readError)
		}
	}))
	resolved := 0
	c.PublicationModel = a.PublicationModel{Name: "startup"}
	var loads []a.PublicationModel
	c.ObservePublication = func(_ context.Context, id string, engine *retrieval.Engine, model a.PublicationModel) {
		require.NotEmpty(t, id)
		require.NotNil(t, engine)
		loads = append(loads, model)
	}
	var phases []string
	c.Observe = func(d a.Diagnostic) { phases = append(phases, d.Stage) }
	c.ResolveRuntime = func(context.Context) (a.RuntimeBinding, error) {
		resolved++
		return a.RuntimeBinding{Model: "new-model", Revision: "fixture", Runtime: runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
			return ask("product", "请确认产品"), nil
		})}, nil
	}
	s := open(t, c)
	require.ErrorIs(t, s.WarmPublications(t.Context()), readError)
	require.EqualValues(t, 1, reads.Load())
	require.NoError(t, s.WarmPublications(t.Context()))
	require.EqualValues(t, 3, reads.Load(), "after failure retry signature read and cold build")
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, s.WarmPublications(stopped), context.Canceled)
	require.Zero(t, resolved, "warming only reads the publication, never the model")
	require.Equal(t, []a.PublicationModel{{Name: "startup"}}, loads)
	require.Empty(t, phases)
	receive(t, s, message("first", "user", "登录不了", 100))
	before := reads.Load()
	process(t, s)
	require.EqualValues(t, 2, reads.Load()-before, "check the signature before the model and before commit, without rebuilding")
	require.Equal(t, 2, resolved)
	require.Equal(t, []a.PublicationModel{{Name: "startup"}, {Name: "new-model"}}, loads, "verification does not produce an extra load")
	require.Equal(t, []string{"prepare", "runtime", "execute"}, phases)
	c.ProductDB = nil
	require.NoError(t, open(t, c).WarmPublications(stopped), "static publications skip warmup")
}
