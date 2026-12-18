package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/clientkb"
	"github.com/Tencent/WeKnora/internal/aftersales/clientsource"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

type testClientKB struct{}

func (testClientKB) Search(context.Context, string, string, int) ([]clientkb.Hit, error) {
	return []clientkb.Hit{{ID: "manual", Product: "sslclient", Kind: "support", Answerable: true}, {ID: "hint", Product: "sslclient", Kind: "history"}}, nil
}
func (s testClientKB) Read(ctx context.Context, product, id string, start int) (clientkb.Page, error) {
	hits, _ := s.Search(ctx, product, "", 2)
	h := hits[0]
	if id == "hint" {
		h = hits[1]
	}
	h.Title = "客户端现场检查"
	return clientkb.Page{Hit: h, Text: "先检查客户端的实际连接状态。"}, nil
}

func scopedClient(t *testing.T) a.Config {
	c := setup(t)
	c.ComposeGuidance = true
	c.ClientKnowledge = testClientKB{}
	c.Products = pair(t)
	scope := catalog.Scope{Include: []string{"7.0.29.2"}}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: scope}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{
		KBID: "kb", Scope: scope, GitReferences: map[string]string{"AGENTS.md": "指南"},
		Items: []retrieval.Item{{ID: "chunk", DocumentID: "doc", Approved: true, Revision: "1", Title: "检测", Content: "查证。", Scope: scope, GitPath: "00_产品事实/检测.md", Original: "查证。"}},
	}}}})
	require.NoError(t, err)
	return c
}

func TestClientGuidanceRequiresScopedRead(t *testing.T) {
	c := scopedClient(t)
	allowed := true
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		read := func(client, id string) string {
			return toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": client, "id": id})
		}
		require.Equal(t, "error", read("sslclient", "manual"))
		search := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": "连接"})
		if !allowed {
			require.Equal(t, "error", search)
			return ask("version", "请确认版本。"), nil
		}
		require.Contains(t, search, "manual")
		require.NotContains(t, search, "evidence_id")
		require.Equal(t, "error", read("oneconnect", "manual"))
		require.NotContains(t, read("sslclient", "hint"), "evidence_id")
		var doc struct {
			ID string `json:"evidence_id"`
		}
		require.NoError(t, json.Unmarshal([]byte(read("sslclient", "manual")), &doc))
		require.NotEmpty(t, doc.ID)
		r := guide(doc.ID)
		r.AnswerItems[0].Text = "**先检查客户端的实际连接状态。**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("first", "one", "NSAG 7.0.29.2 SSLClient 如何检查连接？", 100))
	process(t, s)
	answer := deliver(t, s, "sent")
	require.True(t, answer.Composed)
	require.Contains(t, answer.Text, "客户端现场检查")
	allowed = false
	receive(t, s, message("second", "two", "NSAG 7.0.28.2 SSLClient 如何检查连接？", 200))
	process(t, s)
	deliver(t, s, "sent")
}

func TestSourceSnapshotsNeverSubstituteForARelease(t *testing.T) {
	c := scopedClient(t)
	c.ClientCoverage = func(name string) (clientsource.Coverage, error) {
		return clientsource.Coverage{Available: []string{"PMEngine"}, PrimaryMissing: true}, nil
	}
	c.ClientSource = func(ctx context.Context, name, term string) ([]clientsource.Hit, error) {
		require.Equal(t, "sslclient", name)
		require.Equal(t, "ERR_SSL_RUN", term)
		return []clientsource.Hit{{Repo: "PMEngine", File: "helper.cpp", Line: 9, Commit: "abc123def456"}}, nil
	}
	c.ModuleSource = func(ctx context.Context, module, term string) ([]clientsource.Hit, error) {
		t.Fatal("versioned request should not reach auxiliary gateway sources")
		return nil, nil
	}
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		query := func(name, term string) string {
			return toolResult(t, in, "query_client_source", map[string]any{"product_id": "nsag", "client": name, "query": term})
		}
		require.Equal(t, "error", query("oneconnect", "ERR_SSL_RUN"))
		require.Equal(t, "error", query("sslclient", "GENERATED_TERM"))
		require.Equal(t, "error", toolResult(t, in, "query_module_source", map[string]any{"product_id": "nsag", "module": "vpn", "query": "ERR_SSL_RUN"}))
		var result struct {
			Evidence []struct {
				ID string `json:"evidence_id"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(query("sslclient", "ERR_SSL_RUN")), &result))
		require.Len(t, result.Evidence, 1)
		return guide(result.Evidence[0].ID), nil
	})
	s := open(t, c)
	receive(t, s, message("source", "one", "NSAG 7.0.29.2 VPN，帮忙在 SSLClient 源码定位 ERR_SSL_RUN", 100))
	process(t, s)
	text := deliver(t, s, "sent").Text
	require.Contains(t, text, "helper.cpp")
	require.Contains(t, text, "缺少主仓")
	require.Contains(t, text, "未关联发布版")
	require.NotContains(t, text, "7.0.29.2")
}
