package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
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
	receive(t, s, message("denial-colon", "four", "NSAG 7.0.29.2 sys 登录，打开网络诊断页面报错：403。", 100))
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

func TestMenuDenialNetworkReportContinuesOnlyDeliveredCheck(t *testing.T) {
	const report = "NSAG 7.0.29.2 sys 登录，打开链路检测页面看到 403。"
	const route = "| /403 / /404 | 无权限 / 未找到页面 | 守卫拒绝时跳转 name: 'no-permission'（/403） |"
	c := configuredMenuPilot(t, route)
	var resumed bool
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		resumed = strings.Contains(in.Prompt, report) && strings.Contains(in.Prompt, "last_delivered_reply")
		return ask("fault_time", "请提供发生时间。"), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		key, message string
		continued    bool
	}{
		{"xhr", "同一会话，F12 里 XHR 请求返回了 403。", true},
		{"network-row", "同一会话，F12 里 GET /diagnosis/view 403 Forbidden。", true},
		{"network-post", "同一会话，网络面板中 POST /diag/test 403", true},
		{"other-status", "同一会话，F12 里 GET /api/403/details 200。", false},
		{"row-count", "同一会话，F12 里请求返回 403 条记录。", false},
		{"sample-row", "同一会话，如果 F12 出现 GET /diagnosis/view 403 怎么办？", false},
		{"business-row", "同一会话，业务资源的 F12 里 GET /diagnosis/view 403。", false},
		{"no-redirect", "同一会话，F12 里页面没有跳转，XHR 请求返回了 403。", true},
		{"no-redirect-route", "同一会话，地址栏未跳转到 /403，但 XHR 请求返回了 HTTP 403。", true},
		{"no-redirect-address", "同一会话，地址栏未跳转，但接口返回了 HTTP 403。", true},
		{"no-redirect-short", "同一登录会话，页面没跳转。网络面板里接口返回了 403。", true},
		{"no-denial", "同一会话，F12 里没有请求返回 403。", false},
		{"neither", "同一会话，页面未跳转到 /403，F12 里也没有请求返回 403。", false},
		{"conditional-trace", "同一会话，如果页面没跳转，XHR 请求返回了 403 怎么办？", false},
		{"other-host", "同一会话，另一台页面没跳转，XHR 请求返回了 403。", false},
		{"no-route-alone", "同一会话，地址栏未跳转到 /403。", false},
		{"route", "同一会话，地址栏跳到了 /403，网络面板没有失败请求。", true},
		{"other", "另一台设备 F12 里 XHR 请求返回了 403。", false},
		{"unrelated", "同一会话，业务资源的 XHR 请求返回了 403。", false},
		{"hypothesis", "如果网络面板里请求返回了 403 怎么办？", false},
		{"bare", "403", false},
		{"other-user", "同一会话，F12 里 XHR 请求返回了 403。", false},
		{"late", "同一会话，F12 里 XHR 请求返回了 403。", false},
	} {
		t.Run(tc.key, func(t *testing.T) {
			now := c.Clock().UnixMilli()
			receive(t, s, message(tc.key, tc.key, report, now))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "页面跳转")
			m := message(tc.key+"-reply", tc.key, tc.message, now+100)
			if tc.key == "other-user" {
				m = message(tc.key+"-reply", "someone-else", tc.message, now+100)
			}
			if tc.key == "late" {
				m.CreatedAt += (11 * time.Minute).Milliseconds()
			}
			resumed = false
			receive(t, s, m)
			process(t, s)
			require.Equal(t, "请提供发生时间。", deliver(t, s, "sent").Text)
			require.Equal(t, tc.continued, resumed)
		})
	}
}

func TestMenuDenialClarificationCannotAttribute403ToCurrentAccount(t *testing.T) {
	c := configuredMenuPilot(t, "")
	var draft string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		return ask("fault_time", draft), nil
	})
	s := open(t, c)
	for _, tc := range []struct{ name, claim string }{
		{"cause", "403 说明当前账号没有权限"},
		{"clause", "403，当前账号没有权限"},
		{"account", "403 说明当前账户没有权限"},
		{"leading", "当前账号权限不足"},
		{"access", "403 说明当前账号没有访问权限"},
		{"missing", "当前账号缺少权限"},
		{"menu", "403 说明当前 sys 账号缺少网络诊断权限"},
		{"role", "该角色没有网络诊断菜单的访问权限"},
		{"sys", "当前 sys 用户的菜单权限不足"},
		{"forbidden", "403 确认当前用户无权访问"},
		{"backend", "后端接口拒绝了这次请求"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft = tc.claim + "，几点出现的？"
			receive(t, s, message("denied-"+tc.name, tc.name, "NSAG 7.0.29.2 管理台里，XHR 请求返回了 403。", c.Clock().UnixMilli()))
			process(t, s)
			d := deliver(t, s, "sent")
			require.NotContains(t, d.Text, tc.claim)
			require.Contains(t, d.Text, "请求方法")
			require.Contains(t, d.Text, "脱敏路径")
			require.Empty(t, d.AtUserIDs)
		})
	}
}

func TestMenuDenialRequestDetailsResumeTheSafeQuestion(t *testing.T) {
	const report = "NSAG 7.0.29.2 管理台里，XHR 请求返回了 403。"
	const draft = "说明是后端接口拒绝，几点出现的？"
	c := configuredMenuPilot(t, "")
	var prompt string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		prompt = in.Prompt
		if strings.Contains(prompt, `"message":"`+report+`"`) {
			r := ask("fault_time", draft)
			r.ThreadID = "discarded"
			return r, nil
		}
		return ask("affected_object", "请补充对应时段的脱敏日志。"), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		key, reply string
		continued  bool
	}{
		{"full", "上午10点，GET /diagnosis/view", true},
		{"time last", "GET /diagnosis/view，上午10点", true},
		{"time last with punctuation", "GET /diagnosis/view，上午10点。", true},
		{"two requests", "GET /diagnosis/view，上午10点，GET /other", false},
		{"redacted path only", "GET /diagnosis/view，现场没有记时间。", false},
		{"different host", "GET /diagnosis/view，另一台设备上午10点", false},
		{"short", "10:30", true},
		{"other", "另一台设备上午10点，GET /diagnosis/view", false},
		{"topic", "10:30，GET /diagnosis/view。另一个问题，登录失败怎么查？", false},
		{"unrelated", "GET /diagnosis/view", false},
	} {
		t.Run(tc.key, func(t *testing.T) {
			now := c.Clock().UnixMilli()
			receive(t, s, message(tc.key, tc.key, report, now))
			process(t, s)
			safe := deliver(t, s, "sent")
			require.Contains(t, safe.Text, "脱敏路径")
			receive(t, s, message(tc.key+"-reply", tc.key, tc.reply, now+100))
			process(t, s)
			deliver(t, s, "sent")
			require.NotContains(t, prompt, draft)
			require.Equal(t, tc.continued, strings.Contains(prompt, report))
			require.Equal(t, tc.continued, strings.Contains(prompt, safe.Text))
		})
	}
}

func TestMenuDenialNetworkRowKeepsRequestDetails(t *testing.T) {
	const report = "NSAG 7.0.29.2 管理台 F12 里 GET /diagnosis/view 403 Forbidden。"
	const draft = "后端接口拒绝了这次请求，几点出现的？"
	c := configuredMenuPilot(t, "")
	var prompt string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		prompt = in.Prompt
		if strings.Contains(prompt, `"message":"`+report+`"`) {
			return ask("fault_time", draft), nil
		}
		return ask("affected_object", "后端接口拒绝了这次请求，能提供日志吗？"), nil
	})
	s := open(t, c)
	now := c.Clock().UnixMilli()
	receive(t, s, message("report", "me", report, now))
	process(t, s)
	reply := deliver(t, s, "sent")
	require.NotContains(t, reply.Text, "后端接口拒绝")
	require.Contains(t, reply.Text, "发生时间")
	require.NotContains(t, reply.Text, "请补充发生时间、请求方法和脱敏路径")
	require.NotContains(t, reply.Text, "/diagnosis/view")
	receive(t, s, message("time", "me", "上午10点", now+100))
	process(t, s)
	follow := deliver(t, s, "sent")
	require.NotContains(t, follow.Text, "后端接口拒绝")
	require.NotContains(t, follow.Text, "请补充发生时间")
	require.Contains(t, follow.Text, "记录")
	require.Contains(t, prompt, report)
	require.Contains(t, prompt, reply.Text)
	require.NotContains(t, prompt, draft)
}
