package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedDocumentAndLinkedEvidenceInOneTurn(t *testing.T) {
	c := setup(t)
	var read [][]string
	var cited []string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage {
		case "read_document":
			if d.Outcome == "ok" {
				read = append(read, d.Sources)
			}
		case "guidance":
			if d.Outcome == "accepted" {
				cited = d.Sources
			}
		}
	}
	c.ComposeGuidance = true
	c.Products = pair(t)
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	doc := func(id, doc, path, content string) retrieval.Item {
		return retrieval.Item{ID: id, DocumentID: doc, Title: doc + ".md", Content: content, GitPath: path, Original: content, Scope: all, Approved: true, Revision: "r"}
	}
	menu := doc("first", "console", "Console/menu.md", "进入自定义 Host 字段。\n")
	publish := doc("second", "console", "Console/menu.md", "自定义 Host 字段保存后核对目标节点是否接收。见[运行侧](../TRP/check%20host.md#result)、[不适用](../TRP/old.md)、[外部](https://example.test/x.md)、[跨库](../TRP/cross.md)。")
	linked := doc("other", "trp", "TRP/check host.md", "复测原请求并核对实收 Host。")
	older := doc("old", "deprecated", "TRP/old.md", "旧版内部操作。")
	older.Scope = catalog.Scope{Include: []string{"7.1.0"}}
	extra := doc("extra", "secret", "TRP/cross.md", "别库资料。")
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: all, Items: []retrieval.Item{menu, publish, linked, older}}, {KBID: "kb2", Scope: all, Items: []retrieval.Item{extra}},
	}}})
	require.NoError(t, err)
	var oldRef string
	rejectDraft := false
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair && rejectDraft {
			return ask("purpose", "请提供使用场景。"), nil
		}
		require.False(t, in.Repair)
		get := func(id string) string {
			return toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": id})
		}
		if oldRef != "" {
			require.Equal(t, "error", get(oldRef))
			return ask("purpose", "请提供使用场景。"), nil
		}
		var hits retrieval.Result
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "自定义 Host 字段"})
		require.NoError(t, json.Unmarshal([]byte(raw), &hits), raw)
		require.NotEmpty(t, hits.Evidence)
		count := 0
		for _, hit := range hits.Evidence {
			require.Regexp(t, "^ev_[0-9]{15}$", hit.ID, "distinguish a citation from the document handle")
			if hit.DocumentID == "console" {
				count++
			}
		}
		require.Equal(t, 1, count, "search should return one navigation entry per readable Git document")
		oldRef = hits.Evidence[0].DocumentID
		type page struct {
			Passages []struct {
				ID   string `json:"evidence_id"`
				Text string `json:"text"`
			} `json:"passages"`
			Related []struct {
				ID    string `json:"document_id"`
				Title string
			} `json:"related_documents"`
		}
		var first, second page
		raw = get(oldRef)
		require.NoError(t, json.Unmarshal([]byte(raw), &first), raw)
		require.Len(t, first.Passages, 2)
		require.Regexp(t, "^ev_[0-9]{15}$", first.Passages[0].ID)
		var repeated page
		require.NoError(t, json.Unmarshal([]byte(get(oldRef)), &repeated))
		require.Equal(t, first.Passages, repeated.Passages)
		require.NotEqual(t, first.Passages[0].ID, first.Passages[1].ID)
		require.Equal(t, menu.Content, first.Passages[0].Text)
		require.Contains(t, first.Passages[1].Text, "核对目标节点是否接收")
		require.NotContains(t, raw, "https://")
		require.Len(t, first.Related, 1)
		require.Equal(t, "trp.md", first.Related[0].Title)
		raw = get(first.Related[0].ID)
		require.NoError(t, json.Unmarshal([]byte(raw), &second), raw)
		require.Len(t, second.Passages, 1)
		require.Equal(t, linked.Content, second.Passages[0].Text)
		r := guide(first.Passages[1].ID)
		if rejectDraft {
			r.AnswerItems[0].Text = "**核对目标节点是否接收。** https://example.test/x"
			return r, nil
		}
		r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, second.Passages[0].ID)
		r.AnswerItems[0].Text = "**核对目标节点是否接收。**\n\n复测原请求并核对实收 Host。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("first", "one", "NSAG 7.0.29.2 自定义 Host 配置如何验证？", 100))
	process(t, s)
	msg := deliver(t, s, "sent")
	require.True(t, msg.Composed)
	require.True(t, strings.HasSuffix(msg.Text, "〔nsag · console.md、trp.md〕"), msg.Text)
	require.Len(t, read, 3)
	require.Equal(t, []string{read[0][1], read[2][0]}, cited, "trace only the two cited passages, not every page read")
	for _, ref := range cited {
		require.Regexp(t, "^[0-9a-f]{16}$", ref)
	}
	receive(t, s, message("next", "other", "NSAG 7.0.29.2 后续", 200))
	process(t, s)
	deliver(t, s, "sent")
	oldRef, rejectDraft = "", true
	receive(t, s, message("third", "another", "NSAG 7.0.29.2 自定义 Host 字段在哪里？", 300))
	process(t, s)
	fallback := deliver(t, s, "sent")
	require.False(t, fallback.Composed)
	require.NotEmpty(t, fallback.Text)
	require.NotContains(t, fallback.Text, "https://")
	require.NotContains(t, fallback.Text, "../TRP")
}
