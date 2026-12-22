package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedGuidanceUsesOneScopedAnswerAndRepeatsIt(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Products = pair(t)
	c.Clock = func() time.Time { return time.UnixMilli(150) }
	all := catalog.Scope{All: true}
	v := catalog.Scope{Include: []string{"7.0.29.2"}}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: all}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{
			{ID: "A", Title: "请求排查", Content: "请核对用户访问日志的命中资源和上游状态。", Approved: true, Revision: "1", Scope: all},
			{ID: "B", Title: "参数入口", Content: "进入目标资源的“后端 HTTP 参数 → HTTP 请求 → 自定义 Host 字段”。", Approved: true, Revision: "1", Scope: v},
			{ID: "C", Title: "内容兼容与安全边界", Content: "只有“页面兼容问题”时，先确认失败是地址路径、响应体/响应头还是字符集。", Approved: true, Revision: "1", Scope: all},
		}}}}})
	require.NoError(t, err)
	const draft = "**状态码 200 还不能证明图片正常。**\n\n" +
		"1. 核对响应体/响应头，区分路径和其他兼容问题。\n2. 核对用户访问日志的命中资源和上游状态。\n" +
		"3. 进入目标资源的“后端 HTTP 参数 → HTTP 请求 → 自定义 Host 字段”，对照直连请求的 Host。\n\n" +
		"```text\norigin.example.test:6102\n```\n\n**还不能确认根因。** 仅有状态码不足以支持 Host 方向的假设。"
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.True(t, in.ComposeGuidance)
		require.False(t, in.Handbook)
		ids := []string{}
		for _, q := range []string{"上游状态", "自定义 Host 字段", "响应体/响应头"} {
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": q})
			var result retrieval.Result
			require.NoError(t, json.Unmarshal([]byte(raw), &result), raw)
			require.NotEmpty(t, result.Evidence, raw)
			ids = append(ids, result.Evidence[0].ID)
		}
		r := guide(ids[0])
		r.AnswerItems[0].EvidenceIDs = append(ids, ids[0])
		r.AnswerItems[0].Text = strings.ReplaceAll(draft, " → ", " -> ")
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("q", "one", "NSAG 7.0.29.2，直连 origin.example.test:6102 正常，经代理验证码返回 200 HTML，如何排查？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.True(t, d.Composed)
	require.Equal(t, draft+"〔nsag · 请求排查、参数入口、内容兼容与安全边界〕", d.Text)
	require.Empty(t, d.AtUserIDs)
	receive(t, s, message("repeat", "one", "再发一次", 200))
	process(t, s)
	repeat := deliver(t, s, "sent")
	require.True(t, repeat.Composed)
	require.Equal(t, d.Text, repeat.Text)
	require.Equal(t, 1, calls)
}

func TestUnsafePublishedDraftFallsBackToReviewedSteps(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	var draft string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.Nil(t, in.MCP)
			return codex.Result{}, codex.ErrResult
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = draft
		return r, nil
	})
	s := open(t, c)
	for i, bad := range []string{
		"任意文字", "**进入未发布菜单。**", "**请查看诊断日志。** 已通知研发", "**诊断日志已支持版本。**",
		"**先查看诊断日志。** 已**修复**", "**请导出诊断日志。**〔nsag · 其他出处〕",
		"**导出诊断日志。** @all", "**查看诊断日志。** https://example.test", "**导出诊断日志。** 密码=foo",
		"**导出诊断日志。** 从 192.168.12.23 获取。", "**导出诊断日志。**\n\n```\nfoo.example.test:8443\n```",
		"**导出诊断日志。** 然后重启网关。", "**导出诊断日志。**\n\n```text\n参数", "**导出诊断日志。**\n**来源** 虚构说明",
		"**导出诊断日志。** 进入“系统诊断页 → 未发布配置”。",
		"**导出诊断日志。** 进入“系统诊断页 -> 未发布配置”。",
		"**导出诊断日志。** 核对 origin.example.test:610。", "**导出诊断日志。** 建议改成 9.9.9.9。",
		"**导出诊断日志。** 页面兼容问题已修复。", "**导出诊断日志。** 这个版本支持证书登录，也支持上述假设。",
		"**导出诊断日志。** 页面兼容问题，确认当前版本兼容 CA。",
	} {
		draft = bad
		receive(t, s, message(string(rune('a'+i)), "one", "origin.example.test:6102 怎么导出诊断日志？", int64(100+i)))
		process(t, s)
		d := deliver(t, s, "sent")
		require.False(t, d.Composed, bad)
		require.Equal(t, "请在系统诊断页导出诊断日志。〔nsag · 诊断日志〕", d.Text, bad)
	}
}

func TestPublishedGuidanceKeepsEvidenceHandlesOutOfProse(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	repairs := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			repairs++
			r := guide("ev_1")
			r.AnswerItems[0].Text = "**在系统诊断页导出诊断日志。**（ev_1）"
			return r, nil
		}
		id := lookup(t, in).ID
		r := guide(id)
		r.AnswerItems[0].Text = "**在系统诊断页导出诊断日志。**（" + id + "）"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("labels", "one", "怎么导出诊断日志？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, 1, repairs)
	require.False(t, d.Composed)
	require.Equal(t, "请在系统诊断页导出诊断日志。〔nsag · 诊断日志〕", d.Text)
}

func TestPublishedGuidanceRepairCountsDistinctPassages(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	all := retrieval.Scope{All: true}
	binding := retrieval.Binding{KBID: "manual", Scope: all}
	for i := range 7 {
		id := strconv.Itoa(i)
		binding.Items = append(binding.Items, retrieval.Item{ID: id, Title: "记录" + id,
			Content: "请在系统诊断页导出诊断日志。", Approved: true, Revision: "1", Scope: all})
	}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{binding}}})
	require.NoError(t, err)
	var distinct, repairs int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			repairs++
			selected := min(distinct, 6)
			require.Equal(t, selected, strings.Count(in.Prompt, `"evidence_id"`))
			r := guide("ev_" + strconv.Itoa(selected))
			r.AnswerItems[0].Text = "**在系统诊断页导出诊断日志。**"
			return r, nil
		}
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "诊断日志"})
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.Len(t, hits.Evidence, 7)
		r := guide(hits.Evidence[0].ID)
		for i := 1; i < 8; i++ {
			r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, hits.Evidence[i%distinct].ID)
		}
		r.AnswerItems[0].Text = "未排版的草稿"
		return r, nil
	})
	s := open(t, c)
	for _, n := range []int{1, 6, 7} {
		distinct, repairs = n, 0
		id := strconv.Itoa(n)
		receive(t, s, message(id, id, "怎么导出诊断日志？", 100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Equal(t, 1, repairs)
		require.True(t, d.Composed)
	}
}

func TestPublishedGuidanceCanRecoverWithoutToolsOrNewReferences(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	var phases []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "runtime" || d.Stage == "repair_runtime" {
			require.Empty(t, d.Sources)
			require.GreaterOrEqual(t, d.ElapsedMS, int64(0))
			phases = append(phases, d.Stage)
		}
	}
	var id string
	retries := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			id = lookup(t, in).ID
			r := guide(id)
			r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。** 原为空则清空。"
			return r, nil
		}
		retries++
		require.Nil(t, in.MCP)
		require.Empty(t, in.ThreadID)
		require.NotContains(t, in.Prompt, id)
		require.Contains(t, in.Prompt, `"evidence_id":"ev_1"`)
		require.Contains(t, in.Prompt, "只从 ev_1 中按原顺序选择")
		require.Contains(t, in.Prompt, "请在系统诊断页导出诊断日志。")
		require.NotContains(t, in.Prompt, "原为空则清空")
		r := guide("ev_1")
		r.AnswerItems[0].Text = "**在系统诊断页导出诊断日志。**"
		if retries == 2 {
			r.AnswerItems[0].EvidenceIDs = []string{"invented"}
		}
		return r, nil
	})
	s := open(t, c)
	for i, user := range []string{"first", "second"} {
		receive(t, s, message(user, user, "怎么导出诊断日志？", 100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Equal(t, i+1, retries)
		require.Equal(t, []string{"runtime", "repair_runtime"}, phases)
		phases = nil
		require.Equal(t, i == 0, d.Composed)
		require.NotContains(t, d.Text, "清空")
		if i == 1 {
			require.Equal(t, "请在系统诊断页导出诊断日志。〔nsag · 诊断日志〕", d.Text)
		}
	}
}

func TestPublishedGuidanceRepairKeepsVerifiedMenuOrder(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	all := retrieval.Scope{All: true}
	const excerpt = "系统管理员进入「网络配置 → 网络诊断」核对诊断日志。"
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{{
			ID: "A", DocumentID: "doc", Title: "诊断日志", GitPath: "guide.md", Original: excerpt,
			Content: excerpt, Approved: true, Revision: "1", Scope: all,
		}}}}}})
	require.NoError(t, err)
	var id, path, outcome, draft string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "repair" {
			outcome = d.Outcome
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			id = lookup(t, in).ID
			r := guide(id)
			r.AnswerItems[0].Text = draft
			return r, nil
		}
		require.Nil(t, in.MCP)
		require.Contains(t, in.Prompt, excerpt)
		require.Contains(t, in.Prompt, "中文引号")
		require.Contains(t, in.Prompt, "逐字引用")
		require.Contains(t, in.Prompt, "缺少完整依据时才省略路径")
		r := guide("ev_1")
		r.AnswerItems[0].Text = "**系统管理员的标准入口是「" + path + "」。**"
		return r, nil
	})
	s := open(t, c)
	const menuDraft = "**系统管理员的标准入口是网络配置 → 网络诊断。**"
	const incomplete = "**系统管理员的标准入口是网络配置 → 其他工具 → 网络诊断。**"
	for i, tc := range []struct{ path, outcome, draft string }{
		{"网络配置 → 网络诊断", "", menuDraft},
		{"网络配置 → 网络诊断", "accepted", incomplete},
		{"网络诊断 → 网络配置", "menu_order", incomplete},
		{"网络配置 → 网络诊断", "accepted", "**核对网络诊断。**\n```text\n菜单：网络配置 → 网络诊断\n```"},
	} {
		path, outcome, draft = tc.path, "", tc.draft
		key := strconv.Itoa(i)
		receive(t, s, message(key, key, "系统管理员在哪里看网络诊断？", int64(100+i)))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Equal(t, tc.outcome, outcome)
		require.Equal(t, tc.outcome == "" || tc.outcome == "accepted", d.Composed)
		if tc.outcome == "" {
			require.Equal(t, menuDraft+"〔nsag · 诊断日志〕", d.Text, "no second model call for a verified path")
		} else {
			require.Equal(t, d.Composed, strings.Contains(d.Text, "「"+path+"」"))
		}
	}
}

func TestPublishedGuidanceRepairsVersionBoundsAndHandlesCommandErrors(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(100) }
	c.ComposeGuidance = true
	all := retrieval.Scope{All: true}
	const excerpt = "版本 <= 3.2.1 使用旧管理组件。先核对部署清单。"
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{{
			ID: "A", DocumentID: "doc", Title: "管理组件", GitPath: "guide.md", Original: excerpt,
			Content: excerpt, Approved: true, Revision: "1", Scope: all,
		}}}}}})
	require.NoError(t, err)
	var mode, outcome, id, hint string
	c.Observe = func(d a.Diagnostic) {
		if mode == "health" && d.Stage == "guidance" {
			require.Equal(t, "command_inference", d.Outcome)
		}
		if d.Stage == "repair" {
			outcome = d.Outcome
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "管理组件"})
			var hits retrieval.Result
			require.NoError(t, json.Unmarshal([]byte(raw), &hits))
			require.Len(t, hits.Evidence, 1)
			require.True(t, hits.Evidence[0].Readable)
			id = hits.Evidence[0].ID
			r := guide(id)
			r.AnswerItems[0].Text = "**版本 <= 3.2.1 使用旧管理组件。** 草稿标记"
			if mode == "health" {
				r.AnswerItems[0].Text = "**3.2.1 及以前使用旧管理组件。** 若管理页登录成功，管理面路由即在正常工作。草稿标记"
			}
			return r, nil
		}
		require.Nil(t, in.MCP)
		require.NotContains(t, in.Prompt, "草稿标记")
		var prompt struct {
			Hint string `json:"repair_hint"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
		hint = prompt.Hint
		switch mode {
		case "runtime":
			return codex.Result{}, codex.ErrTurn
		case "timeout":
			return codex.Result{}, context.DeadlineExceeded
		case "canceled":
			return codex.Result{}, context.Canceled
		case "decode", "plan", "wiring", "configured", "exposure", "access", "publish":
			return codex.Result{}, codex.ErrResult
		case "shape":
			return ask("purpose", "请说明目的。"), nil
		case "citation":
			require.Contains(t, in.Prompt, `"last_delivered_reply"`)
			return guide("invented"), nil
		}
		r := guide("ev_1")
		r.AnswerItems[0].Text = "**3.2.1 及以前使用旧管理组件。** 先核对部署清单。"
		if mode == "impact" {
			r.AnswerItems[0].Text = "**业务访问成功只说明本次请求正常。** 请按旧管理组件只读核对部署清单。"
		}
		return r, nil
	})
	s := open(t, c)
	const question = "3.2.0 上执行 docker exec demo 查看路由，提示没有这个容器，安装异常吗？"
	for i, tc := range []struct{ mode, user, question, outcome, want string }{
		{"ok", "one", question, "accepted", "3.2.1 及以前使用旧管理组件"},
		{"port", "port", "执行 docker exec demo 查 54123 端口，提示没有容器。", "accepted", "旧管理组件"},
		{"impact", "port", "业务访问正常，只有这条命令报错。", "accepted", "旧管理组件"},
		{"health", "health", question, "accepted", "核对部署清单"},
		{"citation", "one", "刚才用命令行检查路由报错，找不到服务", "invalid_citations", "业务"},
		{"runtime", "two", question, "runtime_error", "业务"},
		{"timeout", "timeout", question, "timeout", "业务"},
		{"canceled", "canceled", question, "canceled", "业务"},
		{"decode", "three", "看过命令行，管理页面没有选项", "invalid_result", "当前所在页面"},
		{"shape", "four", "管理页面保存时提示没有权限", "invalid_result", "当前所在页面"},
		{"plan", "five", "准备第一次做双机热备，现在还没开始配置，组建时要怎么连线？", "invalid_result", "回退"},
		{"wiring", "six", "两台设备还没接线。进场前要留哪些接口和地址？", "invalid_result", "接口"},
		{"configured", "seven", "部署完成后，管理页面保存时报错", "invalid_result", "当前所在页面"},
		{"exposure", "eight", "网关管理端页面能否作为反向代理资源发布出去？", "invalid_result", "访问来源"},
		{"access", "nine", "临时维护本机管理台，用 UKey 登录，应该用什么接入方式？", "invalid_result", "管理通道"},
		{"publish", "ten", "管理台上发布资源时保存失败", "invalid_result", "当前所在页面"},
	} {
		mode, hint, outcome = tc.mode, "", ""
		receive(t, s, message(mode, tc.user, tc.question, int64(100+i)))
		process(t, s)
		d := deliver(t, s, "sent")
		if mode == "health" {
			require.Contains(t, hint, "登录成功")
			require.NotContains(t, d.Text, "路由即在正常工作")
		} else {
			require.Contains(t, hint, "及以前")
		}
		require.Equal(t, tc.outcome, outcome)
		require.Equal(t, mode == "ok" || mode == "port" || mode == "health" || mode == "impact", d.Composed)
		if mode == "impact" {
			require.Contains(t, hint, "本次请求")
			require.Contains(t, d.Text, "本次请求")
			require.NotContains(t, hint, "端口用途")
		}
		if mode == "port" {
			require.Contains(t, hint, "新旧组件")
			require.Contains(t, hint, "端口用途")
			require.Contains(t, hint, "请核对")
			require.Contains(t, hint, "可用")
			require.NotContains(t, hint, "省略端口号")
		}
		require.Contains(t, d.Text, tc.want)
		require.NotContains(t, d.Text, "草稿标记")
		require.NotContains(t, d.Text, "<=")
		if mode == "runtime" || mode == "citation" || mode == "plan" || mode == "wiring" {
			require.NotContains(t, d.Text, "页面")
			require.NotContains(t, d.Text, "旧管理组件")
		}
	}
}

func TestPublishedGuidanceCommandImpactRepairsOnlyOnce(t *testing.T) {
	const original = "执行 docker exec demo 查管理路由，提示没有容器。"
	const feedback = "业务访问正常，只有这条命令报错。"
	const verdict = "**这条命令报错符合预期，不是故障。** 请查看诊断日志。"
	const limited = "**仅本次请求成功，不能据此判断其他路由。** 请只读核对目标路由和诊断日志。"
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var repair string
	var attempts int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			attempts++
			require.Nil(t, in.MCP)
			require.Contains(t, in.Prompt, "本次请求")
			require.Contains(t, in.Prompt, "目标路由")
			require.NotContains(t, in.Prompt, verdict)
			r := guide("ev_1")
			r.AnswerItems[0].Text = repair
			return r, nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请核对诊断日志。** 业务访问是否正常？"
		if strings.Contains(in.Prompt, feedback) {
			r.AnswerItems[0].Text = verdict
		}
		return r, nil
	})
	s := open(t, c)
	for i, reply := range []string{limited, verdict} {
		user := strconv.Itoa(i)
		attempts, repair = 0, reply
		receive(t, s, message(user+"first", user, original, 900))
		process(t, s)
		require.True(t, deliver(t, s, "sent").Composed)
		receive(t, s, message(user+"next", user, feedback, 1100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Equal(t, 1, attempts)
		require.Equal(t, reply == limited, d.Composed)
		require.NotContains(t, d.Text, "不是故障")
		require.Contains(t, d.Text, "本次请求")
		require.Contains(t, d.Text, "只读")
		if d.Composed {
			require.Contains(t, d.Text, limited)
		}
	}
}

func TestPublishedGuidanceRecomposesSplitStepsOnce(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	var id string
	repairs := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			id = lookup(t, in).ID
			r := guide(id)
			r.AnswerItems[0].Text = "**分段草稿一。**"
			r.AnswerItems = append(r.AnswerItems, codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{id}, Text: "**分段草稿二。**"})
			return r, nil
		}
		repairs++
		require.Nil(t, in.MCP)
		require.NotContains(t, in.Prompt, "分段草稿")
		require.NotContains(t, in.Prompt, id)
		require.Equal(t, 1, strings.Count(in.Prompt, `"evidence_id"`))
		r := guide("ev_1")
		r.AnswerItems[0].Text = "**在系统诊断页导出诊断日志。**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("split", "one", "怎么导出诊断日志？", 100))
	process(t, s)
	result := deliver(t, s, "sent")
	require.Equal(t, 1, repairs)
	require.True(t, result.Composed)
	require.NotContains(t, result.Text, "分段草稿")
}

func TestPublishedGuidanceRepairKeepsOnlyUsedRecoveryEvidence(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	var draft, revised []string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage {
		case "guidance":
			draft = d.Sources
		case "repair":
			revised = d.Sources
		}
	}
	all := retrieval.Scope{All: true}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{
			{ID: "A", Title: "日志说明", Content: "请在系统诊断页导出诊断日志。", Approved: true, Revision: "1", Scope: all},
			{ID: "B", Title: "配置验证", Content: "恢复记录的原值，保存并发布到测试节点。复测同一请求。", Approved: true, Revision: "1", Scope: all},
		}}}}})
	require.NoError(t, err)
	var recoveryID string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.Nil(t, in.MCP)
			require.NotContains(t, in.Prompt, "清空配置")
			var prompt struct {
				Hint string `json:"repair_hint"`
			}
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
			require.Contains(t, prompt.Hint, "原值")
			require.Contains(t, prompt.Hint, "只从 ev_1、ev_2 中按原顺序选择")
			require.NotContains(t, in.Prompt, recoveryID)
			require.Contains(t, in.Prompt, `"evidence_id":"ev_2"`)
			r := guide("ev_2")
			r.AnswerItems[0].Text = "**测试没有改善原故障。** 恢复记录的原值，保存并发布到测试节点。复测同一请求。"
			return r, nil
		}
		r := guide(lookup(t, in).ID)
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "测试节点"})
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.Len(t, hits.Evidence, 1)
		recoveryID = hits.Evidence[0].ID
		r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, recoveryID)
		r.AnswerItems[0].Text = "**请导出诊断日志。** 清空配置后再复测同一请求。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("test", "one", "测试节点已加载临时值，原故障不变，其他业务正常，原值已记录。接下来怎么做？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.True(t, d.Composed)
	require.Contains(t, d.Text, "恢复记录的原值")
	require.Contains(t, d.Text, "〔nsag · 配置验证〕")
	require.NotContains(t, d.Text, "日志说明")
	require.Len(t, draft, 2)
	require.Equal(t, draft[1:], revised)
	require.NotContains(t, revised, recoveryID)
}

func TestComposedGuidanceCannotMixReleaseRoles(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	c.Products = pair(t)
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		r := guide(lookup(t, in).ID)
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "诊断日志", "version_role": "target"})
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &hits), raw)
		require.Len(t, hits.Evidence, 1)
		require.NotEqual(t, r.AnswerItems[0].EvidenceIDs[0], hits.Evidence[0].ID)
		r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, hits.Evidence[0].ID)
		r.AnswerItems[0].Text = "**两个版本都在系统诊断页导出诊断日志。**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("both", "one", "NSAG 7.0.28 目标 7.0.29.2，怎么导出诊断日志？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.False(t, d.Composed)
	require.NotContains(t, d.Text, "两个版本")
}

func TestPublishedImagesFollowCheckedGitAnswer(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	now := time.UnixMilli(1000)
	c.Clock = func() time.Time { return now }
	all := retrieval.Scope{All: true}
	const logs = "请在系统诊断页导出诊断日志。"
	const recoverStep = "恢复记录的原值，保存并发布到测试节点。复测同一请求。"
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{
			{ID: "A", Title: "日志说明", Content: logs, Original: logs, DocumentID: "logs", GitPath: "logs.md", Approved: true, Revision: "1", Scope: all},
			{ID: "B", Title: "配置验证", Content: recoverStep, Original: recoverStep, DocumentID: "check", GitPath: "check.md", Approved: true, Revision: "1", Scope: all},
		}}}}})
	require.NoError(t, err)
	c.ReplyImages = []a.PublishedImage{
		{ID: "log-image", ProductID: "nsag", SourceRef: "manual/A", Revision: "1", Data: pngData(t, 3), Expires: now.Add(time.Minute)},
		{ID: "check-image", ProductID: "nsag", SourceRef: "manual/B", Revision: "1", Data: pngData(t, 4), Expires: now.Add(time.Minute)},
	}
	var mode string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.NotContains(t, in.Prompt, "再发一次")
		if strings.Contains(in.Prompt, "仍然失败") {
			require.Contains(t, in.Prompt, "last_delivered_reply")
			require.Contains(t, in.Prompt, logs)
			require.NotContains(t, in.Prompt, "log-image")
			return ask("affected_object", "请提供本次导出的具体报错。"), nil
		}
		if in.Repair {
			if mode == "failed" {
				return guide("ev_3"), nil
			}
			r := guide("ev_2")
			r.AnswerItems[0].Text = "**测试没有改善原故障。** " + recoverStep
			return r, nil
		}
		find := func(query string) (string, string) {
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": query})
			var hits struct {
				retrieval.Result
				Images map[string][]string `json:"images_by_evidence"`
			}
			require.NoError(t, json.Unmarshal([]byte(raw), &hits))
			require.Len(t, hits.Evidence, 1)
			e := hits.Evidence[0]
			require.True(t, e.Readable)
			require.Len(t, hits.Images[e.ID], 1)
			return e.ID, hits.Images[e.ID][0]
		}
		logID, logImage := find("诊断日志")
		r := guide(logID)
		r.AnswerItems[0].Text = "**" + logs + "**"
		r.Images = []string{logImage}
		if mode != "" {
			id, checkImage := find("测试节点")
			if mode == "uncited" {
				r.Images = []string{checkImage}
				return r, nil
			}
			r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, id)
			r.AnswerItems[0].Text = "**请导出诊断日志。** 清空配置后再复测同一请求。"
			if mode == "both" {
				r.Images = append(r.Images, checkImage)
			}
		}
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("logs", "one", "如何导出诊断日志？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, "**"+logs+"**〔nsag · 日志说明〕", d.Text)
	require.True(t, d.Composed)
	require.Equal(t, [][]byte{pngData(t, 3)}, d.Images)
	receive(t, s, message("again", "one", "再发一次", 1001))
	process(t, s)
	again := deliver(t, s, "sent")
	require.Equal(t, d.Text, again.Text)
	require.Equal(t, d.Images, again.Images)
	receive(t, s, message("logs-two", "two", "如何导出诊断日志？", 100))
	process(t, s)
	deliver(t, s, "sent")
	receive(t, s, message("follow", "two", "按你刚才说的步骤处理后，仍然失败。", 1001))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "具体报错")
	for _, name := range []string{"both", "omitted", "failed"} {
		t.Run(name, func(t *testing.T) {
			mode = name
			receive(t, s, message(name, name, "测试节点已加载临时值，原故障不变，其他业务正常，原值已记录。接下来怎么做？", 101))
			process(t, s)
			d := deliver(t, s, "sent")
			require.NotContains(t, d.Text, "清空配置")
			if mode == "failed" {
				require.False(t, d.Composed)
				require.NotEmpty(t, d.Text)
			} else {
				require.True(t, d.Composed)
				require.Contains(t, d.Text, recoverStep+"〔nsag · 配置验证〕")
			}
			if mode == "both" {
				require.Equal(t, [][]byte{pngData(t, 4)}, d.Images)
			} else {
				require.Empty(t, d.Images)
			}
			if mode == "both" || mode == "omitted" {
				receive(t, s, message(name+"-again", name, "再发一次", 1001))
				process(t, s)
				again := deliver(t, s, "sent")
				require.Equal(t, d.Text, again.Text)
				require.Equal(t, d.Images, again.Images)
			}
		})
	}
	// Returning a second image from search does not authorize using it
	// alongside an unrelated citation, even on an otherwise valid draft.
	mode = "uncited"
	receive(t, s, message(mode, mode, "如何导出诊断日志？", 102))
	_, err = s.Process(t.Context())
	require.ErrorIs(t, err, a.ErrUnverified)
	require.Empty(t, deliver(t, s, "sent").Images)
	now = now.Add(2 * time.Minute)
	receive(t, s, message("expired", "one", "再发一次", now.UnixMilli()+1))
	process(t, s)
	expired := deliver(t, s, "sent")
	require.Empty(t, expired.Images)
	require.NotContains(t, expired.Text, logs)
	require.Contains(t, expired.Text, "失效")
}
