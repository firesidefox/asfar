package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestCommandPortLookupKeepsComponentAndOnlyBoundRow(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	doc := func(id, txt string) retrieval.Item {
		return retrieval.Item{ID: id, DocumentID: id, Title: id + ".md", Content: txt, GitPath: id + ".md", Original: txt, Scope: all, Approved: true, Revision: "r"}
	}
	component := doc("component", "controlplane 控制组件由版本决定。")
	mapping := doc("mapping", "| 本机端口 54123 | 管理接口 | 组件 | 服务 | 路由 | 说明 |")
	old := doc("old", mapping.Content)
	old.Scope = catalog.Scope{Include: []string{"7.1.0"}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: all, Items: []retrieval.Item{component, mapping, old, doc("incidental", "编号 54123。")}},
		{KBID: "unbound", Scope: all, Items: []retrieval.Item{doc("unbound", mapping.Content)}},
	}}})
	require.NoError(t, err)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		search := func() map[string]string {
			var hits retrieval.Result
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "controlplane"})
			require.NoError(t, json.Unmarshal([]byte(raw), &hits), raw)
			require.Equal(t, "7.0.29.2", hits.Version)
			ids := map[string]string{}
			for _, hit := range hits.Evidence {
				ids[hit.DocumentID] = hit.ID
			}
			return ids
		}
		ids := search()
		require.Contains(t, ids, "component")
		require.Contains(t, ids, "mapping", "include the requested port even when the model searched only for the component")
		require.Len(t, ids, 2)
		require.Equal(t, map[string]string{"component": ids["component"]}, search(), "only one supplemental lookup per turn")
		r := guide(ids["component"])
		r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, ids["mapping"])
		r.AnswerItems[0].Text = "**控制组件由版本决定。**\n\n核对管理接口的本机端口 54123。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("first", "one", "NSAG 7.0.29.2 执行 docker exec demo 和 54123 端口查路由，提示没有容器。", 100))
	process(t, s)
	reply := deliver(t, s, "sent")
	require.True(t, reply.Composed, reply.Text)
	require.Contains(t, reply.Text, "mapping.md")
}
