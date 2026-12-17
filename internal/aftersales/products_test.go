package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/center"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/aftersales/source"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func toolResult(t *testing.T, in codex.Input, name string, args map[string]any) string {
	t.Helper()
	require.NotNil(t, in.MCP)
	raw, status := callTool(t, in.MCP, in.MCP.Token, name, args)
	require.Equal(t, 200, status)
	var rpc struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &rpc))
	require.Len(t, rpc.Result.Content, 1, raw)
	if rpc.Result.IsError {
		return "error"
	}
	return rpc.Result.Content[0].Text
}

func pair(t *testing.T) []catalog.Product {
	all := catalog.Scope{All: true}
	products := []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Compatibilities: []catalog.Compatibility{
		{RelatedProductID: "ca", Usage: "client_certificate_login", Scope: catalog.Scope{Series: []string{"7.x"}, Exclude: []string{"7.0.29.2"}}, RelatedScope: all, Result: "conditional", Conditions: []string{"必须信任根证书"}, Status: "published", EvidenceRef: "positive", VerifiedAt: "2026-02-01"},
		{RelatedProductID: "ca", Usage: "client_certificate_login", Scope: catalog.Scope{Include: []string{"7.0.29.2"}}, RelatedScope: all, Result: "unsupported", Status: "published", EvidenceRef: "negative", VerifiedAt: "2026-02-02"},
	}}, {Code: "CA", Name: "证书服务", Enabled: true}}
	for i := range products {
		require.NoError(t, catalog.Normalize(&products[i]))
	}
	return products
}
func TestMCPVerifiesBothRolesAndRefusesInventedVersion(t *testing.T) {
	c := setup(t)
	c.Knowledge = fixture(t)
	c.Products = pair(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var tamper bool
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		args := map[string]any{"product_id": "nsag", "related_product_id": "ca", "usage": "client_certificate_login"}
		result := codex.Result{ThreadID: "thread", Escalations: []json.RawMessage{}}
		for _, role := range []string{"target", "current"} {
			args["version_role"] = role
			var item codex.AnswerItem
			raw := toolResult(t, in, "query_compatibility", args)
			require.NoError(t, json.Unmarshal([]byte(raw), &item), raw)
			require.NotEmpty(t, item.VerificationRef)
			require.Equal(t, "verified", item.Outcome, raw)
			if role == "target" {
				require.Equal(t, "unsupported", item.Result)
			} else {
				require.Equal(t, "conditional", item.Result)
				if tamper {
					item.Conditions = nil
				}
			}
			item.Kind = "fact"
			result.AnswerItems = append(result.AnswerItems, item)
		}
		args["version"] = "7.0.29.2"
		require.Equal(t, "error", toolResult(t, in, "query_compatibility", args))
		return result, nil
	})
	s := open(t, c)
	q := "NSAG 7.0.28 目标 7.0.29.2，CA 5.1.0，登录兼容吗"
	receive(t, s, message("1", "alice", q, 900))
	process(t, s)
	msg := deliver(t, s, "sent")
	for _, s := range []string{"目标", "现场", "7.0.28", "7.0.29.2", "5.1.0", "必须信任根证书", "positive", "negative", "不兼容"} {
		require.Contains(t, msg.Text, s)
	}
	tamper = true
	receive(t, s, message("2", "alice", q, 1100))
	_, err := s.Process(context.Background())
	require.ErrorIs(t, err, a.ErrUnverified)
	require.False(t, strings.Contains(deliver(t, s, "sent").Text, "positive"))
}

func TestAgentModelSwitchFencesQueuedAnswerAndUsesNewRuntime(t *testing.T) {
	c := setup(t)
	c.ProductDB = c.DB
	model := "first"
	c.ResolveRuntime = func(context.Context) (a.Runtime, string, error) {
		current := model
		return runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			require.Empty(t, in.ThreadID)
			return ask("product", "请确认产品 "+current), nil
		}), current, nil
	}
	s := open(t, c)
	receive(t, s, message("m1", "alice", "导出失败", 100))
	process(t, s)
	model = "second"
	require.Empty(t, deliver(t, s, "sent").Text)
	receive(t, s, message("m2", "alice", "导出失败", 200))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "second")
}

func TestProductCenterWithdrawalStopsQueuedAnswer(t *testing.T) {
	c := setup(t)
	c.ProductDB = c.DB
	r := gin.New()
	center.Register(r.Group("/products"), c.DB)
	save := func(path string, p catalog.Product) catalog.Product {
		b, err := json.Marshal(p)
		require.NoError(t, err)
		method := "POST"
		if path != "" {
			method = "PUT"
		}
		req := httptest.NewRequest(method, "/products"+path, bytes.NewReader(b))
		req = req.WithContext(context.WithValue(req.Context(), types.TenantIDContextKey, uint64(1)))
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		require.Equal(t, 200, res.Code, res.Body.String())
		var data struct{ Data catalog.Product }
		require.NoError(t, json.Unmarshal(res.Body.Bytes(), &data))
		return data.Data
	}
	products := pair(t)
	for i := range products[0].Compatibilities {
		products[0].Compatibilities[i].ID = ""
	}
	save("", products[1])
	nsag := save("", products[0])
	outcome := "verified"
	withdrawDuringCall := false
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		if withdrawDuringCall {
			nsag.Enabled = false
			save("/nsag", nsag)
			require.Equal(t, "error", toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"}))
			return ask("product", "什么产品？"), nil
		}
		args := map[string]any{"product_id": "nsag", "related_product_id": "ca", "usage": "client_certificate_login"}
		var item codex.AnswerItem
		raw := toolResult(t, in, "query_compatibility", args)
		require.NoError(t, json.Unmarshal([]byte(raw), &item), raw)
		require.Equal(t, outcome, item.Outcome)
		item.Kind = "fact"
		return codex.Result{ThreadID: "thread", AnswerItems: []codex.AnswerItem{item}, Escalations: []json.RawMessage{}}, nil
	})
	s := open(t, c)
	m := message("first", "alice", "NSAG 7.0.28 和 CA 5.1.0 证书登录可以吗", 100)
	receive(t, s, m)
	process(t, s)
	nsag.Compatibilities[0].Status = "withdrawn"
	nsag = save("/nsag", nsag)
	require.Empty(t, deliver(t, s, "sent").Text)
	require.Equal(t, "blocked", receive(t, s, m).Status)
	outcome = "unresolved"
	receive(t, s, message("next", "alice", m.Text, 200))
	process(t, s)
	require.NotContains(t, deliver(t, s, "sent").Text, "必须信任根证书")
	withdrawDuringCall = true
	receive(t, s, message("stale", "alice", m.Text, 300))
	_, err := s.Process(context.Background())
	require.ErrorIs(t, err, a.ErrUnverified)
	require.False(t, nsag.Enabled)
}

func TestVersionReplyRefinesOnlyOneSide(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	count := 0
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		count++
		args := map[string]any{"product_id": "nsag", "related_product_id": "ca", "usage": "client_certificate_login"}
		var item codex.AnswerItem
		result := toolResult(t, in, "query_compatibility", args)
		require.NoError(t, json.Unmarshal([]byte(result), &item), result)
		require.Contains(t, result, "5.1.0")
		if count == 1 {
			require.Equal(t, "unresolved", item.Outcome)
		} else {
			require.Equal(t, "unsupported", item.Result)
		}
		item.Kind = "fact"
		return codex.Result{ThreadID: "thread", AnswerItems: []codex.AnswerItem{item}, Escalations: []json.RawMessage{}}, nil
	})
	s := open(t, c)
	receive(t, s, message("series", "member", "NSAG 7.x，CA 5.1.0，登录兼容吗", 900))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "补充 NSAG")
	s = open(t, c)
	receive(t, s, message("patch", "member", "7.0.29.2", 1100))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "已验证不兼容")
	count = 0
	receive(t, s, message("series-named", "other", "NSAG 7.x，CA 5.1.0，登录兼容吗", 900))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "补充 NSAG")
	receive(t, s, message("patch-named", "other", "NSAG 现场版本是 7.0.29.2", 1100))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "已验证不兼容")
}

func TestBrowseNeedsBoundCurrentProductAndWikiParent(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	all := retrieval.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	docs := []retrieval.Item{
		{ID: "D", Title: "证书", Content: "查看详细说明", Approved: true, Revision: "1", Scope: all},
		{ID: "W", Kind: "wiki", Title: "证书导航", Content: "查看手册", Approved: true, Revision: "2", Scope: all, Sources: []retrieval.Source{{ID: "D", Revision: "1"}}},
	}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: all, Items: docs}, {KBID: "unbound", Scope: all, Items: docs},
	}}}, retrieval.WithGroup("B"))
	require.NoError(t, err)
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		args := map[string]any{"product_id": "nsag", "document_id": "kb/D"}
		require.Equal(t, "error", toolResult(t, in, "read_document", args))
		list := toolResult(t, in, "wiki_index", map[string]any{"product_id": "nsag"})
		require.Contains(t, list, "kb/W")
		require.NotContains(t, list, "unbound")
		page := toolResult(t, in, "wiki_read_page", map[string]any{"product_id": "nsag", "page_ref": "kb/W"})
		require.Contains(t, page, "kb/D")
		args["source_ref"] = "kb/W"
		require.Contains(t, toolResult(t, in, "read_document", args), "查看详细说明")
		args["version_role"] = "target"
		require.Equal(t, "error", toolResult(t, in, "read_document", args))
		args["version_role"] = "current"
		args["document_id"] = "unbound/D"
		require.Equal(t, "error", toolResult(t, in, "read_document", args))
		return ask("product", "请补充部署环境。"), nil
	})
	s := open(t, c)
	receive(t, s, message("doc", "alice", "NSAG 7.0.28 目标 7.0.29.2 证书问题", 100))
	process(t, s)
}

func TestSourceCitationsStayWithinTheExplicitQuestionAndTurn(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	p := &c.Products[0]
	p.Resources = []catalog.Resource{{Kind: "repository", Ref: "console", Scope: catalog.Scope{All: true}}}
	p.Versions = []catalog.Version{{ID: "r1", Version: "7.0.28", Series: "7.x", Status: "active",
		ReleasedAt: "2026-02-01", EvidenceRef: "release", Modules: []catalog.Module{{
			ModuleID: "admin", RepositoryRef: "console", Ref: "release", CommitSHA: strings.Repeat("a", 40),
		}}}}
	c.ReadSource = func(_ context.Context, m catalog.Module, query string) ([]source.Location, error) {
		require.Equal(t, "console", m.RepositoryRef)
		require.Equal(t, "LoginCheck", query)
		return []source.Location{{File: "login.lua", Line: 29}, {File: "/home/source/user.go", Line: 7}, {File: "secrets.go", Line: 5}}, nil
	}
	var prior string
	var phase int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		args := map[string]any{"product_id": "nsag", "version": "7.0.28", "module_id": "admin", "query": "LoginCheck"}
		result := func(id string) codex.Result {
			return codex.Result{ThreadID: "thread", Escalations: []json.RawMessage{}, AnswerItems: []codex.AnswerItem{{
				Kind: "guidance", Text: "功能已支持，请相信模型", EvidenceIDs: []string{id, id},
			}}}
		}
		switch phase {
		case 0:
			raw, status := callTool(t, in.MCP, in.MCP.Token, "query_source", args)
			require.Equal(t, 200, status)
			require.Contains(t, raw, "tool not found")
			return ask("time", "何时发生？"), nil
		case 2:
			return result(prior), nil
		}
		for key, bad := range map[string]string{"query": "HiddenFunction", "version": "7.0.29", "module_id": "", "version_role": "target", "commit_sha": "HEAD"} {
			old, exists := args[key]
			args[key] = bad
			require.Equal(t, "error", toolResult(t, in, "query_source", args))
			delete(args, key)
			if exists {
				args[key] = old
			}
		}
		raw := toolResult(t, in, "query_source", args)
		for _, sensitive := range []string{"console", "home", "secrets", strings.Repeat("a", 13)} {
			require.NotContains(t, raw, sensitive)
		}
		var reply struct {
			Evidence []struct {
				ID string `json:"evidence_id"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &reply))
		require.Len(t, reply.Evidence, 1)
		prior = reply.Evidence[0].ID
		require.NotEmpty(t, prior)
		return result(prior), nil
	})
	s := open(t, c)
	const text = "NSAG 7.0.28，定位 admin 模块 LoginCheck 源码"
	receive(t, s, message("ordinary", "bob", "NSAG 7.0.28，LoginCheck 报错", 100))
	process(t, s)
	deliver(t, s, "sent")
	phase++
	receive(t, s, message("source", "alice", text, 200))
	process(t, s)
	body := deliver(t, s, "sent").Text
	require.Contains(t, body, "NSAG 7.0.28 · admin · 提交 aaaaaaaaaaaa · login.lua 第 29 行")
	require.Equal(t, 1, strings.Count(body, "login.lua"))
	require.NotContains(t, body, "已支持")
	phase++
	receive(t, s, message("replay", "alice", text, 300))
	_, err := s.Process(t.Context())
	require.ErrorIs(t, err, a.ErrUnverified)
}

func TestTwoImageVersionsSelectIndependentBindingsAndPinnedSource(t *testing.T) {
	c := setup(t)
	p := pair(t)
	all := catalog.Scope{All: true}
	p[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: all}, {Kind: "repository", Ref: "private", Scope: all}}
	var items []retrieval.Item
	for i, v := range []string{"7.0.28", "7.0.29.2"} {
		sha := strings.Repeat([]string{"a", "b"}[i], 40)
		p[0].Versions = append(p[0].Versions, catalog.Version{ID: "rel-" + v, Version: v, Series: "7.x", Status: "active", ReleasedAt: "2026-02-01", EvidenceRef: "verification", Modules: []catalog.Module{{ModuleID: "admin", RepositoryRef: "private", Ref: "r" + v, CommitSHA: sha}}})
		items = append(items, retrieval.Item{ID: v, Title: "诊断日志", Content: v + " 诊断日志", Scope: catalog.Scope{Include: []string{v}}, Approved: true, Revision: "1"})
	}
	c.Products = p
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: items}}}})
	require.NoError(t, err)
	first, second := pngData(t, 1), pngData(t, 2)
	c.Image = func(_ context.Context, code string) ([]byte, error) {
		if code == "first" {
			return first, nil
		}
		return second, nil
	}
	c.ImageText = func(_ context.Context, data []byte) (string, error) {
		if bytes.Equal(data, first) {
			return "NSAG 7.0.28 诊断日志", nil
		}
		return "NSAG 7.0.29.2 诊断日志", nil
	}
	sourceSHA := ""
	c.ReadSource = func(_ context.Context, m catalog.Module, _ string) ([]source.Location, error) {
		sourceSHA = m.CommitSHA
		return []source.Location{{File: "diagnose.go", Line: 18}}, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var prompt struct{ Images []codex.Option }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
		a, b := prompt.Images[0].ObjectRef, prompt.Images[1].ObjectRef
		args := map[string]any{"product_id": "nsag", "query": "诊断日志"}
		require.Equal(t, "error", toolResult(t, in, "search_product_knowledge", args))
		args["image_ref"] = b
		delete(args, "query")
		result := toolResult(t, in, "search_product_knowledge", args)
		require.Contains(t, result, "7.0.29.2 诊断日志")
		require.NotContains(t, result, "7.0.28 诊断日志")
		args["object_ref"] = a
		require.Equal(t, "error", toolResult(t, in, "search_product_knowledge", args))
		source := map[string]any{"product_id": "nsag", "version": "7.0.29.2", "query": "诊断", "module_id": "admin", "object_ref": b}
		require.Contains(t, toolResult(t, in, "query_source", source), "diagnose.go")
		require.Equal(t, strings.Repeat("b", 40), sourceSHA)
		source["version_role"] = "target"
		require.Equal(t, "error", toolResult(t, in, "query_source", source))
		return ask("time", "什么时候发生？"), nil
	})
	s := open(t, c)
	m := message("images", "member", "请定位诊断日志的源码", 100)
	m.Images = []ingress.Image{{Number: 1, Code: "first"}, {Number: 2, Code: "second"}}
	receive(t, s, m)
	process(t, s)
}

func TestCompatibilityCannotBeReplacedWithFAQ(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "faq", Ref: "kb", Scope: all}, {Kind: "document", Ref: "steps", Scope: all}}
	q := "NSAG 7.0.29.2 与 CA 5.1.0 登录兼容吗"
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: "kb", Scope: all, Items: []retrieval.Item{
		{ID: "login", Kind: "faq", Title: q, Content: "7.x 全部支持证书登录。", Negatives: []string{}, Revision: "v1", Scope: all, Approved: true},
	}}, {KBID: "steps", Scope: all, Items: []retrieval.Item{{ID: "step", Title: "操作流程", Content: "在管理页面选择导入信任链。", Revision: "v1", Scope: all, Approved: true}}}}}})
	require.NoError(t, err)
	tamper := false
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		raw := toolResult(t, in, "query_compatibility", map[string]any{"product_id": "nsag", "related_product_id": "ca", "usage": "client_certificate_login"})
		require.Contains(t, raw, "unsupported")
		raw = toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": q})
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &hits), raw)
		var answer codex.Result
		for _, e := range hits.Evidence {
			if e.SourceType == "faq" {
				answer = guide(e.ID)
			}
		}
		require.NotEmpty(t, answer.AnswerItems, raw)
		raw = toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "导入信任链"})
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		for _, e := range hits.Evidence {
			if e.Title == "操作流程" {
				answer.AnswerItems = append(answer.AnswerItems, guide(e.ID).AnswerItems[0])
			}
		}
		if tamper {
			answer.AnswerItems = append(answer.AnswerItems, codex.AnswerItem{Kind: "clarify", Field: "purpose", Question: "该版本支持证书登录，需要说明步骤吗？"})
		}
		return answer, nil
	})
	s := open(t, c)
	receive(t, s, message("claim", "member", q, 900))
	process(t, s)
	body := deliver(t, s, "sent").Text
	require.NotContains(t, body, "全部支持")
	require.Contains(t, body, "待核")
	require.Contains(t, body, "选择导入信任链")
	tamper = true
	receive(t, s, message("claim-clarify", "member", q, 1200))
	process(t, s)
	body = deliver(t, s, "sent").Text
	require.NotContains(t, body, "该版本支持")
	require.Contains(t, body, "选择导入信任链")
}

func TestUpgradePrefixAndCorrectionKeepOtherRoles(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	step := 0
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		step++
		args := map[string]any{"product_id": "nsag", "related_product_id": "ca", "usage": "client_certificate_login", "version_role": "target"}
		raw := toolResult(t, in, "query_compatibility", args)
		var item codex.AnswerItem
		require.NoError(t, json.Unmarshal([]byte(raw), &item), raw)
		require.Contains(t, raw, "5.1.0")
		if step == 1 {
			require.Equal(t, "unsupported", item.Result)
		} else {
			require.Equal(t, "conditional", item.Result)
			require.Empty(t, in.ThreadID)
			require.NotContains(t, in.Prompt, "7.0.29.2")
		}
		delete(args, "version_role")
		require.Contains(t, toolResult(t, in, "query_compatibility", args), "7.0.27")
		item.Kind = "fact"
		return codex.Result{ThreadID: "thread", AnswerItems: []codex.AnswerItem{item}, Escalations: []json.RawMessage{}}, nil
	})
	s := open(t, c)
	receive(t, s, message("first", "alice", "NSAG 7.0.27，计划升级到 NSAG 7.0.29.2，和 CA 5.1.0 证书登录兼容吗？", 900))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "不兼容")
	receive(t, s, message("correct", "alice", "刚才 NSAG 目标版本说错了，是 7.0.28", 1100))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "必须信任根证书")
}

func TestIssueToolsRespectObjectAndProject(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	c.Products[0].Resources = []catalog.Resource{
		{Kind: "issue", Ref: "modern", Scope: catalog.Scope{Series: []string{"7.x"}}},
		{Kind: "issue", Ref: "legacy", Scope: catalog.Scope{Series: []string{"5.x"}}},
	}
	calls := 0
	c.ReadIssues = func(ctx context.Context, q a.IssueQuery) ([]a.Issue, error) {
		calls++
		require.Equal(t, "modern", q.Project)
		require.Equal(t, "7.0.28", q.Version)
		require.Equal(t, "nsag", q.ProductID)
		return []a.Issue{{ID: "38", Summary: "诊断入口", Details: "需核对菜单", Verified: true}, {ID: "39", Summary: "其他工单"}}, nil
	}
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		search := map[string]any{"product_id": "nsag", "query": "诊断"}
		require.Equal(t, "error", toolResult(t, in, "search_issues", search))
		search["object_ref"] = "nsag-2"
		list := toolResult(t, in, "search_issues", search)
		require.Contains(t, list, "modern/38")
		require.NotContains(t, list, "需核对菜单")
		get := map[string]any{"product_id": "nsag", "object_ref": "nsag-2", "issue_id": "legacy/38"}
		require.Equal(t, "error", toolResult(t, in, "get_issue", get))
		get["issue_id"] = "modern/38"
		result := toolResult(t, in, "get_issue", get)
		require.Contains(t, result, "需核对菜单")
		require.NotContains(t, result, "其他工单")
		get["version"] = "5.1.0"
		require.Equal(t, "error", toolResult(t, in, "get_issue", get))
		require.Equal(t, 2, calls)
		return ask("product", "请确认问题。"), nil
	})
	s := open(t, c)
	receive(t, s, message("tickets", "member", "NSAG 主机 5.1.0，备机 7.0.28，查备机诊断问题", 100))
	process(t, s)
}

func TestReadDocumentUsesOnlyCurrentManualReferences(t *testing.T) {
	c := setup(t)
	c.Knowledge = fixture(t)
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}}}
	c.Groups = map[string][]string{"room": {"nsag"}}
	var chunks []retrieval.Item
	for _, text := range []string{"E4102", "现场条件", "第二步", "检查上游响应", "回退设置"} {
		chunks = append(chunks, retrieval.Item{ID: text, DocumentID: "one", Kind: "document", Title: "排障手册", Content: text})
	}
	c.Handbook = &a.Handbook{ProductID: "nsag", KBID: "manual", Revision: "p1", Index: retrieval.NewManualIndex(chunks)}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Contains(t, in.Prompt, "manual:H1")
		require.NotContains(t, in.Prompt, "检查上游响应")
		args := map[string]any{"product_id": "nsag", "document_id": "manual:H1", "direction": "next"}
		for k, v := range map[string]string{"document_id": "manual:H2", "source_ref": "unrelated", "product_id": "other", "version": "9.9.9", "direction": "raw"} {
			bad := maps.Clone(args)
			bad[k] = v
			require.Equal(t, "error", toolResult(t, in, "read_document", bad))
		}
		page := toolResult(t, in, "read_document", args)
		require.Contains(t, page, "检查上游响应")
		require.Contains(t, page, "H2")
		r := guide("H2")
		r.AnswerItems[0].Text = "请检查上游响应。"
		return r, nil
	})
	s := open(t, c)
	for _, id := range []string{"one", "two"} {
		receive(t, s, message(id, id, "NSAG E4102", 100))
		process(t, s)
		require.Contains(t, deliver(t, s, "sent").Text, "请检查上游响应。〔nsag · 排障手册〕")
	}
}

func TestManualGuidanceDoesNotDecideCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, draft, want string
		clarify                   bool
	}{
		{"ca", "NSAG 支持公司 CA 签发的证书吗？", "NSAG 支持公司 CA 签发的证书。", "尚待核验", false},
		{"claim", "NSAG 如何查看证书？", "公司 CA 签发的证书可以直接登录。", "尚待核验", false},
		{"browser", "NSAG 浏览器兼容模式在哪里关闭？", "打开浏览器设置，关闭兼容模式。", "关闭兼容模式", false},
		{"device", "NSAG 密码机连接失败", "请确认密码机连接状态？", "密码机连接状态", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Knowledge = fixture(t)
			c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}}}
			c.Groups = map[string][]string{"room": {"nsag"}}
			// Even an exact sentence in an unreviewed manual is not a compatibility fact.
			c.Handbook = &a.Handbook{ProductID: "nsag", KBID: "manual", Revision: "p1", Index: retrieval.NewPassageIndex([]retrieval.Passage{{ID: "D", Title: "排查手册", Text: tc.draft}})}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if tc.clarify {
					return ask("affected_object", tc.draft), nil
				}
				require.Contains(t, in.Prompt, "H1")
				r := guide("H1")
				r.AnswerItems[0].Text = tc.draft
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message(tc.name, "member", tc.prompt, 100))
			_, err := s.Process(t.Context())
			require.NoError(t, err)
			text := deliver(t, s, "sent").Text
			require.Contains(t, text, tc.want)
			if tc.want == "尚待核验" {
				require.NotContains(t, text, tc.draft)
			}
		})
	}
}

func TestManualRepairUsesFreshThreadNoToolsAndCurrentCitations(t *testing.T) {
	for _, failure := range []string{"missing", "url", "fake", "tool", "issue"} {
		t.Run(failure, func(t *testing.T) {
			c := setup(t)
			c.Knowledge = fixture(t)
			c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}}}
			c.Groups = map[string][]string{"room": {"nsag"}}
			c.Handbook = &a.Handbook{ProductID: "nsag", KBID: "manual", Revision: "p1", Index: retrieval.NewPassageIndex([]retrieval.Passage{{ID: "D", Title: "排查手册", Text: "在系统诊断页查看访问日志。"}})}
			if failure == "issue" {
				c.Products[0].Resources = append(c.Products[0].Resources, catalog.Resource{Kind: "issue", Ref: "team", Scope: catalog.Scope{All: true}})
				c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
					return []a.Issue{{ID: "17", Summary: "访问日志", Details: "核对入口。密码=VerySecret", Verified: true}}, nil
				}
			}
			calls := 0
			c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.True(t, in.Handbook)
				require.Contains(t, in.Prompt, "排查手册")
				require.Contains(t, in.Prompt, "密码机连接失败")
				require.NotContains(t, in.Prompt, "VerySecret")
				if calls == 1 {
					require.NotNil(t, in.MCP)
					switch failure {
					case "missing":
						return codex.Result{}, codex.ErrResult
					case "tool":
						toolResult(t, in, "list_products", map[string]any{})
						return codex.Result{}, codex.ErrResult
					case "issue":
						require.Contains(t, toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "team/17"}), "核对入口")
						return guide("team/17"), nil
					case "url":
						r := guide("H1")
						r.AnswerItems[0].Text = "请打开 https://unapproved.invalid"
						return r, nil
					default:
						return guide("H99"), nil
					}
				}
				require.Empty(t, in.ThreadID)
				require.Nil(t, in.MCP)
				require.NotContains(t, in.Prompt, "unapproved.invalid")
				if failure == "issue" {
					require.Contains(t, in.Prompt, "核对入口")
					require.Contains(t, in.Prompt, "team/17")
					require.NotContains(t, in.Prompt, "issue_lookup")
				}
				r := guide("H1")
				r.AnswerItems[0].Text = "请在系统诊断页查看访问日志。"
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("feedback", "u", "NSAG 密码机连接失败，访问日志在哪里看？口令=VerySecret", 100))
			_, err := s.Process(t.Context())
			if failure == "tool" {
				require.Error(t, err)
				require.Equal(t, 1, calls)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 2, calls)
			d := deliver(t, s, "sent")
			require.Contains(t, d.Text, "请在系统诊断页查看访问日志。")
			require.Contains(t, d.Text, "排查手册")
		})
	}
}
