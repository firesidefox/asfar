package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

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
	c.Timeout = time.Minute
	var malformed bool
	const replyText = "**控制组件由版本决定。**\n\n核对管理接口的本机端口 54123。"
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.True(t, malformed)
			require.Nil(t, in.MCP)
			var p struct {
				Hint   string `json:"repair_hint"`
				Manual []struct {
					ID   string `json:"evidence_id"`
					Text string `json:"passage"`
				}
			}
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
			require.Len(t, p.Manual, 2)
			var mappingID string
			for _, part := range p.Manual {
				if strings.Contains(part.Text, "本机端口") {
					mappingID = part.ID
				}
			}
			require.NotEmpty(t, mappingID)
			require.Contains(t, p.Hint, mappingID+" 中的端口 54123")
			r := guide(p.Manual[0].ID)
			r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, p.Manual[1].ID)
			r.AnswerItems[0].Text = replyText
			return r, nil
		}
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
		if malformed {
			return codex.Result{}, codex.ErrResult
		}
		r := guide(ids["component"])
		r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, ids["mapping"])
		r.AnswerItems[0].Text = replyText
		return r, nil
	})
	s := open(t, c)
	for _, name := range []string{"first", "malformed"} {
		malformed = name == "malformed"
		receive(t, s, message(name, name, "NSAG 7.0.29.2 执行 docker exec demo 和 54123 端口查控制组件路由，提示没有容器。", 100))
		process(t, s)
		reply := deliver(t, s, "sent")
		require.True(t, reply.Composed, reply.Text)
		require.Contains(t, reply.Text, "mapping.md")
	}
}
