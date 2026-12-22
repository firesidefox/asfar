package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type simulatedStream struct {
	start  func(context.Context) error
	closed bool
}

func (f *simulatedStream) Start(ctx context.Context) error { return f.start(ctx) }
func (f *simulatedStream) Close()                          { f.closed = true }

func TestStreamSnapshotReportedOnlyAfterSuccessfulStart(t *testing.T) {
	path, _ := databaseFixture(t)
	ch := cli(t, path, "provision", "", true)
	sdk, err := filepath.Abs("testdata/escalate.mjs")
	require.NoError(t, err)
	o := testHost(t, sdk, "offline", path, ch.ChannelID)
	live, err := o.open()
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.CloseDB(live) })
	dir := t.TempDir()
	o.clientKB = filepath.Join(dir, "tmp-20261220-client.sqlite")
	client, err := sql.Open("sqlite3", o.clientKB)
	require.NoError(t, err)
	_, err = client.Exec(`CREATE TABLE entries(id TEXT, kind TEXT); INSERT INTO entries VALUES('aaaaaaaaaaaaaaaaaaaaaaaa','support')`)
	require.NoError(t, err)
	require.NoError(t, client.Close())
	require.NoError(t, os.Chmod(o.clientKB, 0600))
	file, err := os.ReadFile(o.clientKB)
	require.NoError(t, err)
	o.issueIndex = filepath.Join(dir, "tmp-20261220-scope.json")
	const rows = `[{"id":1,"role":"support"}]`
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(rows)))
	require.NoError(t, os.WriteFile(o.issueIndex, []byte(fmt.Sprintf(`{"sha256":"%s","rows":%s}`, scope, rows)), 0600))
	digest := sha256.Sum256([]byte(fmt.Sprintf(`{"client":"%x","scope":"%s"}`, sha256.Sum256(file), scope)))
	defer log.SetOutput(log.Writer())
	for _, success := range []bool{false, true} {
		b, _, err := o.configure(live)
		require.NoError(t, err)
		var logs bytes.Buffer
		log.SetOutput(&logs)
		ctx, cancel := context.WithCancel(t.Context())
		connect := func(receiver) stream {
			return &simulatedStream{start: func(context.Context) error {
				require.NotContains(t, logs.String(), "support_snapshot")
				cancel()
				if !success {
					return errors.New("offline")
				}
				return nil
			}}
		}
		err = o.serve(ctx, live, b, connect, nil, nil, nil)
		cancel()
		if !success {
			require.ErrorContains(t, err, "Stream")
			require.NotContains(t, logs.String(), "support_snapshot")
			continue
		}
		require.NoError(t, err)
		require.Contains(t, logs.String(), fmt.Sprintf("support_snapshot epoch=%d binding_revision=%d version=%x", b.Connection+1, b.Revision, digest))
		require.NotContains(t, logs.String(), dir)
	}
}

func TestHostDrainsDuplicateCallbackAndNotifiesOnlyOriginalGroup(t *testing.T) {
	sdk, err := filepath.Abs("testdata/escalate.mjs")
	require.NoError(t, err)
	d := serveEscalation(t, sdk, "offline")
	require.Contains(t, d.Text, "核对登录策略")
}

func TestStreamDeliversControlsWhileWarmingBeforeQuestionClaim(t *testing.T) {
	path, db := databaseFixture(t)
	ch := cli(t, path, "provision", "", true)
	installTestRoster(t, db, ch.ChannelID, []roster.Group{{ChatID: "room", Name: "试点", Enabled: true, StaffIDs: []string{"a"}}})
	sdk, err := filepath.Abs("testdata/escalate.mjs")
	require.NoError(t, err)
	o := testHost(t, sdk, "offline", path, ch.ChannelID)
	live, err := o.open()
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.CloseDB(live) })
	b, _, err := o.configure(live)
	require.NoError(t, err)

	// Hold the first publication read until shutdown. A control reply must
	// still be delivered while the regular question keeps its full budget.
	reading := make(chan struct{})
	var reads atomic.Int32
	require.NoError(t, live.Callback().Query().After("gorm:query").Register("test:block_publication_read", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "support_products") && reads.Add(1) == 1 {
			close(reading)
			<-tx.Statement.Context.Done()
			tx.AddError(tx.Statement.Context.Err())
		}
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	fake := &simulatedStream{}
	connect := func(receive receiver) stream {
		fake.start = func(run context.Context) error {
			require.Zero(t, reads.Load())
			m := ingress.Message{ID: "pending", ChatID: "room", RobotCode: "app", Mentioned: true, UserID: "alice", CreatedAt: time.Now().UnixMilli(), Text: "登录问题", Webhook: "local", WebhookExpiry: time.Now().Add(time.Minute).UnixMilli()}
			if err := receive(run, m); err != nil {
				return err
			}
			m.ID, m.UserID, m.Command, m.Text = "clear", "bob", "/clear", "/clear"
			m.ReplyStaffID, m.UserID = "bob", ingress.UserIdentity(o.corp, "bob")
			return receive(run, m)
		}
		return fake
	}
	var reply, status string
	var recipients []string
	post := func(_ context.Context, req dingtalk.SupportDelivery) (dingtalk.SupportReceipt, error) {
		select {
		case <-reading:
			reply = req.Text
			recipients = req.AtUserIDs
			db.Table("support_turns").Select("status").Where("source_message_id=?", "pending").Scan(&status)
			cancel()
		case <-ctx.Done():
		}
		return dingtalk.SupportReceipt{Status: "sent", MessageID: "out"}, nil
	}
	require.NoError(t, o.serve(ctx, live, b, connect, post, nil, nil))
	require.True(t, fake.closed)
	var loads int64
	require.NoError(t, db.Table("support_publication_loads").Count(&loads).Error)
	require.Zero(t, loads, "cancelled warmup did not load a publication")
	require.Equal(t, context.Canceled, ctx.Err())
	require.Contains(t, reply, "已清空")
	require.Equal(t, []string{"bob"}, recipients)
	require.Equal(t, "queued", status)
	require.EqualValues(t, 1, reads.Load())
}

func testHost(t *testing.T, sdk, model, path, channel string) options {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("offline host tests require Node.js")
	}
	t.Setenv("WEKNORA_CODEX_MODEL", model)
	t.Setenv("WEKNORA_SUPPORT_OLLAMA_URL", "")
	t.Setenv("WEKNORA_CODEX_API_KEY", "local")
	var o options
	require.NoError(t, o.parse([]string{
		"-mode", "serve", "-db", path, "-tenant", "42", "-agent", "agent", "-bot", "app", "-corp", "org",
		"-channel", channel, "-chat", "room", "-max-bytes", "4096", "-max-mentions", "3", "-sdk", sdk, "-home", t.TempDir(), "-configured-groups-only=true",
	}))
	return o
}

func TestLocalProviderDoesNotNeedOrForwardAnAPIKey(t *testing.T) {
	sdk, err := filepath.Abs("testdata/escalate.mjs")
	require.NoError(t, err)
	_, db := databaseFixture(t)
	o := options{sdk: sdk, home: t.TempDir(), tenant: 42, agent: "agent", channel: "channel"}
	t.Setenv("WEKNORA_CODEX_MODEL", "qwen3:4b-instruct")
	t.Setenv("WEKNORA_CODEX_API_KEY", "")
	t.Setenv("WEKNORA_SUPPORT_OLLAMA_URL", "http://127.0.0.1:11434/v1")
	local, err := o.runtime(t.Context(), db)
	require.NoError(t, err)
	require.False(t, local.DirectImages)
	require.Contains(t, local.Revision, "/bridge="+codex.BridgeRevision())
	require.NoError(t, db.Exec(`UPDATE custom_agents SET config='{"agent_mode":"smart-reasoning","support_direct_images":true}' WHERE id='agent'`).Error)
	changed, err := o.runtime(t.Context(), db)
	require.NoError(t, err)
	require.True(t, changed.DirectImages)
	t.Setenv("WEKNORA_CODEX_API_KEY", "unexpected")
	_, err = o.runtime(t.Context(), db)
	require.Error(t, err)
	t.Setenv("WEKNORA_SUPPORT_OLLAMA_URL", "")
	remote, err := o.runtime(t.Context(), db)
	require.NoError(t, err)
	require.NotEqual(t, local.Revision, remote.Revision)
	require.NotContains(t, remote.Revision, "unexpected")
	require.NoError(t, db.Exec(`UPDATE custom_agents SET config='{"agent_mode":"smart-reasoning","model_id":"missing"}' WHERE id='agent'`).Error)
	_, err = o.runtime(t.Context(), db)
	require.ErrorIs(t, err, errAgentModel)
}

func installTestRoster(t *testing.T, db *gorm.DB, channel string, groups []roster.Group) {
	t.Helper()
	r := gin.New()
	g := r.Group("/support")
	center.Register(g.Group("/products"), db)
	roster.Register(g, db)
	call := func(verb, path string, body any) {
		t.Helper()
		data, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(verb, "/support"+path, strings.NewReader(string(data)))
		ctx := context.WithValue(t.Context(), types.TenantIDContextKey, uint64(42))
		ctx = context.WithValue(ctx, types.UserIDContextKey, "operator")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(ctx))
		require.Equal(t, 200, w.Code)
	}
	call("POST", "/products", map[string]any{"name": "NSAG", "code": "NSAG", "enabled": true})
	c := roster.Calendar{ChannelID: channel, Groups: groups}
	var directory roster.DirectorySnapshot
	directory.Organization.Status = "ready"
	directory.Organization.SyncedMS = time.Now().UnixMilli()
	for i, id := range c.Groups[0].StaffIDs {
		directory.Organization.People = append(directory.Organization.People, roster.DirectoryPerson{StaffID: id, Name: fmt.Sprintf("测试研发%d", i+1)})
		c.Shifts = append(c.Shifts, roster.Shift{ProductID: "nsag", Date: time.Now().In(time.FixedZone("Shanghai", 8*3600)).Format(time.DateOnly), StaffID: id})
	}
	snapshot, err := json.Marshal(directory)
	require.NoError(t, err)
	require.NoError(t, db.Exec(`INSERT INTO support_directory_sync(tenant_id,channel_id,bot_identity,snapshot_json)
 SELECT tenant_id,id,bot_identity,? FROM im_channels WHERE id=?`, string(snapshot), channel).Error)
	call("PUT", "/roster", map[string]any{"channel_id": c.ChannelID, "revision": 0, "groups": c.Groups, "shifts": c.Shifts})
}

func serveEscalation(t *testing.T, sdk, model string) dingtalk.SupportDelivery {
	t.Helper()
	path, db := databaseFixture(t)
	ch := cli(t, path, "provision", "", true)
	installTestRoster(t, db, ch.ChannelID, []roster.Group{
		{ChatID: "room", Name: "试点", Enabled: true, StaffIDs: []string{"a", "b", "c"}},
		{ChatID: "wrong", Name: "其他已启用群", Enabled: true, StaffIDs: []string{"a", "b", "c"}},
	})
	o := testHost(t, sdk, model, path, ch.ChannelID)
	o.maxMentions = 4 // Three verified developers plus the original asker.
	live, err := o.open()
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.CloseDB(live) })
	b, _, err := o.configure(live)
	require.NoError(t, err)
	msg := ingress.Message{ID: "m", ChatID: "room", RobotCode: "app", Mentioned: true, UserID: ingress.UserIdentity(o.corp, "asker"), ReplyStaffID: "asker", CreatedAt: time.Now().UnixMilli(), Text: "NSAG 登录问题请研发帮忙", Webhook: "private-webhook", WebhookExpiry: time.Now().Add(time.Minute).UnixMilli()}
	fake := &simulatedStream{}
	connect := func(receive receiver) stream {
		fake.start = func(ctx context.Context) error {
			other := msg
			other.ChatID = "wrong"
			other.Webhook = "wrong"
			for _, m := range []ingress.Message{other, msg, msg} {
				if err := receive(ctx, m); err != nil {
					return err
				}
			}
			return nil
		}
		return fake
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	var sent []dingtalk.SupportDelivery
	var acknowledgments atomic.Int32
	post := func(_ context.Context, req dingtalk.SupportDelivery) (dingtalk.SupportReceipt, error) {
		sent = append(sent, req)
		cancel()
		return dingtalk.SupportReceipt{Status: "sent", MessageID: "m2"}, nil
	}
	ack := func(_ context.Context, chat, message string) error {
		if chat == "room" && message == "m" {
			acknowledgments.Add(1)
		}
		return nil
	}
	require.NoError(t, o.serve(ctx, live, b, connect, post, nil, ack))
	require.Eventually(t, func() bool { return acknowledgments.Load() == 1 }, time.Second, 10*time.Millisecond)
	require.True(t, fake.closed)
	var profiles []string
	require.NoError(t, db.Table("support_publication_loads").Where("channel_id = ?", ch.ChannelID).Pluck("profile", &profiles).Error)
	require.Len(t, profiles, 1, "warmup and an identical question load share a record")
	require.Contains(t, profiles[0], `"model":"`+model+`"`)
	require.Contains(t, profiles[0], codex.BridgeRevision())
	require.NotContains(t, profiles[0], msg.Webhook)
	var outside int64
	require.NoError(t, db.Table("support_turns").Where("chat_id <> ?", "room").Count(&outside).Error)
	require.Zero(t, outside)
	require.Len(t, sent, 1)
	require.Equal(t, msg.Webhook, sent[0].Webhook)
	require.ElementsMatch(t, []string{"a", "b", "c"}, sent[0].AtUserIDs)
	require.Equal(t, "asker", sent[0].ReplyToUserID)
	return sent[0]
}

func TestLimitDoesNotSwallowControlAndRotatedReceiverCannotCommit(t *testing.T) {
	path, db := databaseFixture(t)
	ch := cli(t, path, "provision", "", true)
	require.NoError(t, db.Exec(`INSERT INTO support_roster_revisions(tenant_id,channel_id,revision,bot_identity,groups_json,edited_by,edited_ms)
 VALUES (42,?,1,'dingtalk:app','[{"chat_id":"room","enabled":true}]','admin',1)`, ch.ChannelID).Error)
	sdk, err := filepath.Abs("testdata/escalate.mjs")
	require.NoError(t, err)
	o := testHost(t, sdk, "offline", path, ch.ChannelID)
	b, _, err := o.configure(db)
	require.NoError(t, err)
	fake := &simulatedStream{}
	connect := func(receive receiver) stream {
		fake.start = func(ctx context.Context) error {
			m := ingress.Message{ChatID: "room", RobotCode: "app", Mentioned: true, UserID: "user", CreatedAt: time.Now().UnixMilli(), Text: "NSAG 登录问题"}
			for i := range 10 {
				m.ID = fmt.Sprint(i)
				m.CreatedAt++
				require.NoError(t, receive(ctx, m))
			}
			m.ID = "over-limit"
			require.ErrorContains(t, receive(ctx, m), "busy")
			m.ID, m.Command, m.Text = "control", "/clear", "/clear"
			m.CreatedAt++
			require.NoError(t, receive(ctx, m))
			require.NoError(t, receive(ctx, m))
			m.ChatID = "other-room"
			require.NoError(t, receive(ctx, m))
			m.ChatID = "room"
			t.Setenv("WEKNORA_DINGTALK_SECRET", "secret-next")
			cli(t, path, "rotate", ch.ChannelID, true)
			m.ID = "stale"
			m.CreatedAt++
			require.ErrorIs(t, receive(ctx, m), aftersales.ErrBinding)
			return errors.New("stop before launching workers")
		}
		return fake
	}
	var trace bytes.Buffer
	out := log.Writer()
	log.SetOutput(&trace)
	defer log.SetOutput(out)
	require.ErrorContains(t, o.serve(t.Context(), db, b, connect, nil, nil, nil), "Stream")
	require.Equal(t, 11, strings.Count(trace.String(), "support_ingress outcome=stored"))
	for _, result := range []string{"duplicate", "ignored_input", "rate_limited", "commit_failed"} {
		require.Contains(t, trace.String(), "support_ingress outcome="+result)
	}
	for _, private := range []string{"登录问题", "over-limit", "other-room", "/clear", "secret-next"} {
		require.NotContains(t, trace.String(), private)
	}
	require.True(t, fake.closed)
	var ids []string
	require.NoError(t, db.Table("support_turns").Pluck("source_message_id", &ids).Error)
	require.Len(t, ids, 11)
	require.Contains(t, ids, "control")
	require.NotContains(t, ids, "over-limit")
	require.NotContains(t, ids, "stale")
}
