package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestStandaloneMenuDenialUsesPublishedRouteBeforeAssigningBlame(t *testing.T) {
	const question = "还是这台 NSAG 7.0.29.2，sys 登录，“启用网络诊断工具”已开启，“网络配置”下仍看不到“网络诊断”。同一会话打开网络诊断页面看到了 403。现场先不改配置，我怎么确认是不是权限问题？要截哪些信息给你？"
	const route = "| /403 / /404 | 无权限 / 未找到页面 | 守卫拒绝时跳转 name: 'no-permission'（/403） |"
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Products, c.ComposeGuidance = pair(t), true
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{KBID: "kb", Scope: all, Items: []retrieval.Item{{
		ID: "denial", DocumentID: "routes", Title: "控制台路由.md", Content: route, GitPath: "routes.md", GitPart: 1, Original: route, Approved: true, Scope: all, Revision: "a",
	}}}}}})
	require.NoError(t, err)
	var other bool
	var called bool
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		called = true
		if other {
			return ask("purpose", "请结合已提供的现场详情进一步核对。"), nil
		}
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "no-permission /403 无权限 跳转"})
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.NotEmpty(t, hits.Evidence)
		r := guide(hits.Evidence[0].ID)
		r.AnswerItems[0].Text = "**先确认当前角色。** 若只是被跳到无权限页，说明是前端路由守卫拒绝；若有一条具体接口返回 HTTP 403，则属后端接口拒绝。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("denial", "one", question, 100))
	process(t, s)
	d := deliver(t, s, "sent")
	for _, word := range []string{"页面跳转", "具体请求", "路径", "脱敏", "时间", "状态码", "控制台路由.md"} {
		require.Contains(t, d.Text, word)
	}
	for _, word := range []string{"确认当前角色", "前端路由守卫拒绝", "后端接口拒绝", "修改权限"} {
		require.NotContains(t, d.Text, word)
	}

	require.False(t, called, "a published route should suffice without asking for a model draft")
	receive(t, s, message("denial-variant", "two", "NSAG 7.0.29.2 管理台里我还没看到链路检测。打开链路检测页面显示 403，是前端还是后端的问题？", 100))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "控制台路由.md")
	require.False(t, called)
	receive(t, s, message("denial-field", "three", "NSAG 7.0.29.2 sys 登录，networkDiagnosis=true，打开网络诊断页面报 403，能确定是权限不够吗？", 100))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "控制台路由.md")
	require.False(t, called)
	other = true
	const report = "NSAG 7.0.29.2 sys 登录，打开链路检测页面看到 403。"
	for _, tc := range []struct{ name, msg string }{
		{"xhr", report + "网络面板 XHR 请求返回 HTTP 403。"},
		{"xhr-status", report + "F12 里 XHR 请求返回了 403。"},
		{"network-panel", report + "Network 里怎么核对？"},
		{"probe", report + "后端资源 ping 不通。"},
		{"no-version", "NSAG sys 登录，打开链路检测页面看到 403。"},
		{"quote", report},
		{"image", report},
		{"handoff", report + "请转研发。"},
		{"other", report + "另一个问题，怎么调整访问策略？"},
		{"other-product", "CA 7.0.29.2 sys 登录，打开链路检测页面看到 403。"},
		{"resource", "NSAG 7.0.29.2 sys 登录，打开业务资源页面看到了 403。"},
		{"hypothesis", "NSAG 7.0.29.2 sys 登录，如果打开链路检测页面看到 403 怎么办？"},
		{"negation", "NSAG 7.0.29.2 sys 登录，打开链路检测页面没有看到 403。"},
		{"different-device", "NSAG 7.0.29.2 sys 登录，另一台打开链路检测页面看到 403。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called = false
			m := message("denial-"+tc.name, tc.name, tc.msg, 200)
			switch tc.name {
			case "image":
				m.Images = []ingress.Image{{Number: 1, Code: "picture"}}
			case "quote":
				m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "unrelated"
			}
			receive(t, s, m)
			process(t, s)
			reply := deliver(t, s, "sent")
			require.NotContains(t, reply.Text, "控制台路由.md")
			require.True(t, called, "allow the runtime to handle the actual question")
		})
	}
}
