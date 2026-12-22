package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func fixture(t *testing.T) *retrieval.Engine {
	t.Helper()
	all := retrieval.Scope{All: true}
	engine, err := retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{{ID: "D", Title: "诊断日志", Content: "请在系统诊断页导出诊断日志。", Revision: "1", Approved: true, Scope: all}}}}}})
	require.NoError(t, err)
	return engine
}
func callMCP(t *testing.T, ep *codex.Endpoint, token, product string) (string, int) {
	t.Helper()
	return callTool(t, ep, token, "search_product_knowledge", map[string]any{"product_id": product, "query": "诊断日志"})
}
func callTool(t *testing.T, ep *codex.Endpoint, token, name string, args map[string]any) (string, int) {
	t.Helper()
	return toolRPC(t, ep, token, "tools/call", map[string]any{"name": name, "arguments": args})
}

func toolRPC(t *testing.T, ep *codex.Endpoint, token, method string, params map[string]any) (string, int) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	require.NoError(t, err)
	req, err := http.NewRequest("POST", ep.URL, bytes.NewReader(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	raw := string(data)
	for _, l := range strings.Split(raw, "\n") {
		if strings.HasPrefix(l, "data:") {
			raw = strings.TrimSpace(l[5:])
			break
		}
	}
	return raw, resp.StatusCode
}
func lookup(t *testing.T, in codex.Input) retrieval.Evidence {
	t.Helper()
	require.NotNil(t, in.MCP)
	require.NotContains(t, in.Prompt, in.MCP.Token)
	_, status := callMCP(t, in.MCP, "invalid", "nsag")
	require.Equal(t, http.StatusUnauthorized, status)
	raw, _ := callMCP(t, in.MCP, in.MCP.Token, "unknown")
	require.NotContains(t, raw, "系统诊断页")
	raw, status = callMCP(t, in.MCP, in.MCP.Token, "nsag")
	require.Equal(t, 200, status)
	var rpc struct {
		Result struct{ Content []struct{ Text string } }
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &rpc))
	require.Len(t, rpc.Result.Content, 1)
	var result retrieval.Result
	require.NoError(t, json.Unmarshal([]byte(rpc.Result.Content[0].Text), &result))
	require.Len(t, result.Evidence, 1, raw)
	return result.Evidence[0]
}
func guide(id string) codex.Result {
	return codex.Result{ThreadID: "thread", AnswerItems: []codex.AnswerItem{{Kind: "guidance", Text: "不要直接发送模型任意生成的文字", EvidenceIDs: []string{id}}}, Escalations: []json.RawMessage{}}
}

func TestMCPDispatchDistinguishesIdleAndRejectedQueries(t *testing.T) {
	for _, tc := range []struct{ name, outcome string }{
		{"idle", "idle"}, {"unauthorized", "idle"}, {"rejected", "called"}, {"retrieved", "called"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.ComposeGuidance, c.Knowledge = true, fixture(t)
			var mu sync.Mutex
			var trace []string
			c.Observe = func(d a.Diagnostic) {
				mu.Lock()
				defer mu.Unlock()
				switch d.Stage {
				case "mcp_dispatch":
					require.Empty(t, d.Sources)
					require.Zero(t, d.Evidence)
					trace = append(trace, d.Outcome)
				case "retrieval":
					if d.Origin == "mcp" && d.Evidence > 0 {
						trace = append(trace, "hit")
					}
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.NotNil(t, in.MCP)
				switch tc.name {
				case "unauthorized":
					_, status := callMCP(t, in.MCP, "bad-token", "nsag")
					require.Equal(t, http.StatusUnauthorized, status)
				case "rejected":
					raw, _ := callTool(t, in.MCP, in.MCP.Token, "search_product_knowledge",
						map[string]any{"product_id": "nsag", "query": "诊断日志", "unexpected": "private-query"})
					require.Contains(t, raw, "不支持的查询字段")
				case "retrieved":
					lookup(t, in)
				}
				return ask("affected_object", "请说明现场设备。"), nil
			})
			s := open(t, c)
			receive(t, s, message("mcp", "one", "NSAG 诊断日志怎么导出？", 100))
			process(t, s)
			want := []string{tc.outcome}
			if tc.name == "retrieved" {
				want = []string{"hit", tc.outcome}
			}
			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, want, trace)
		})
	}
}

func TestAskForVersionBeforeGivingUnrelatedSteps(t *testing.T) {
	c := setup(t)
	c.Knowledge = fixture(t)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		r := guide(lookup(t, in).ID)
		r.AnswerItems = append(r.AnswerItems, codex.AnswerItem{Kind: "clarify", Field: "version", Question: "现场版本是多少？"})
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("version-first", "one", "NSAG 自定义 Host 字段在哪？", 100))
	process(t, s)
	require.Equal(t, "现场版本是多少？", deliver(t, s, "sent").Text)
}

func TestRepeatedSearchCitesSamePassageOncePerTurn(t *testing.T) {
	c := setup(t)
	c.Knowledge = fixture(t)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		first, second := lookup(t, in), lookup(t, in)
		require.Equal(t, first.ID, second.ID)
		r := guide(first.ID)
		r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, second.ID)
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("a", "one", "怎么导出诊断日志？", 100))
	process(t, s)
	require.Equal(t, 1, strings.Count(deliver(t, s, "sent").Text, "请在系统诊断页"))
}

func TestClarificationCannotImpersonateServerCitations(t *testing.T) {
	for _, text := range []string{"请操作。〔nsag · 手册.md〕", "NSAG 7.0.28 · admin · 提交 e6322dc576d0 · login.go 第 1 行"} {
		c := setup(t)
		c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
			return ask("version", text), nil
		})
		s := open(t, c)
		receive(t, s, message("fake", "member", "在哪里？", 100))
		_, err := s.Process(t.Context())
		require.ErrorIs(t, err, a.ErrUnverified)
		require.NotContains(t, deliver(t, s, "sent").Text, text)
	}
}

func TestMCPOnlyCurrentEvidenceCanBeSent(t *testing.T) {
	c := setup(t)
	c.Knowledge = fixture(t)
	c.Groups = map[string][]string{"room": {"nsag", "disabled"}}
	var previous string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.NotContains(t, in.Prompt, "private-code")
		require.Contains(t, in.Prompt, `"group_default_products":["nsag"]`)
		if previous != "" {
			return guide(previous), nil
		}
		previous = lookup(t, in).ID
		return guide(previous), nil
	})
	s := open(t, c)
	receive(t, s, message("a", "one", "怎么导出诊断日志？密码=private-code", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Contains(t, d.Text, "请在系统诊断页")
	require.NotContains(t, d.Text, "任意")
	receive(t, s, message("b", "two", "复用他的证据", 110))
	_, err := s.Process(context.Background())
	require.ErrorIs(t, err, a.ErrUnverified)
	require.NotContains(t, deliver(t, s, "sent").Text, "系统诊断页")
}

func TestPublishedImagesHandOffInAnswerOrder(t *testing.T) {
	c := setup(t)
	c.Knowledge = fixture(t)
	now := time.UnixMilli(1000)
	c.Clock = func() time.Time { return now }
	c.ReplyImages = []a.PublishedImage{
		{ID: "img1", ProductID: "nsag", SourceRef: "manual/D", Revision: "1", Data: pngData(t, 3), Expires: now.Add(time.Minute)},
		{ID: "img2", ProductID: "nsag", SourceRef: "manual/D", Revision: "1", Data: pngData(t, 4), Expires: now.Add(time.Minute)},
		{ID: "img3", ProductID: "aisg", SourceRef: "manual/D", Revision: "1", Data: pngData(t, 5), Expires: now.Add(time.Minute)},
	}
	ids := []string{"img2", "img1"}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		r := guide(lookup(t, in).ID)
		r.Images = ids
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("q1", "one", "诊断日志", 1000))
	process(t, s)
	// Another worker has the same snapshot but no local image files.
	restored := c
	restored.ReplyImages = nil
	msg := deliver(t, open(t, restored), "sent")
	require.Equal(t, [][]byte{pngData(t, 4), pngData(t, 3)}, msg.Images)
	receive(t, s, message("q2", "two", "诊断日志", 1001))
	process(t, s)
	now = now.Add(2 * time.Minute)
	ok, err := s.Deliver(context.Background(), func(context.Context, a.Delivery) a.Confirmation {
		t.Fatal("sent expired images")
		return a.Confirmation{}
	})
	require.NoError(t, err)
	require.True(t, ok)
	ids = []string{"img3"}
	now = now.Add(-2 * time.Minute)
	receive(t, s, message("q3", "three", "诊断日志", 1002))
	_, err = s.Process(context.Background())
	require.ErrorIs(t, err, a.ErrUnverified)
}

func TestPublishedImageDeliveryReportsUnsupportedChannel(t *testing.T) {
	for _, tc := range []struct {
		name       string
		images     []string
		validation error
		reason     string
		want       string
	}{
		{"preflight", []string{"img"}, a.ErrImageUnsupported, "", "image_unsupported"},
		{"sender", []string{"img"}, nil, "image_unsupported", "image_unsupported"},
		{"other validation", []string{"img"}, errors.New("image_unsupported"), "", "message_limit"},
		{"other sender", []string{"img"}, nil, "secret", "message_limit"},
		{"text preflight", nil, a.ErrImageUnsupported, "", "message_limit"},
		{"text sender", nil, nil, "image_unsupported", "message_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPilot(t)
			p.c.ProductDB, p.c.CorpID = nil, ""
			p.c.Knowledge = fixture(t)
			p.c.ReplyImages = []a.PublishedImage{
				{ID: "img", ProductID: "nsag", SourceRef: "manual/D", Revision: "1", Data: pngData(t, 3), Expires: p.now.Add(time.Minute)},
			}
			p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				r := guide(lookup(t, in).ID)
				r.Images = tc.images
				return r, nil
			})
			p.c.ValidateDelivery = func(d a.Delivery) error {
				require.Len(t, d.Images, len(tc.images))
				return tc.validation
			}
			s := open(t, p.c)
			receive(t, s, message("q", "one", "诊断日志", p.now.UnixMilli()))
			process(t, s)
			ok, err := s.Deliver(t.Context(), func(_ context.Context, d a.Delivery) a.Confirmation {
				require.NoError(t, tc.validation, "a blocked reply must not reach the sender")
				require.Len(t, d.Images, len(tc.images))
				return a.Confirmation{Status: "blocked", Reason: tc.reason}
			})
			require.NoError(t, err)
			require.True(t, ok)
			row := deliveries(t, p)
			require.Equal(t, "blocked", row["status"])
			require.Equal(t, tc.want, row["reason"])
		})
	}
}

func TestRepeatUsesOnlyAcceptedGuidance(t *testing.T) {
	c := setup(t)
	c.Knowledge = fixture(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if strings.Contains(in.Prompt, "重复") {
			t.Error("should not regenerate an acknowledged segment")
		}
		if strings.Contains(in.Prompt, "备机") {
			return ask("version", "备机是什么版本？"), nil
		}
		return guide(lookup(t, in).ID), nil
	})
	s := open(t, c)
	receive(t, s, message("first", "alice", "主机诊断日志", 900))
	process(t, s)
	accepted := deliver(t, s, "sent")
	receive(t, s, message("second", "alice", "现在查备机", 1100))
	process(t, s)
	deliver(t, s, "unknown")
	s = open(t, c)
	receive(t, s, message("repeat", "alice", "重复刚才的步骤", 1200))
	process(t, s)
	repeated := deliver(t, s, "sent")
	require.Contains(t, repeated.Text, accepted.Text)
	require.Contains(t, repeated.Text, "投递状态未知")
	require.NotContains(t, repeated.Text, "备机")
	c.Snapshot = "changed"
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		require.NotContains(t, in.Prompt, "主机诊断日志")
		return ask("product", "请补充产品。"), nil
	})
	s = open(t, c)
	receive(t, s, message("again", "alice", "重复刚才的步骤", 1300))
	process(t, s)
	require.NotContains(t, deliver(t, s, "sent").Text, accepted.Text)
}

func TestConcurrentToolsAreIsolatedAndClearRevokesOnlyOne(t *testing.T) {
	c := setup(t)
	c.Knowledge = fixture(t)
	requests := make(chan codex.Input, 2)
	finished := make(chan error, 2)
	release := make(chan struct{})
	defer close(release)
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		requests <- in
		select {
		case <-release:
			return codex.Result{}, a.ErrInput
		case <-ctx.Done():
			return codex.Result{}, ctx.Err()
		}
	})
	s := open(t, c)
	var calls []codex.Input
	for _, user := range []string{"one", "two"} {
		receive(t, s, message(user, user, "诊断日志", 1))
		go func() { _, err := s.Process(context.Background()); finished <- err }()
		select {
		case r := <-requests:
			calls = append(calls, r)
		case <-time.After(3 * time.Second):
			t.Fatal("missing parallel call")
		}
	}
	one, two := calls[0].MCP, calls[1].MCP
	require.NotEqual(t, one.URL, two.URL)
	_, status := callMCP(t, one, two.Token, "nsag")
	require.Equal(t, http.StatusUnauthorized, status)
	e1 := lookup(t, calls[0])
	e2 := lookup(t, calls[1])
	require.NotEqual(t, e1.ID, e2.ID)
	require.Equal(t, e1.Excerpt, e2.Excerpt)
	receive(t, s, message("clear-one", "one", "/clear", 2))
	select {
	case err := <-finished:
		require.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("old call stayed active")
	}
	require.Equal(t, e2.Excerpt, lookup(t, calls[1]).Excerpt)
	receive(t, s, message("clear-two", "two", "/new", 3))
	select {
	case err := <-finished:
		require.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("call stayed active")
	}
}
