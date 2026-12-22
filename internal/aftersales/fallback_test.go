package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestFallbackDoesNotRepeatBusinessCheckOrAskForKnownPage(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		return rejectedAnswer(t, in), nil
	})
	s := open(t, c)
	for _, tc := range []struct{ id, question string }{
		{"cli", "NSAG 7.0.21.27 执行 docker exec apisix 提示没有容器，怎么判断？"},
		{"succeeded", "NSAG 7.0.21.27 执行 docker exec demo 提示没有容器，怎么判断？"},
		{"page", "NSAG 日志审计→运行日志页面保存时报错，怎么取日志？"},
		{"counter", "NSAG 集群开关已开启，如何验收备节点有流量？"},
		{"plan", "NSAG 7.0.29.2 扩成五台，配置如何同步？"},
	} {
		receive(t, s, message(tc.id, tc.id, tc.question, 900))
		process(t, s)
		first := deliver(t, s, "sent")
		if tc.id == "succeeded" {
			receive(t, s, message("success", tc.id, "业务访问正常，只有这条命令报错。", 1100))
			process(t, s)
			first = deliver(t, s, "sent")
			require.Contains(t, first.Text, "本次请求")
			require.Contains(t, first.Text, "只读")
		} else if tc.id == "cli" {
			require.Contains(t, first.Text, "业务访问")
			receive(t, s, message("impact", tc.id, "只有这条命令报错。", 1100))
			process(t, s)
			first = deliver(t, s, "sent")
			require.NotContains(t, first.Text, "本次请求")
		}
		require.False(t, first.Composed)
		require.NotContains(t, first.Text, "当前所在页面")
		require.NotContains(t, first.Text, "业务访问")
		require.NotContains(t, first.Text, "操作对应的时间")
		require.NotContains(t, first.Text, "请转研发", "without group escalation tools")
		require.NotContains(t, first.Text, "切换主备")
	}
}

func TestFallbackDoesNotReuseWrongCase(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ProductDB = nil
	p.c.Products, p.c.ComposeGuidance = pair(t), true
	p.c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	p.c.Knowledge = diagnosticDocument(t)
	const original = "NSAG 7.0.29.2 准备扩成五台，如何统一同步配置？"
	const follow = "刚才这个问题请转研发"
	var first bool
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		if first {
			return rejectedAnswer(t, in), nil
		}
		require.NotContains(t, in.Prompt, `"previous_case"`)
		require.NotContains(t, in.Prompt, original)
		require.NotContains(t, in.Prompt, "未核实的草稿")
		require.Empty(t, in.ThreadID)
		return ask("product", "需要核对哪个产品？"), nil
	})
	s := open(t, p.c)
	for _, tc := range []struct{ who, status, request string }{
		{"failed", "failed", follow}, {"unknown", "unknown", follow}, {"another", "sent", follow}, {"stale", "sent", follow},
		{"ambiguous", "sent", "请转研发"}, {"device", "sent", "另一台设备请转研发"}, {"repeat", "sent", "重复刚才的步骤"},
		{"decline", "sent", "这个问题不用转研发"}, {"new", "sent", "另一个问题，怎么导出日志？"},
	} {
		t.Run(tc.who, func(t *testing.T) {
			first = true
			p.now = p.now.Add(time.Millisecond)
			receive(t, s, message("first"+tc.who, tc.who, original, p.now.UnixMilli()))
			process(t, s)
			require.Contains(t, deliver(t, s, tc.status).Text, follow)
			first = false
			user := tc.who
			if tc.who == "another" {
				user = "different"
			}
			delta := int64(1)
			if tc.who == "stale" {
				delta = 610000
			}
			receive(t, s, message("follow"+tc.who, user, tc.request, p.now.UnixMilli()+delta))
			process(t, s)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.NotContains(t, d.Text, follow)
			if tc.who == "decline" {
				require.Equal(t, "本轮不新增研发通知。", d.Text)
			} else {
				require.Contains(t, d.Text, "哪个产品")
			}
			none(t, s)
		})
	}
}

func TestFallbackHandoffStaysWithUnresolvedQuestion(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ProductDB = nil
	p.c.Products, p.c.ComposeGuidance = pair(t), true
	p.c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	p.c.Knowledge = diagnosticDocument(t)
	const question = "NSAG 7.0.29.2 准备扩成五台，如何统一同步配置？"
	const follow = "刚才这个问题请转研发"
	var calls int
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		calls++
		if calls == 1 {
			return rejectedAnswer(t, in), nil
		}
		require.Equal(t, 2, calls)
		require.Contains(t, in.Prompt, question)
		require.Contains(t, in.Prompt, `"previous_case"`)
		require.NotContains(t, in.Prompt, "未核实的草稿")
		require.Empty(t, in.ThreadID)
		r := register(t, in, "nsag", "")
		d := decision(r)
		a := d.Details[r.MatterRef]
		a.Checked = []string{"切换主备"}
		a.Summary = "切换主备后配置仍未同步"
		d.Details[r.MatterRef] = a
		return final(t, d), nil
	})
	s := open(t, p.c)
	send := func(id, text string) {
		p.now = p.now.Add(time.Millisecond)
		receive(t, s, message(id, "member", text, p.now.UnixMilli()))
		process(t, s)
	}
	send("question", question)
	first := deliver(t, s, "sent")
	require.False(t, first.Composed)
	require.NotContains(t, first.Text, "页面")
	require.NotContains(t, first.Text, "操作对应的时间")
	require.NotContains(t, first.Text, "草稿")
	require.Contains(t, first.Text, follow)
	require.Empty(t, first.AtUserIDs)
	none(t, s)
	send("handoff", follow)
	sent := deliver(t, s, "sent")
	require.Equal(t, []string{"a"}, sent.AtUserIDs)
	require.Contains(t, sent.Text, question)
	require.NotContains(t, sent.Text, "切换主备")
	require.NotContains(t, sent.Text, "上轮建议")
	send("again", follow)
	status := deliver(t, s, "sent")
	require.Contains(t, status.Text, "钉钉已受理")
	require.Empty(t, status.AtUserIDs)
	none(t, s)
	require.Equal(t, 2, calls)
}

// Simulate an answer that uses a real approved hit but adds an unsupported
// step. The fallback may preserve the question, never that step or SDK state.
func rejectedAnswer(t *testing.T, in codex.Input) codex.Result {
	t.Helper()
	r := guide(lookup(t, in).ID)
	r.AnswerItems[0].Text = "**请核对诊断日志。** 未核实的草稿，建议切换主备。"
	return r
}

func TestFallbackCommandImpactAfterDelivery(t *testing.T) {
	t.Run("rejected", func(t *testing.T) { checkCommandImpact(t, false) })
	t.Run("composed", func(t *testing.T) { checkCommandImpact(t, true) })
}

func checkCommandImpact(t *testing.T, composed bool) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	const original = "我在 NSAG 7.0.21.27 上按速查执行 docker exec apisix 和 60000 端口查管理面路由，提示没有 apisix 容器，是不是容器挂了或安装异常？"
	var follow codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		var m struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &m))
		if m.Message == original {
			if composed {
				r := guide(lookup(t, in).ID)
				r.AnswerItems[0].Text = "**请核对诊断日志。** 管理台登录和业务访问是否正常？"
				return r, nil
			}
			return rejectedAnswer(t, in), nil
		}
		follow = in
		return ask("fault_time", "发生时间？"), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		who, answer, status string
		at                  int64
		want                bool
	}{
		{"normal", "业务访问正常，只有这条命令报错。", "sent", 1100, true},
		{"failed", "管理台登录失败，业务正常。", "sent", 1100, true},
		{"short", "业务正常", "sent", 1100, true},
		{"reverse", "业务正常，管理台登录失败。", "sent", 1100, true},
		{"ask", "业务正常吗？", "sent", 1100, false},
		{"vague", "正常", "sent", 1100, false},
		{"other", "另一台设备业务正常", "sent", 1100, false},
		{"next", "业务正常，另一个问题怎么处理？", "sent", 1100, false},
		{"stale", "业务正常", "sent", 602000, false},
		{"unknown", "业务正常", "unknown", 1100, false},
		{"error", "业务正常", "failed", 1100, false},
	} {
		t.Run(tc.who, func(t *testing.T) {
			receive(t, s, message("one"+tc.who, tc.who, original, 900))
			process(t, s)
			d := deliver(t, s, tc.status)
			require.Equal(t, composed, d.Composed)
			require.Contains(t, d.Text, "业务")
			require.NotContains(t, d.Text, "草稿")
			follow = codex.Input{}
			receive(t, s, message("two"+tc.who, tc.who, tc.answer, tc.at))
			process(t, s)
			deliver(t, s, "sent")
			var seen struct {
				Previous *struct{ Original string } `json:"previous_case"`
				Last     string                     `json:"last_delivered_reply"`
				Site     catalog.Observations       `json:"observations"`
			}
			require.NoError(t, json.Unmarshal([]byte(follow.Prompt), &seen))
			require.Equal(t, tc.want, seen.Previous != nil)
			require.NotContains(t, follow.Prompt, "未核实的草稿")
			require.Empty(t, follow.ThreadID)
			if tc.want {
				require.Equal(t, original, seen.Previous.Original)
				body, _, _ := strings.Cut(d.Text, "〔")
				require.Equal(t, body, seen.Last)
				require.Len(t, seen.Site, 1)
				require.Equal(t, "7.0.21.27", seen.Site[0].Version)
			} else {
				require.Empty(t, seen.Last)
				require.NotContains(t, follow.Prompt, "7.0.21.27")
			}
		})
	}
}
