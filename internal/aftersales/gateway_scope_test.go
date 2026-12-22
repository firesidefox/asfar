package aftersales_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestGatewayBaseVersionScopesPublishedLogs(t *testing.T) {
	const version = "7.0.29.2"
	const question = "网关基础版本是 7.0.29.2。今天 14:20 左右创建证书会话时连接 PPS 超时。运行日志里已选 PPS，该怎么取？"
	const passage = "请在运行日志中选择服务 PPS 和故障节点。"
	c := setup(t)
	c.ComposeGuidance = true
	c.Groups = map[string][]string{"room": {"nsag"}}
	all := catalog.Scope{All: true}
	c.Products = []catalog.Product{{
		Code: "NSAG", Name: "NSAG 网关", Enabled: true,
		Versions:  []catalog.Version{{ID: "standard", Series: "7.x", Version: version, Status: "active", EvidenceRef: catalog.NSAGIndexRef(version)}},
		Resources: []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}},
	}}
	item := retrieval.Item{ID: "login", DocumentID: "login", Title: "认证与登录.md", Content: passage, Original: passage,
		GitPath: "login.md", Approved: true, Scope: catalog.Scope{Include: []string{version}}, Revision: "1"}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "kb", Scope: all, Items: []retrieval.Item{item}}}}})
	require.NoError(t, err)
	var want, current string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var hits retrieval.Result
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "PPS 运行日志"})
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.Equal(t, want, hits.Version, current)
		if want == "" {
			require.Empty(t, hits.Evidence)
			require.Equal(t, "error", toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": "login"}))
			return ask("version", "请核对网关基础版本。"), nil
		}
		require.Len(t, hits.Evidence, 1)
		doc := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": hits.Evidence[0].DocumentID})
		require.Contains(t, doc, passage)
		answer := guide(hits.Evidence[0].ID)
		answer.AnswerItems[0].Text = "**" + passage + "**"
		return answer, nil
	})
	s := open(t, c)
	i := 0
	check := func(q, expected string) {
		t.Helper()
		i++
		id := fmt.Sprint(i)
		want, current = expected, q
		receive(t, s, message(id, id, q, int64(1000+i)))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Equal(t, expected != "", d.Composed, q)
		if d.Composed {
			require.Contains(t, d.Text, passage)
		}
	}
	check(question, version)
	check("7.0.29.2版本网关提示：资源管理服务日志容量已超过阈值80%，如何查看日志？", version)
	check("安全认证网关7.0.29.2 如何查看 PPS 运行日志？", version)
	check("NSAG（版本7.0.29.2）如何查看 PPS 运行日志？", version)
	// A new question from the same sender cannot inherit the earlier gateway.
	want, current = "", "另一个问题，PPS 运行日志怎么取？"
	receive(t, s, message("next", "1", current, 1020))
	process(t, s)
	require.False(t, deliver(t, s, "sent").Composed)
	for _, q := range []string{
		"连接 PPS 超时，运行日志里能选 PPS，怎么取？", "7.0.29.2", "网关基础版本是 7.0。",
		"网关基础版本是 7.0.99.9。", "网关基础版本是 7.0.29.2-patch005.zip",
		"假如网关基础版本是 7.0.29.2，怎么取？", "网关基础版本是 7.0.29.2 吗？",
		"AISG 网关基础版本是 7.0.29.2。", "另一台 NSAG 网关基础版本是 7.0.29.2。",
		"网关基础版本是 7.0.29.2，实际输出却是 7.0.28.10。",
		"网关基础版本是 7.0.29.2。两台设备的日志怎么取？", "网关基础版本是 7.0.29.2，备机怎么取日志？",
		"网关基础版本是 7.0.29.2，这是目标版本。", "网关基础版本是 7.0.29.2，设备型号是 AISG。",
		"NSAG 基础版本为 7.0.29.2，这只是举例。", "网关基础版本是 7.0.29.2，实际版本尚未确认。",
	} {
		check(q, "")
	}
	c.Products[0].Versions[0].Status = "draft"
	s = open(t, c)
	check(question, "")
	c.Products[0].Versions[0].Status = "active"
	c.Groups = nil
	s = open(t, c)
	check(question, "")
	check("NSAG 基础版本为 7.0.29.2。", version)
	c.Products = append(c.Products, catalog.Product{Code: "AISG", Name: "AISG 网关", Enabled: true})
	c.Groups = map[string][]string{"room": {"nsag", "aisg"}}
	s = open(t, c)
	check(question, "")
	check("NSAG 网关基础版本：7.0.29.2，怎么取运行日志？", version)
}

func TestGatewayScopeBeforeNSAGDefault(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Products = []catalog.Product{{Code: "NSAG", Name: "NSAG 网关", Enabled: true}}
	c.Groups = map[string][]string{"room": {"nsag"}}
	calls, redirected := 0, 0
	wantDefault := "ssl-5"
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "product_scope" && d.Outcome == "redirect" {
			redirected++
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if len(c.Products) == 2 {
			require.Contains(t, in.Prompt, `"group_default_products":["`+wantDefault+`"]`)
			if wantDefault == "ssl-5" {
				require.NotContains(t, in.Prompt, `"observed_version"`)
			}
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
		{"TBSG 网关如何查看策略？", "GA 网关"},
		{"请问，tbsg网关登录失败", "GA 网关"},
		{"TBSG 网关如何通过 UKey 登录？", "GA 网关"},
		{"TBSG-A 网关管理台如何登录？", "GA 网关"},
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
	require.Equal(t, 12, redirected)
	for _, q := range []string{
		"7.0.29.2 代理 5.2.4 SP7 网关 60443 失败", "NSAG 7.0.29.2 代理后端 5 系网关失败",
		"后端是 5 系网关，代理连接失败", "5 系网关作为后端，前端是 7.0.29.2，请查前端",
		"5 系客户端 SSLProxy 连接 NSAG", "5 系网关客户端登录报错", "SSL5 客户端证书在哪",
		"5.2.4.7 网关地址", "网关 5.2.4.7 的连通性", "日志里显示 5.2.4sp7网关",
		"5.2.4 SP7", "不是 5 系网关，是 NSAG", "5.2.4sp7网关如何迁移到 NSAG",
		"网关的 TLS 版本是 5.2.4", "SSL50 页面异常",
		"TBSG 客户端登录失败", "TBSG 登录失败", "经由 TBSG 网关连接异常",
		"TBSG 网关作为后端，怎么核对转发？", "TBSG 网关和 AISG 网关都不通",
		"TBSG 网关的客户端异常", "TBSG 网关与 NSAG 比较", "TBSG 网关经由其他设备连接失败",
		"TBSG 网关作为业务后端，前端代理报错", "TBSG 网关，SCP 连接失败",
		"TBSG 网关通过第三方代理连接失败", "TBSG 网关支持公司的 CA 签发的证书吗？",
		"TBSG-A 作为后端，如何核对转发？", "TBSG-ABC 如何查看策略？",
	} {
		require.Contains(t, send(q).Text, "请确认管理对象", q)
	}
	c.Products = append(c.Products, catalog.Product{Code: "SSL-5", Name: "安全认证网关 5 系列", Enabled: true})
	s = open(t, c)
	require.Contains(t, send("5.2.4 SP7 网关反向代理").Text, "请确认管理对象")
	c.Products[1] = catalog.Product{Code: "SSL-GA", Name: "GA 网关", Enabled: true}
	wantDefault = "ssl-ga"
	s = open(t, c)
	require.Contains(t, send("TBSG 网关如何查看策略？").Text, "请确认管理对象")
	require.Contains(t, send("TBSG-A 登录异常").Text, "请确认管理对象")
	wantDefault = "nsag"
	require.Contains(t, send("OneConnect 经由 TBSG 网关连接失败").Text, "请确认管理对象")
	c.Products[1] = catalog.Product{Code: "edge", Name: "边界设备", Aliases: []string{"TBSG 网关"}, Enabled: true}
	wantDefault = "edge"
	s = open(t, c)
	require.Contains(t, send("TBSG 网关如何查看策略？").Text, "请确认管理对象")
	require.Contains(t, send("TBSG网关如何查看策略？").Text, "请确认管理对象")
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
