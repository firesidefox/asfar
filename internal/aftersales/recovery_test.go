package aftersales_test

import (
	"context"
	"errors"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestReceiptCommitsOnceOrRollsBack(t *testing.T) {
	c := setup(t)
	s := open(t, c)
	require.NoError(t, c.DB.Exec(`CREATE TRIGGER fail_save BEFORE INSERT ON support_turns BEGIN SELECT RAISE(ABORT,'disk full'); END`).Error)
	m := message("one", "user", "登录失败", 100)
	_, err := s.Receive(context.Background(), m)
	require.Error(t, err)
	for _, table := range []string{"sessions", "im_channel_sessions", "support_session_state", "support_turns"} {
		var n int64
		require.NoError(t, c.DB.Table(table).Count(&n).Error)
		require.Zero(t, n)
	}
	require.NoError(t, c.DB.Exec("DROP TRIGGER fail_save").Error)
	first := receive(t, s, m)
	s = open(t, c)
	again := receive(t, s, m)
	require.True(t, again.Duplicate)
	require.Equal(t, first.TurnID, again.TurnID)
	// Runtime misconfiguration still produces only one controlled notice.
	ok, err := s.Process(context.Background())
	require.True(t, ok)
	require.Error(t, err)
	require.Contains(t, deliver(t, s, "sent").Text, "未能完成")
	require.True(t, receive(t, s, m).Duplicate)
	ok, err = s.Process(context.Background())
	require.NoError(t, err)
	require.False(t, ok)
}
func TestOldMappingCannotPreventSupportIntake(t *testing.T) {
	c := setup(t)
	require.NoError(t, c.DB.Exec("INSERT INTO sessions(id,tenant_id,title) VALUES ('legacy',1,'旧会话')").Error)
	require.NoError(t, c.DB.Exec(`INSERT INTO im_channel_sessions(id,platform,user_id,chat_id,tenant_id,agent_id,im_channel_id,session_id)
 VALUES ('legacy-mapping','dingtalk','alice','room',1,'agent','channel','legacy')`).Error)
	s := open(t, c)
	receive(t, s, message("one", "alice", "新消息", 100))
	var id string
	require.NoError(t, c.DB.Raw("SELECT session_id FROM im_channel_sessions WHERE deleted_at IS NULL").Scan(&id).Error)
	require.NotEmpty(t, id)
	require.NotEqual(t, "legacy", id)
}

func TestOnlyCurrentBindingCanStopOrDeliver(t *testing.T) {
	c := setup(t)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		return ask("time", "故障时间？"), nil
	})
	s := open(t, c)
	receive(t, s, message("old", "user", "旧机器人", 1))
	process(t, s)
	require.NoError(t, c.DB.Exec("UPDATE im_channels SET connection_epoch=2").Error)
	_, err := s.Receive(context.Background(), message("stale", "user", "旧连接", 2))
	require.ErrorIs(t, err, a.ErrBinding)
	c.Binding.Connection = 2
	s = open(t, c)
	receive(t, s, message("queued", "user", "旧任务", 3))
	require.NoError(t, c.DB.Exec("UPDATE im_channels SET binding_revision=3,connection_epoch=4").Error)
	_, err = s.Process(context.Background())
	require.ErrorIs(t, err, a.ErrBinding)
	c.Binding.Revision = 3
	c.Binding.Connection = 4
	s = open(t, c)
	ok, err := s.Process(context.Background())
	require.NoError(t, err)
	require.False(t, ok)
	receive(t, s, message("current", "user", "新机器人", 4))
	process(t, s)
	receive(t, s, message("stop", "user", "/stop", 5))
	require.Equal(t, "stop", deliver(t, s, "sent").MessageID)
	require.Equal(t, "cancelled", receive(t, s, message("current", "user", "新机器人", 4)).Status)
}
func TestDamagedRecordsDoNotStarveOtherUsers(t *testing.T) {
	c := setup(t)
	var now int64
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		return ask("time", "故障时间？"), nil
	})
	s := open(t, c)
	for i, user := range []string{"broken", "other"} {
		now = int64(i + 1)
		receive(t, s, message(user, user, "问题", now))
		process(t, s)
	}
	require.NoError(t, c.DB.Exec("UPDATE support_turns SET result_cipher='bad' WHERE source_message_id='broken'").Error)
	ok, err := s.Deliver(context.Background(), func(context.Context, a.Delivery) a.Confirmation {
		t.Fatal("invalid result was sent")
		return a.Confirmation{}
	})
	require.True(t, ok)
	require.ErrorIs(t, err, a.ErrInput)
	require.Equal(t, "other", deliver(t, s, "sent").MessageID)
	require.NoError(t, c.DB.Exec("UPDATE support_session_state SET context_cipher='bad' WHERE user_id='other'").Error)
	receive(t, s, message("new", "other", "新问题", 3))
	process(t, s)
	require.Equal(t, "new", deliver(t, s, "sent").MessageID)
	receive(t, s, message("corrupt", "broken", "新问题", 4))
	require.NoError(t, c.DB.Exec("UPDATE support_turns SET input_cipher='bad' WHERE source_message_id='corrupt'").Error)
	ok, err = s.Process(context.Background())
	require.True(t, ok)
	require.ErrorIs(t, err, a.ErrInput)
	require.Equal(t, "blocked", receive(t, s, message("corrupt", "broken", "新问题", 4)).Status)
}
func TestClearDuringDownload(t *testing.T) {
	c := setup(t)
	started := make(chan struct{})
	done := make(chan error, 1)
	c.Image = func(ctx context.Context, code string) ([]byte, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		t.Error("cleared photo reached SDK")
		return codex.Result{}, a.ErrInput
	})
	s := open(t, c)
	m := message("photos", "member", "旧图", 1)
	m.Images = []ingress.Image{{Number: 1, Code: "private"}}
	receive(t, s, m)
	go func() { _, err := s.Process(context.Background()); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second * 3):
		t.Fatal("no download")
	}
	receive(t, s, message("reset", "member", "/new", 2))
	select {
	case err := <-done:
		require.True(t, errors.Is(err, a.ErrStale) || errors.Is(err, context.Canceled))
	case <-time.After(time.Second * 3):
		t.Fatal("download not stopped")
	}
	require.Equal(t, "reset", deliver(t, s, "sent").MessageID)
	require.Equal(t, "cancelled", receive(t, s, m).Status)
}

func TestWrongOrMissingAgentNeverStartsRuntime(t *testing.T) {
	c := setup(t)
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		t.Error("wrong agent reached SDK")
		return codex.Result{}, a.ErrInput
	})
	s := open(t, c)
	for i, sql := range []string{`UPDATE custom_agents SET config='{"agent_mode":"quick-answer"}'`, `DELETE FROM custom_agents`} {
		require.NoError(t, c.DB.Exec(sql).Error)
		m := message(sql, "user", "故障", int64(i+1))
		receive(t, s, m)
		ok, err := s.Process(context.Background())
		require.True(t, ok)
		require.Error(t, err)
		require.Contains(t, deliver(t, s, "sent").Text, "未能完成")
		require.True(t, receive(t, s, m).Duplicate)
	}
	receive(t, s, message("command", "user", "/clear", 5))
	require.Contains(t, deliver(t, s, "sent").Text, "已清空")
}

func TestDeliveryCannotResurrectClearedContext(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		require.NotContains(t, in.Prompt, "previous_case")
		return ask("time", "故障是什么时候发生的？"), nil
	})
	s := open(t, c)
	receive(t, s, message("first", "user", "旧问题", 10))
	process(t, s)
	ok, err := s.Deliver(context.Background(), func(_ context.Context, d a.Delivery) a.Confirmation {
		receive(t, s, message("clear", "user", "/clear", 900))
		return a.Confirmation{Status: "sent", MessageID: "old-reply"}
	})
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "clear", deliver(t, s, "sent").MessageID)
	m := message("next", "user", "今天上午十点", 1100)
	m.Quoted = true
	m.ReplyToBot = true
	m.QuotedID = "old-reply"
	receive(t, s, m)
	process(t, s)
	require.Equal(t, "next", deliver(t, s, "sent").MessageID)
}
