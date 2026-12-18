package aftersales_test

import (
	"context"
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestProductReferencesAreScopedHintsOnly(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Products = pair(t)
	c.Groups = map[string][]string{"room": {"nsag"}}
	scope := catalog.Scope{Include: []string{"7.0.29.2"}}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: scope}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{
		KBID: "kb", Scope: scope, GitReferences: map[string]string{
			"AGENTS.md": "按场景选择。", ".agents/skills/nsag-diagnostic-next-action/SKILL.md": "区分管理面与业务路径。", "00_产品事实/产品模块/_MODULE_REGISTRY.toml": "查找模块 NETMAN", "10_现场支持/_素材/样本.md": "历史说法不作结论",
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
			require.Equal(t, "error", read("nsag", "AGENTS.md"))
			return ask("purpose", "请提供对象。"), nil
		}
		require.Contains(t, in.Prompt, "按场景选择")
		require.Contains(t, in.Prompt, "nsag-diagnostic-next-action")
		require.NotContains(t, in.Prompt, "历史说法")
		require.NotContains(t, in.Prompt, "区分管理面")
		skill := read("nsag", ".agents/skills/nsag-diagnostic-next-action/SKILL.md")
		require.Contains(t, skill, "区分管理面")
		require.Contains(t, skill, "reference_only")
		require.NotContains(t, skill, "evidence_id")
		require.Equal(t, "error", read("ca", "AGENTS.md"))
		require.Equal(t, "error", read("nsag", "../../AGENTS.md"))
		require.Equal(t, "error", read("nsag", "00_产品事实/检测.md"))
		hit := toolResult(t, in, "search_product_references", map[string]any{"product_id": "nsag", "query": "NETMAN"})
		require.Contains(t, hit, "_MODULE_REGISTRY.toml")
		require.NotContains(t, hit, "evidence_id")
		require.Contains(t, read("nsag", "10_现场支持/_素材/样本.md"), "历史说法")
		return ask("purpose", "请提供完整结果。"), nil
	})
	s := open(t, c)
	receive(t, s, message("first", "one", "NSAG 7.0.29.2 主备检测结果不同", 100))
	process(t, s)
	deliver(t, s, "sent")
	allowed = false
	receive(t, s, message("second", "other", "NSAG 7.0.28.2 网络检测", 200))
	process(t, s)
	deliver(t, s, "sent")
}
