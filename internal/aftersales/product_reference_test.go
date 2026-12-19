package aftersales_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestSkillDocumentNeedsExplicitReadBeforeCitation(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance, c.Products = true, pair(t)
	const skill = ".agents/skills/nsag-check/SKILL.md"
	const original = "核对该节点实际使用的出接口。"
	scope := catalog.Scope{Include: []string{"7.0.29.2"}}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: scope}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{
		KBID: "kb", Scope: scope, GitReferences: map[string]string{skill: "[登录](../../../00_产品事实/认证与登录.md#核对)"},
		Items: []retrieval.Item{{ID: "p1", DocumentID: "auth", GitPath: "00_产品事实/认证与登录.md", GitPart: 1,
			Title: "认证与登录", Approved: true, Scope: scope, Revision: "a", Content: original, Original: "## 核对\n" + original}},
	}}}})
	require.NoError(t, err)
	checked := false
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		args := map[string]any{"product_id": "nsag", "document_id": "auth"}
		read := func() string { return toolResult(t, in, "read_document", args) }
		require.Equal(t, "error", read())
		search := toolResult(t, in, "search_product_references", map[string]any{"product_id": "nsag", "query": "登录"})
		require.NotContains(t, search, "related_documents")
		require.Equal(t, "error", read())
		res := toolResult(t, in, "read_product_reference", map[string]any{"product_id": "nsag", "path": skill})
		require.Contains(t, res, `"reference_only":true`)
		require.NotContains(t, res, "evidence_id")
		require.NotContains(t, res, original)
		var nav struct {
			Links []retrieval.RelatedDocument `json:"related_documents"`
		}
		require.NoError(t, json.Unmarshal([]byte(res), &nav))
		require.Equal(t, []retrieval.RelatedDocument{{DocumentID: "auth", Title: "认证与登录", Start: 1, Anchor: "核对"}}, nav.Links)
		args["start"] = nav.Links[0].Start
		args["product_id"] = "ca"
		require.Equal(t, "error", read())
		args["product_id"] = "nsag"
		body := read()
		require.Contains(t, body, original)
		require.Contains(t, body, `"evidence_id":"ev_`)
		checked = true
		return ask("purpose", "请提供实际检测结果。"), nil
	})
	s := open(t, c)
	receive(t, s, message("nav", "one", "NSAG 7.0.29.2 登录失败，应该从哪里核实？", 100))
	process(t, s)
	require.True(t, checked)
}

func TestProductReferencesAreScopedHintsOnly(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	const skillPath = ".agents/skills/nsag-diagnostic-next-action/SKILL.md"
	const refPath = ".agents/skills/nsag-diagnostic-next-action/references/log-evidence.md"
	var trace []a.Diagnostic
	c.Observe = func(d a.Diagnostic) {
		if strings.HasPrefix(d.Stage, "reference_") || strings.HasPrefix(d.Stage, "skill_") {
			trace = append(trace, d)
		}
	}
	c.Products = pair(t)
	c.Groups = map[string][]string{"room": {"nsag"}}
	scope := catalog.Scope{Include: []string{"7.0.29.2"}}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: scope}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{
		KBID: "kb", Scope: scope, GitReferences: map[string]string{
			"AGENTS.md": "按场景选择。", skillPath: "---\nname: nsag-diagnostic-next-action\ndescription: 依据现场反馈确定诊断方向。\n---\n区分管理面与业务路径。[取证](references/log-evidence.md)", "00_产品事实/产品模块/_MODULE_REGISTRY.toml": "查找模块 NETMAN", "10_现场支持/_素材/样本.md": "历史说法不作结论",
			refPath:       strings.Repeat("日志位置\n", 120) + "注意事项",
			"oversize.md": strings.Repeat("甲", 12000) + "\n可完整读取",
		}, Items: []retrieval.Item{{ID: "chunk", DocumentID: "doc", Approved: true, Revision: "1", Title: "检测", Content: "核对实际出接口和源地址。", Scope: scope, GitPath: "00_产品事实/检测.md", Original: "核对实际出接口和源地址。"}},
	}}}})
	require.NoError(t, err)
	allowed := true
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Handbook)
		require.False(t, in.Library)
		read := func(product, path string) string {
			return toolResult(t, in, "read_product_reference", map[string]any{"product_id": product, "path": path})
		}
		if !allowed {
			require.NotContains(t, in.Prompt, "按场景选择")
			require.NotContains(t, in.Prompt, "依据现场反馈")
			require.Equal(t, "error", read("nsag", skillPath))
			return ask("purpose", "请提供对象。"), nil
		}
		require.Contains(t, in.Prompt, "按场景选择")
		require.Contains(t, in.Prompt, "nsag-diagnostic-next-action")
		require.Contains(t, in.Prompt, `"description":"依据现场反馈确定诊断方向。"`)
		require.Contains(t, in.Prompt, `"path":"`+skillPath+`"`)
		require.NotContains(t, in.Prompt, "历史说法")
		require.NotContains(t, in.Prompt, "区分管理面")
		info := toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"})
		require.Contains(t, info, "依据现场反馈")
		require.Contains(t, info, skillPath)
		require.NotContains(t, info, "区分管理面")
		skill := read("nsag", "./"+skillPath)
		require.Contains(t, skill, "区分管理面")
		require.Contains(t, skill, "reference_only")
		require.NotContains(t, skill, "evidence_id")
		require.Contains(t, skill, `"related_references":["`+refPath+`"]`)
		first := read("nsag", refPath)
		require.Contains(t, first, `"next_start":121`)
		require.NotContains(t, first, "注意事项")
		page := func(start any) string {
			return toolResult(t, in, "read_product_reference", map[string]any{"product_id": "nsag", "path": refPath, "start": start})
		}
		last := page(121)
		require.Contains(t, last, "121 注意事项")
		require.NotContains(t, last, "next_start")
		require.NotContains(t, last, "evidence_id")
		for _, value := range []any{"121", 1.2, 0, -1, 100001} {
			require.Equal(t, "error", page(value))
		}
		require.Equal(t, "error", read("ca", "AGENTS.md"))
		require.Equal(t, "error", read("nsag", "../../AGENTS.md"))
		require.Equal(t, "error", read("nsag", ".agents/skills/nsag-unavailable/SKILL.md"))
		require.Equal(t, "error", read("nsag", "00_产品事实/检测.md"))
		hit := toolResult(t, in, "search_product_references", map[string]any{"product_id": "nsag", "query": "NETMAN"})
		require.Contains(t, hit, "_MODULE_REGISTRY.toml")
		require.NotContains(t, hit, "evidence_id")
		hit = toolResult(t, in, "search_product_references", map[string]any{"product_id": "nsag", "query": "注意事项"})
		var result struct {
			Text      string
			Locations []map[string]any
		}
		require.NoError(t, json.Unmarshal([]byte(hit), &result))
		require.Equal(t, refPath+":121: 注意事项", result.Text)
		require.Equal(t, []map[string]any{{"path": refPath, "start": float64(121)}}, result.Locations)
		require.Contains(t, hit, `"reference_only":true`)
		require.NotContains(t, hit, "evidence_id")
		args := result.Locations[0]
		args["product_id"] = "nsag"
		require.Equal(t, last, toolResult(t, in, "read_product_reference", args))
		args["product_id"] = "ca"
		require.Equal(t, "error", toolResult(t, in, "read_product_reference", args))
		for _, path := range []string{"", result.Text, refPath + "#private-note", "oversize.md"} {
			raw, status := callTool(t, in.MCP, in.MCP.Token, "read_product_reference", map[string]any{"product_id": "nsag", "path": path})
			require.Equal(t, 200, status)
			require.Contains(t, raw, `"isError":true`)
			require.Contains(t, raw, "locations")
			require.NotContains(t, raw, "private-note")
			require.NotContains(t, raw, refPath)
			if path == "oversize.md" {
				require.Contains(t, raw, "起始行过长")
			} else {
				require.Contains(t, raw, "start")
			}
		}
		require.Contains(t, toolResult(t, in, "read_product_reference", map[string]any{
			"product_id": "nsag", "path": "oversize.md", "start": 2,
		}), "2 可完整读取")
		require.Contains(t, read("nsag", "10_现场支持/_素材/样本.md"), "历史说法")
		// A common line in a skill guide must not hide the module fact table.
		search := func(product, path string) string {
			return toolResult(t, in, "search_product_references", map[string]any{
				"product_id": product, "query": "日志位置|netman", "path": path,
			})
		}
		hit = search("nsag", "")
		require.Contains(t, hit, `"reference_only":true`)
		require.NotContains(t, hit, "evidence_id")
		require.NoError(t, json.Unmarshal([]byte(hit), &result))
		require.Len(t, strings.Split(result.Text, "\n"), 20)
		require.Contains(t, result.Text, "NETMAN")
		require.Len(t, result.Locations, 2)
		table := result.Locations[1]
		table["product_id"] = "nsag"
		fact := toolResult(t, in, "read_product_reference", table)
		require.Contains(t, fact, "NETMAN")
		require.Contains(t, fact, `"reference_only":true`)
		require.NotContains(t, fact, "evidence_id")
		require.NotContains(t, search("nsag", ".agents/skills"), "NETMAN")
		require.Equal(t, "error", search("ca", ""))
		return ask("purpose", "请提供完整结果。"), nil
	})
	s := open(t, c)
	receive(t, s, message("first", "one", "NSAG 7.0.29.2 主备检测结果不同", 100))
	process(t, s)
	deliver(t, s, "sent")
	allowed = false
	require.NotEmpty(t, trace)
	require.Equal(t, "skill_catalog", trace[0].Stage)
	require.Equal(t, "available", trace[0].Outcome)
	require.Equal(t, "skill_catalog", trace[1].Stage)
	require.Equal(t, "skill_read", trace[2].Stage)
	require.Equal(t, "mcp", trace[2].Origin)
	require.Equal(t, "ok", trace[2].Outcome)
	require.Equal(t, []string{fmt.Sprintf("%x", sha256.Sum256([]byte(skillPath)))[:16]}, trace[2].Sources)
	require.Equal(t, "reference_read", trace[3].Stage)
	require.Equal(t, "partial", trace[3].Outcome)
	require.Equal(t, "ok", trace[4].Outcome)
	var failures int
	var pathFailures []string
	for _, d := range trace {
		if d.Stage == "reference_path" {
			require.Empty(t, d.Sources)
			pathFailures = append(pathFailures, d.Outcome)
		}
		if d.Stage == "skill_read" && d.Outcome == "invalid_path" {
			require.Empty(t, d.Sources)
			failures++
		}
	}
	require.Equal(t, 1, failures)
	require.Equal(t, []string{"invalid_format", "unavailable", "unavailable", "missing", "preview", "fragment", "line_too_long"}, pathFailures)
	raw, err := json.Marshal(trace)
	require.NoError(t, err)
	for _, private := range []string{"nsag-", "NETMAN", "取证", "AGENTS.md", "日志位置", "evidence", "private-note", "oversize.md", "注意事项"} {
		require.NotContains(t, string(raw), private)
	}
	trace = nil
	receive(t, s, message("second", "other", "NSAG 7.0.28.2 网络检测", 200))
	process(t, s)
	deliver(t, s, "sent")
	require.Len(t, trace, 1)
	require.Equal(t, "skill_read", trace[0].Stage)
	require.Equal(t, "mcp", trace[0].Origin)
	require.Equal(t, "unavailable", trace[0].Outcome)
	require.Empty(t, trace[0].Sources)
}
