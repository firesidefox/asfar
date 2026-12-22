package aftersales_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

type runtimeFunc func(context.Context, codex.Input) (codex.Result, error)

func (f runtimeFunc) Run(ctx context.Context, in codex.Input) (codex.Result, error) {
	return f(ctx, in)
}

func ask(field, question string) codex.Result {
	return codex.Result{ThreadID: "thread", AnswerItems: []codex.AnswerItem{{Kind: "clarify", Field: field, Question: question}}, Escalations: []json.RawMessage{}}
}
func process(t *testing.T, s *a.Service) {
	t.Helper()
	ok, err := s.Process(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
}
func deliver(t *testing.T, s *a.Service, status string) a.Delivery {
	t.Helper()
	var msg a.Delivery
	ok, err := s.Deliver(context.Background(), func(_ context.Context, d a.Delivery) a.Confirmation {
		msg = d
		return a.Confirmation{Status: status, MessageID: "out-" + d.MessageID}
	})
	require.NoError(t, err)
	require.True(t, ok)
	return msg
}

func TestStopInterruptsOnlyRunningTurn(t *testing.T) {
	c := setup(t)
	started := make(chan struct{})
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		close(started)
		<-ctx.Done()
		return ask("product", "旧任务不能发出"), nil
	})
	s := open(t, c)
	receive(t, s, message("a", "alice", "旧问题", 1))
	receive(t, s, message("b", "alice", "新问题", 2))
	finished := make(chan error, 1)
	go func() { _, err := s.Process(context.Background()); finished <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("runtime did not start")
	}
	ok, err := s.Process(context.Background())
	require.NoError(t, err)
	require.False(t, ok)
	stop := message("c", "alice", "/stop", 3)
	receive(t, s, stop)
	select {
	case err := <-finished:
		require.True(t, errors.Is(err, a.ErrStale) || errors.Is(err, context.Canceled))
	case <-time.After(3 * time.Second):
		t.Fatal("runtime not cancelled")
	}
	require.Contains(t, deliver(t, s, "sent").Text, "停止")
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		return ask("product", "请补充产品"), nil
	})
	s = open(t, c)
	process(t, s)
	require.True(t, receive(t, s, stop).Duplicate)
	require.Equal(t, "b", deliver(t, s, "unknown").MessageID)
	ok, err = s.Deliver(context.Background(), func(context.Context, a.Delivery) a.Confirmation {
		t.Fatal("unknown was sent twice")
		return a.Confirmation{}
	})
	require.NoError(t, err)
	require.False(t, ok)
}

// Distinguish a model service failure from a denial reported on the gateway.
// A more precise error message must not create a new escalation path.
func TestProviderErrorsShowCauseWithoutTriggeringHandoff(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ComposeGuidance = true
	var failure error
	var trace []string
	p.c.Observe = func(d a.Diagnostic) {
		trace = append(trace, d.Stage+"/"+d.Outcome)
	}
	p.c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		return codex.Result{}, failure
	})
	s := open(t, p.c)
	for _, tc := range []struct {
		err               error
		code, cause, hint string
	}{
		{codex.ErrProviderAuth, "provider_auth", "模型服务", "鉴权"},
		{codex.ErrProviderRateLimit, "provider_rate_limit", "模型服务", "繁忙"},
		{codex.ErrProviderQuota, "provider_usage_limit", "模型服务", "额度"},
		{codex.ErrProviderHTTP503, "provider_unavailable", "模型服务", "暂时不可用"},
		{context.DeadlineExceeded, "timeout", "超时", "稍后"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			failure = tc.err
			for _, action := range []string{"question", "handoff"} {
				trace = nil
				user := tc.code + "-" + action
				query, kind := "NSAG 7.0.29.2 管理台登录失败。", "provider"
				if action == "handoff" {
					query += "请转研发。"
					kind = "handoff"
				} else if tc.err == context.DeadlineExceeded {
					kind = "retry"
				}
				receive(t, s, message(user, user, query, p.now.UnixMilli()))
				worked, err := s.Process(t.Context())
				require.True(t, worked)
				require.ErrorIs(t, err, tc.err)
				d := deliver(t, s, "sent")
				require.Empty(t, d.AtUserIDs)
				require.False(t, d.Composed)
				require.Contains(t, d.Text, tc.cause)
				require.Contains(t, d.Text, tc.hint)
				if action == "handoff" {
					require.Contains(t, d.Text, "未登记转研，未通知研发")
				}
				require.Contains(t, trace, "execute/"+tc.code)
				require.Contains(t, trace, "failure_reply/"+kind)
				none(t, s)
			}
		})
	}
}
