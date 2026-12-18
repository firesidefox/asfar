package aftersales_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestGatewayScopeBeforeNSAGDefault(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Products = []catalog.Product{{Code: "NSAG", Name: "NSAG 网关", Enabled: true}}
	c.Groups = map[string][]string{"room": {"nsag"}}
	calls, redirected := 0, 0
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "product_scope" && d.Outcome == "redirect" {
			redirected++
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if len(c.Products) == 2 {
			require.Contains(t, in.Prompt, `"group_default_products":["ssl-5"]`)
			require.NotContains(t, in.Prompt, `"observed_version"`)
		}
		return ask("product", "请确认管理对象。"), nil
	})
	s := open(t, c)
	i := 0
	send := func(q string) a.Delivery {
		i++
		id := fmt.Sprint(i)
		receive(t, s, message(id, id, q, int64(i)))
		process(t, s)
		return deliver(t, s, "sent")
	}
	for _, tc := range []struct{ question, family string }{
		{"5.2.4sp7网关反向代理，如何透传 host", "SSL-5"},
		{"请问，5.2.5 SP3 安全认证网关证书如何更换", "SSL-5"},
		{"网关版本是 V5.2.4 SP7，日志在哪？", "SSL-5"},
		{"安全认证网关 5 系列，无法登录，请转研发", "SSL-5"},
		{"SSL-5.2 网关的用户怎么导入", "SSL-5"},
		{"6 系网关如何排障？", "SSL-6"},
		{"W系列网关的策略怎么查", "SSL-6"},
		{"SAG-W 的日志怎么导出", "SSL-6"},
	} {
		d := send(tc.question)
		require.Contains(t, d.Text, tc.family, tc.question)
		require.Contains(t, d.Text, "支持渠道")
		require.NotContains(t, d.Text, "撤回")
		require.NotContains(t, d.Text, "已转")
		require.False(t, d.Composed)
		require.Empty(t, d.AtUserIDs)
	}
	require.Zero(t, calls)
	require.Equal(t, 8, redirected)
	for _, q := range []string{
		"7.0.29.2 代理 5.2.4 SP7 网关 60443 失败", "NSAG 7.0.29.2 代理后端 5 系网关失败",
		"后端是 5 系网关，代理连接失败", "5 系网关作为后端，前端是 7.0.29.2，请查前端",
		"5 系客户端 SSLProxy 连接 NSAG", "5 系网关客户端登录报错", "SSL5 客户端证书在哪",
		"5.2.4.7 网关地址", "网关 5.2.4.7 的连通性", "日志里显示 5.2.4sp7网关",
		"5.2.4 SP7", "不是 5 系网关，是 NSAG", "5.2.4sp7网关如何迁移到 NSAG",
		"网关的 TLS 版本是 5.2.4", "SSL50 页面异常",
	} {
		require.Contains(t, send(q).Text, "请确认管理对象", q)
	}
	c.Products = append(c.Products, catalog.Product{Code: "SSL-5", Name: "安全认证网关 5 系列", Enabled: true})
	s = open(t, c)
	require.Contains(t, send("5.2.4 SP7 网关反向代理").Text, "请确认管理对象")
}

func TestGatewayCorrectionRetiresPreviousGuidance(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	c.Clock = func() time.Time { return time.UnixMilli(100) }
	n := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		n++
		if n == 1 {
			r := guide(lookup(t, in).ID)
			r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。**"
			return r, nil
		}
		require.NotContains(t, in.Prompt, "系统诊断页")
		return ask("product", "请确认管理对象。"), nil
	})
	s := open(t, c)
	send := func(id, q string, at int64) a.Delivery {
		receive(t, s, message(id, "one", q, at))
		process(t, s)
		return deliver(t, s, "sent")
	}
	require.True(t, send("initial", "NSAG 7.0.29.2 日志如何导出", 90).Composed)
	d := send("change", "刚才说错了，实际是 5 系网关", 120)
	require.Contains(t, d.Text, "SSL-5")
	require.Contains(t, d.Text, "撤回")
	repeated := send("repeat", "再发一次", 130)
	require.Contains(t, repeated.Text, "SSL-5")
	require.NotContains(t, repeated.Text, "系统诊断页")
	handoff := send("handoff", "刚才这个问题，请转研发", 140)
	require.Contains(t, handoff.Text, "SSL-5")
	require.Empty(t, handoff.AtUserIDs)
	require.Equal(t, 1, n)
	require.Contains(t, send("new", "新问题，NSAG 的日志在哪？", 150).Text, "请确认管理对象")
	require.Equal(t, 2, n)
}
