package aftersales_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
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
