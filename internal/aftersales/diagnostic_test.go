package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticsNeverIncludeInputOrDraft(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	var mu sync.Mutex
	var events []a.Diagnostic
	c.Observe = func(d a.Diagnostic) { mu.Lock(); defer mu.Unlock(); events = append(events, d) }
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.Contains(t, in.Prompt, "目标链路")
			require.NotContains(t, in.Prompt, "私有草稿")
			return codex.Result{}, codex.ErrResult
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**查看诊断日志。** 私有草稿先核对心跳 IP 的选路。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("test", "one", "后端服务器无法 ping 通，诊断日志怎么看？访客编号 secret-765。", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.NotContains(t, d.Text, "心跳")
	mu.Lock()
	defer mu.Unlock()
	raw, err := json.Marshal(events)
	require.NoError(t, err)
	for _, k := range []string{"retrieval", "target_mismatch", "repair_failed", "delivery", "sent"} {
		require.Contains(t, string(raw), k)
	}
	for _, k := range []string{"secret-765", "访客", "心跳", "私有草稿", "系统诊断页"} {
		require.NotContains(t, string(raw), k)
	}
}

func TestProbeDiagnosticsSeparatePrefetchFromMCP(t *testing.T) {
	c := probePublication(t)
	var mu sync.Mutex
	var events []a.Diagnostic
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "retrieval" || d.Stage == "read_document" {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, d)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		search := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "网络配置全量"})
		require.Contains(t, search, "network")
		read := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": "network"})
		require.Contains(t, read, "独立配置")
		return ask("purpose", "请提供实际检测结果。"), nil
	})
	s := open(t, c)
	receive(t, s, message("paired", "one", "两台NSAG网关由7.0.29.1升级至7.0.29.2版本后，对后端同一个资源进行网络检测时发现，主机无法ping通，但是备机可ping通", 100))
	process(t, s)
	mu.Lock()
	raw, err := json.Marshal(events)
	mu.Unlock()
	require.NoError(t, err)
	var trace []struct{ Origin, Stage string }
	require.NoError(t, json.Unmarshal(raw, &trace))
	var order []string
	for _, event := range trace {
		order = append(order, event.Origin+"/"+event.Stage)
	}
	require.Equal(t, []string{"host/retrieval", "host/read_document", "mcp/retrieval", "mcp/read_document"}, order)
}

func TestSDKFailureDiagnostic(t *testing.T) {
	c := setup(t)
	var outcome string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "execute" {
			outcome = d.Outcome
		}
	}
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		return codex.Result{}, codex.ErrTurn
	})
	s := open(t, c)
	receive(t, s, message("failed", "one", "无法登录", 100))
	_, err := s.Process(context.Background())
	require.ErrorIs(t, err, codex.ErrTurn)
	require.Equal(t, "sdk_turn_failed", outcome)
}

func TestModelFailureReplyDoesNotGuessQuota(t *testing.T) {
	for _, tc := range []struct {
		cause         error
		execute, want string
	}{
		{codex.ErrProviderUsageLimit, "provider_usage_limit", "模型服务用量已达上限"},
		{codex.ErrProviderUnavailable, "provider_unavailable", "模型服务暂时不可用"},
	} {
		c := setup(t)
		var events []string
		c.Observe = func(d a.Diagnostic) { events = append(events, d.Stage+"/"+d.Outcome) }
		c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
			return codex.Result{}, tc.cause
		})
		s := open(t, c)
		receive(t, s, message("failed", "one", "无法登录", 100))
		_, err := s.Process(t.Context())
		require.ErrorIs(t, err, codex.ErrTurn)
		reply := deliver(t, s, "sent")
		require.Contains(t, reply.Text, tc.want)
		require.Equal(t, tc.cause == codex.ErrProviderUsageLimit, strings.Contains(reply.Text, "上限"))
		require.Empty(t, reply.AtUserIDs)
		require.Contains(t, events, "execute/"+tc.execute)
		require.Contains(t, events, "failure_reply/provider")
	}
}

func verificationLog(c *a.Config) func() []string {
	var reasons []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "verification" {
			reasons = append(reasons, d.Outcome)
		}
	}
	return func() []string { return reasons }
}

func TestVerificationDiagnosticsDoNotExposeRejectedValues(t *testing.T) {
	c := setup(t)
	var result codex.Result
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) { return result, nil })
	var events []a.Diagnostic
	c.Observe = func(d a.Diagnostic) { events = append(events, d) }
	s := open(t, c)
	const secret = "private-value"
	const unknown = "fd95cc51-20de-44fa-b198-c39321ce09ea"
	fact := ask("purpose", secret)
	fact.AnswerItems[0] = codex.AnswerItem{Kind: "fact", VerificationRef: secret, Outcome: "verified", Result: secret}
	duplicate := ask("version", secret)
	duplicate.AnswerItems = append(duplicate.AnswerItems, duplicate.AnswerItems[0])
	options := ask("version", secret)
	options.AnswerItems[0].Options = []codex.Option{{Label: secret}, {Label: secret}}
	image := ask("purpose", secret)
	image.Images = []string{secret}
	tooMany := image
	tooMany.Images = []string{"a", "b", "c", "d", secret}
	for i, tc := range []struct {
		reason string
		answer codex.Result
	}{
		{"unknown_evidence", guide(unknown)},
		{"unknown_evidence", guide("ev_ABCDEFGHIJKLMNOP")},
		{"unknown_evidence", guide("ev_001122334455667")},
		{"evidence_format", guide("ev_1122334455667")},
		{"evidence_format", guide("ev_" + secret)},
		{"evidence_format", guide("〔" + secret + "〕")},
		{"unknown_fact", fact},
		{"clarification_citation", ask("version", "请确认〔"+secret+"〕")},
		{"duplicate_clarification", duplicate},
		{"clarification_options", options},
		{"unapproved_image", image},
		{"image_limit", tooMany},
	} {
		result, events = tc.answer, nil
		id := strconv.Itoa(i)
		receive(t, s, message(id, id, "用户输入"+secret, 100))
		_, err := s.Process(t.Context())
		require.ErrorIs(t, err, a.ErrUnverified, tc.reason)
		require.Len(t, events, 3, tc.reason)
		require.Equal(t, "verification", events[0].Stage)
		require.Equal(t, tc.reason, events[0].Outcome)
		require.NotEmpty(t, events[0].Turn)
		require.Equal(t, events[0].Turn, events[1].Turn)
		require.Equal(t, "failure_reply", events[1].Stage)
		require.Equal(t, "retry", events[1].Outcome)
		require.Equal(t, events[0].Turn, events[2].Turn)
		require.Equal(t, "execute", events[2].Stage)
		require.Equal(t, "unverified_output", events[2].Outcome)
		raw, err := json.Marshal(events)
		require.NoError(t, err)
		for _, value := range []string{secret, unknown, "用户输入", "任意生成"} {
			require.NotContains(t, string(raw), value)
		}
		require.Equal(t, "本轮未能完成排查，请稍后重试。", deliver(t, s, "sent").Text)
	}
}

func diagnosticDocument(t *testing.T) *retrieval.Engine {
	t.Helper()
	all := retrieval.Scope{All: true}
	engine, err := retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{{
			ID: "chunk", DocumentID: "private-doc", GitPath: "docs/check.md", Title: "诊断日志",
			Content: "请核对诊断日志。", Original: "请核对诊断日志。", Scope: all, Approved: true, Revision: "1",
		}}}}}})
	require.NoError(t, err)
	return engine
}

func TestVerificationRejectsDocumentIDInsteadOfEvidence(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = diagnosticDocument(t)
	rejections := verificationLog(&c)
	var variant, oldID string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		hit := lookup(t, in)
		require.NotEmpty(t, hit.DocumentID)
		require.NotEqual(t, hit.DocumentID, hit.ID)
		switch variant {
		case "prefixed-doc":
			return guide("ev_" + hit.DocumentID), nil
		case "old-passage":
			require.NotEmpty(t, oldID)
			return guide(oldID), nil
		case "unprefixed-passage":
			return guide(strings.TrimPrefix(hit.ID, "ev_")), nil
		case "repair-only":
			return guide("ev_1"), nil
		}
		oldID = hit.ID
		return guide(hit.DocumentID), nil
	})
	s := open(t, c)
	for _, variant = range []string{"doc", "prefixed-doc", "old-passage", "unprefixed-passage", "repair-only"} {
		receive(t, s, message(variant, variant, "后端检测超时，请核对诊断日志。", 100))
		_, err := s.Process(t.Context())
		require.ErrorIs(t, err, a.ErrUnverified, variant)
		require.Equal(t, "本轮未能完成排查，请稍后重试。", deliver(t, s, "sent").Text)
	}
	require.Equal(t, []string{"document_as_evidence", "evidence_format", "unknown_evidence", "evidence_format", "evidence_format"}, rejections())
}

func TestProbeCannotRecommendPatchEvenDuringRepair(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	var id string
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			id = lookup(t, in).ID
		} else {
			require.Contains(t, in.Prompt, "只读核对")
			require.Nil(t, in.MCP)
			id = "ev_1"
		}
		r := guide(id)
		r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。** 接着在两台设备上逐台串行安装。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("probe", "one", "升级后探测后端超时，诊断日志怎么看？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.NotContains(t, d.Text, "安装")
	require.False(t, d.Composed)
}

func TestProbeRepairRejectsUnprovenPathAndNodeChanges(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = diagnosticDocument(t)
	var stages []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "guidance" || d.Stage == "repair" {
			stages = append(stages, d.Outcome)
		}
	}
	var id string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			id = lookup(t, in).ID
			r := guide(id)
			r.AnswerItems[0].Text = "**请核对诊断日志。** 主备结果不同只说明两台本机的出网路径不一致。"
			return r, nil
		}
		require.Nil(t, in.MCP)
		require.Contains(t, in.Prompt, "路径")
		r := guide("ev_1")
		r.AnswerItems[0].Text = "**请核对诊断日志。** 须在从节点单独修改。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("probe", "one", "主备探测后端结果不同，诊断日志如何核对？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, []string{"probe_inference", "probe_change", "fallback"}, stages)
	require.False(t, d.Composed)
	require.Contains(t, d.Text, "同一时段")
	require.NotContains(t, d.Text, "路径不一致")
	require.NotContains(t, d.Text, "单独修改")
	require.NotContains(t, d.Text, "诊断日志")
}

func TestProbeFallbackCollectsOnlyRelevantEvidence(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = diagnosticDocument(t)
	var id string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			id = lookup(t, in).ID
			r := guide(id)
			r.AnswerItems[0].Text = "**请核对诊断日志。** 建议切换主备。"
			return r, nil
		}
		r := guide("ev_1")
		r.AnswerItems[0].Text = "**请核对诊断日志。** 已知缺陷已修复。"
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, question string
		want, avoid    []string
	}{
		{"endpoint", "升级后两台探测上游服务时一台超时", []string{"后端", "源 IP", "出接口", "路由", "邻居", "下一跳", "VPN", "升级包", "补丁号"}, []string{"心跳"}},
		{"peer", "心跳口间歇丢包，后端检测正常。", []string{"心跳", "角色", "双向", "源地址", "丢包", "告警"}, []string{"后端", "VPN", "升级包", "补丁号"}},
		{"planned", "两台网关心跳超时，计划升级后再排查", []string{"心跳", "角色"}, []string{"升级包", "补丁号"}},
		{"changed", "升到 2.0.1 后心跳地址不通", []string{"心跳", "升级包", "补丁号"}, []string{"后端"}},
	} {
		receive(t, s, message(tc.name, tc.name, tc.question, 100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.False(t, d.Composed)
		for _, word := range tc.want {
			require.Contains(t, d.Text, word, tc.question)
		}
		for _, word := range append(tc.avoid, "已修复", "建议切换", "诊断日志") {
			require.NotContains(t, d.Text, word, tc.question)
		}
	}
}
