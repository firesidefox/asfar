package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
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
	rejections := verificationLog(&c)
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
	require.Equal(t, []string{"fact_mismatch"}, rejections())
	require.False(t, strings.Contains(deliver(t, s, "sent").Text, "positive"))
}

func TestAgentModelSwitchFencesQueuedAnswerAndUsesNewRuntime(t *testing.T) {
	c := setup(t)
	c.ProductDB = c.DB
	model := "first"
	c.ResolveRuntime = func(context.Context) (a.RuntimeBinding, error) {
		current := model
		return a.RuntimeBinding{Revision: current, Runtime: runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			require.Empty(t, in.ThreadID)
			return ask("product", "请确认产品 "+current), nil
		})}, nil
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

func TestProductCenterWithdrawalDuringDeliveryResolution(t *testing.T) {
	c := setup(t)
	c.ProductDB = c.DB
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, c.Binding.TenantID)
	product := catalog.Product{Code: "NSAG", Name: "网关", Enabled: true}
	require.NoError(t, center.Create(ctx, c.DB, &product))
	withdraw := false
	c.ResolveRuntime = func(context.Context) (a.RuntimeBinding, error) {
		if withdraw {
			withdraw = false
			product.Enabled = false
			require.NoError(t, center.Update(ctx, c.DB, &product))
		}
		return a.RuntimeBinding{Revision: "same", Runtime: runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
			return ask("fault_time", "请确认发生时间。"), nil
		})}, nil
	}
	s := open(t, c)
	receive(t, s, message("q", "alice", "NSAG 导出失败", 100))
	process(t, s)
	withdraw = true
	require.Empty(t, deliver(t, s, "sent"), "sender must not receive an answer from the withdrawn publication")
	require.False(t, withdraw)
	var attempt struct {
		HandedMS       int64
		Status, Reason string
	}
	require.NoError(t, c.DB.Table("support_delivery_attempts").Take(&attempt).Error)
	require.Zero(t, attempt.HandedMS)
	require.Equal(t, "blocked", attempt.Status)
	require.Equal(t, "publication_changed", attempt.Reason)
}

func TestProductCenterWithdrawalStopsQueuedAnswer(t *testing.T) {
	c := setup(t)
	rejections := verificationLog(&c)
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
	require.Equal(t, []string{"snapshot_not_current"}, rejections())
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

func bindReleaseSource(p *catalog.Product) {
	p.Resources = append(p.Resources, catalog.Resource{Kind: "repository", Ref: "console", Scope: catalog.Scope{All: true}})
	p.Versions = []catalog.Version{{ID: "r1", Version: "7.0.28", Series: "7.x", Status: "active",
		ReleasedAt: "2026-02-01", EvidenceRef: "release", Modules: []catalog.Module{{
			ModuleID: "admin", RepositoryRef: "console", Ref: "release", CommitSHA: strings.Repeat("a", 40),
		}}}}
}

func TestQueryRepositoryStaysOnTheObservedProduct(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	repo := catalog.Resource{Kind: "repository", Ref: "web", GitURL: "https://git.example.test/product/web.git", GitRef: "refs/heads/dev", Scope: catalog.Scope{All: true}}
	c.Products[0].Resources = []catalog.Resource{
		repo,
		{Kind: "repository", Ref: "local", Scope: catalog.Scope{All: true}},
		{Kind: "repository", Ref: "retired", GitURL: repo.GitURL, SourceDisabled: true, Scope: catalog.Scope{All: true}},
		{Kind: "repository", Ref: "versioned", GitURL: repo.GitURL, Scope: catalog.Scope{Include: []string{"7.0.28"}}},
	}
	c.Products[1].Resources = []catalog.Resource{repo}
	const pin = "0123456789abcdef0123456789abcdef01234567"
	c.ProductSource = func(_ context.Context, id string, r catalog.Resource, m catalog.Module, query string) (string, []source.Location, error) {
		require.Equal(t, "nsag", id)
		require.Equal(t, "web", r.Ref)
		require.Equal(t, repo.GitURL, r.GitURL)
		require.Equal(t, repo.GitRef, r.GitRef)
		require.Equal(t, catalog.Module{RepositoryRef: "web"}, m)
		if query == "BAD_HASH" {
			return "xyz", nil, nil
		}
		require.Equal(t, "LoginCheck", query)
		return pin, []source.Location{{File: "session.ts", Line: 24}}, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		info := toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"})
		require.Contains(t, info, `"repositories":["web"]`)
		require.NotContains(t, toolResult(t, in, "get_product", map[string]any{"product_id": "ca"}), "repositories")
		args := map[string]any{"product_id": "nsag", "repository_ref": "web", "query": "LoginCheck"}
		for _, bad := range []map[string]any{
			{"product_id": "ca"}, {"repository_ref": "local"}, {"repository_ref": "retired"}, {"repository_ref": "versioned"},
			{"query": "Invented"}, {"version": "7.0.28"}, {"version_role": "current"}, {"commit_sha": "HEAD"}, {"query": "BAD_HASH"},
		} {
			input := maps.Clone(args)
			maps.Copy(input, bad)
			require.Equal(t, "error", toolResult(t, in, "query_repository", input))
		}
		raw := toolResult(t, in, "query_repository", args)
		for _, sensitive := range []string{"git.example.test", "refs/heads/", pin[:13]} {
			require.NotContains(t, info+raw, sensitive)
		}
		require.Contains(t, raw, `"scope":"branch"`)
		var result struct {
			Evidence []struct {
				ID string `json:"evidence_id"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &result))
		require.Len(t, result.Evidence, 1)
		return guide(result.Evidence[0].ID), nil
	})
	s := open(t, c)
	for id, question := range map[string]string{
		"single": "NSAG 源码中定位 LoginCheck 和 BAD_HASH",
		"mixed":  "CA 联调时出错，只查 NSAG 的源码定位 LoginCheck 和 BAD_HASH。",
		"branch": "NSAG 查 web 仓库 dev 分支的源码，定位 LoginCheck 和 BAD_HASH。",
	} {
		receive(t, s, message(id, id, question, 100))
		process(t, s)
		body := deliver(t, s, "sent").Text
		require.Contains(t, body, "NSAG 仓库快照（未关联发布版） · web · 提交 "+pin[:12]+" · session.ts 第 24 行")
		require.Contains(t, body, "未在线核实")
		require.NotContains(t, body, "git.example.test")
	}
}

func TestEmptyRepositoryReportsOnlyVerifiedCommitStatus(t *testing.T) {
	for _, tool := range []string{"query_repository", "query_source"} {
		t.Run(tool, func(t *testing.T) {
			c := setup(t)
			c.Products = pair(t)
			bindReleaseSource(&c.Products[0])
			c.Products[0].Resources[0].GitURL = "https://git.example.test/gateway/console.git"
			c.ProductSource = func(_ context.Context, _ string, _ catalog.Resource, _ catalog.Module, term string) (string, []source.Location, error) {
				pin := strings.Repeat("a", 40)
				if term == "WrongPin" {
					pin = strings.Repeat("b", 40)
					if tool == "query_repository" {
						pin = "bad"
					}
				}
				return pin, nil, source.ErrNoSourceFiles
			}
			q := "NSAG 请查源码，定位 LoginCheck 和 WrongPin。"
			args := map[string]any{"product_id": "nsag", "repository_ref": "console"}
			if tool == "query_source" {
				q = "NSAG 7.0.28，请查 admin 模块源码，定位 LoginCheck 和 WrongPin。"
				args = map[string]any{"product_id": "nsag", "module_id": "admin", "version": "7.0.28"}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				args["query"] = "WrongPin"
				require.Equal(t, "error", toolResult(t, in, tool, args))
				args["query"] = "LoginCheck"
				var r struct {
					Status   string
					ID       string `json:"status_evidence_id"`
					Evidence []json.RawMessage
				}
				require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, tool, args)), &r))
				require.Equal(t, "no_source_files", r.Status)
				require.NotEmpty(t, r.ID)
				require.Empty(t, r.Evidence)
				return guide(r.ID), nil
			})
			s := open(t, c)
			receive(t, s, message("q", "me", q, 100))
			process(t, s)
			body := deliver(t, s, "sent").Text
			require.Contains(t, body, "没有可检索的源码文本")
			require.Equal(t, tool == "query_source", strings.Contains(body, "7.0.28"))
			require.NotContains(t, body, "关键词命中")
			require.NotContains(t, body, "git.example.test")
		})
	}
}

func TestQueryRepositoryHiddenWithoutAnUnversionedBinding(t *testing.T) {
	for _, tc := range []string{"ordinary", "no-snapshot", "latest-release", "branch-mismatch", "branch-tag", "unknown-head", "only-modules", "bare-module", "main-module", "only-repository", "except-modules", "current", "target", "ambiguous", "disabled", "no-reader", "restricted", "other-product"} {
		t.Run(tc, func(t *testing.T) {
			c := setup(t)
			c.Products = pair(t)
			repo := catalog.Resource{Kind: "repository", Ref: "web", GitURL: "https://git.example.test/product/web.git", Scope: catalog.Scope{All: true}}
			question := "NSAG 源码中定位 LoginCheck"
			p := &c.Products[0]
			switch tc {
			case "ordinary":
				question = "NSAG LoginCheck 返回失败"
			case "no-snapshot":
				question = "NSAG 源码中定位 LoginCheck，不查快照。"
			case "latest-release":
				question = "NSAG 请查询最新发布版的源码定位 LoginCheck。"
			case "branch-mismatch", "branch-tag", "unknown-head":
				question = "NSAG 请查 web 仓库线上最新 main 分支的源码定位 LoginCheck。"
				if tc == "branch-mismatch" {
					repo.GitRef = "refs/heads/dev"
				} else if tc == "branch-tag" {
					repo.GitRef = "refs/tags/main"
				}
			case "only-modules":
				question = "NSAG 只查 admin 和 gateway 模块的源码定位 LoginCheck。"
			case "bare-module":
				question = "NSAG 请只查 admin 的源码定位 LoginCheck。"
			case "main-module":
				question = "NSAG 只查 NSAG 模块的源码定位 LoginCheck。"
			case "only-repository":
				question = "NSAG 只查 spa-kernel 仓库的源码快照定位 LoginCheck。"
			case "except-modules":
				question = "NSAG 源码定位 LoginCheck，不查 web 和 worker 模块。"
			case "current":
				question = "NSAG 7.0.28 源码中定位 LoginCheck"
			case "target":
				question = "NSAG 目标 7.0.28 源码中定位 LoginCheck"
			case "ambiguous":
				question = "NSAG 7.0.28 和 NSAG 7.0.29.2 源码中定位 LoginCheck"
			case "disabled":
				repo.SourceDisabled = true
			case "restricted":
				repo.Scope = catalog.Scope{Include: []string{"7.0.28"}}
			case "other-product":
				p = &c.Products[1]
			}
			p.Resources = []catalog.Resource{repo}
			if tc != "no-reader" {
				c.ProductSource = func(context.Context, string, catalog.Resource, catalog.Module, string) (string, []source.Location, error) {
					t.Error("reader should not run")
					return "", nil, nil
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.NotContains(t, toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"}), "repositories")
				raw, _ := callTool(t, in.MCP, in.MCP.Token, "query_repository", map[string]any{"product_id": "nsag", "repository_ref": "web", "query": "LoginCheck"})
				require.Contains(t, raw, "tool not found")
				return ask("time", "何时发生？"), nil
			})
			s := open(t, c)
			receive(t, s, message("q", "alice", question, 100))
			process(t, s)
		})
	}
}

func TestReleaseSourceUsesEnabledProductRepositoryOnly(t *testing.T) {
	for _, tc := range []string{"online", "disabled", "missing-reader", "disabled-module"} {
		t.Run(tc, func(t *testing.T) {
			c := setup(t)
			var events []string
			c.Observe = func(d a.Diagnostic) {
				if strings.HasPrefix(d.Stage, "source") {
					events = append(events, d.Stage+"/"+d.Outcome)
				}
			}
			c.Products = pair(t)
			p := &c.Products[0]
			bindReleaseSource(p)
			p.Resources[0].GitURL = "https://git.example.test/gateway/console.git"
			p.Resources[0].SourceDisabled = tc == "disabled" || tc == "disabled-module"
			if tc == "disabled-module" {
				p.Resources = append(p.Resources, catalog.Resource{Kind: "repository", Ref: "gateway", Scope: catalog.Scope{All: true}})
				p.Versions[0].Modules = append(p.Versions[0].Modules, catalog.Module{ModuleID: "gateway", RepositoryRef: "gateway", Ref: "release", CommitSHA: strings.Repeat("b", 40)})
			}
			c.ReadSource = func(context.Context, catalog.Module, string) ([]source.Location, error) {
				t.Error("unexpected local fallback")
				return nil, nil
			}
			if tc != "missing-reader" {
				c.ProductSource = func(_ context.Context, id string, r catalog.Resource, m catalog.Module, query string) (string, []source.Location, error) {
					require.Equal(t, "online", tc)
					require.Equal(t, "nsag", id)
					require.Equal(t, p.Resources[0].GitURL, r.GitURL)
					require.Equal(t, strings.Repeat("a", 40), m.CommitSHA)
					if query == "DifferentHead" {
						return strings.Repeat("b", 40), []source.Location{{File: "wrong.go", Line: 17}}, nil
					}
					require.Equal(t, "LoginCheck", query)
					return m.CommitSHA, nil, nil
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				raw := toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"})
				require.NotContains(t, raw, "git.example.test")
				args := map[string]any{"product_id": "nsag", "version": "7.0.28", "module_id": "admin", "query": "LoginCheck"}
				if tc != "online" {
					require.NotContains(t, raw, "admin")
					if tc == "disabled-module" {
						require.Contains(t, raw, `"module_ids":["gateway"]`)
						require.Equal(t, "error", toolResult(t, in, "query_source", args))
					} else {
						require.NotContains(t, raw, "source_reader_configured")
						body, _ := callTool(t, in.MCP, in.MCP.Token, "query_source", args)
						require.Contains(t, body, "tool not found")
					}
					return ask("time", "何时发生？"), nil
				}
				var noMatch struct {
					Status string
					ID     string `json:"status_evidence_id"`
				}
				args["query"] = "DifferentHead"
				require.Equal(t, "error", toolResult(t, in, "query_source", args))
				args["query"] = "LoginCheck"
				require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "query_source", args)), &noMatch))
				require.Equal(t, "no_match", noMatch.Status)
				return guide(noMatch.ID), nil
			})
			s := open(t, c)
			receive(t, s, message("q", "alice", "NSAG 7.0.28，定位 admin 模块 LoginCheck 和 DifferentHead 源码", 100))
			process(t, s)
			if tc == "online" {
				body := deliver(t, s, "sent").Text
				require.Contains(t, body, "NSAG 7.0.28 · admin")
				require.Contains(t, body, "未找到可显示的匹配位置")
				require.NotContains(t, body, "关键词命中")
				require.Contains(t, events, "source_tool/release")
				require.Contains(t, events, "source/unavailable")
				require.Contains(t, events, "source/no_match")
				require.Contains(t, events, "source_reply/status")
				require.NotContains(t, events, "source_reply/locations")
			} else if tc != "disabled-module" {
				require.Contains(t, events, "source_tool/none")
			}
		})
	}
}

func TestShortSourceUsesOnlyRequestedRelease(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	p := &c.Products[0]
	bindReleaseSource(p)
	p.Versions[0].Modules[0].ModuleID = "console"
	next := p.Versions[0]
	next.ID, next.Version = "r2", "7.0.29.2"
	next.Modules = []catalog.Module{
		{ModuleID: "console", RepositoryRef: "console", Ref: "release", CommitSHA: strings.Repeat("b", 40)},
		{ModuleID: "trp", RepositoryRef: "trp", Ref: "release", CommitSHA: strings.Repeat("c", 40)},
	}
	p.Resources = append(p.Resources, catalog.Resource{Kind: "repository", Ref: "trp", Scope: catalog.Scope{All: true}})
	p.Versions = append(p.Versions, next)
	var reads []catalog.Module
	c.ReadSource = func(_ context.Context, m catalog.Module, term string) ([]source.Location, error) {
		require.Equal(t, "LoginCheck", term)
		reads = append(reads, m)
		return nil, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		query := func(version, module string) string {
			return toolResult(t, in, "query_source", map[string]any{"product_id": "nsag", "version": version, "module_id": module, "query": "LoginCheck"})
		}
		require.Equal(t, "error", query("7.0.28", "console"))
		require.Equal(t, "error", query("7.0.29.2", "trp"))
		var result struct {
			Status string
			ID     string `json:"status_evidence_id"`
		}
		require.NoError(t, json.Unmarshal([]byte(query("7.0.29.2", "console")), &result))
		require.Equal(t, "no_match", result.Status)
		return guide(result.ID), nil
	})
	s := open(t, c)
	receive(t, s, message("console", "alice", fixtureQuestions(t, "SYN-20261220-SOURCE-SHORT-001")[0], 100))
	process(t, s)
	body := deliver(t, s, "sent").Text
	require.Equal(t, next.Modules[:1], reads)
	require.Contains(t, body, "NSAG 7.0.29.2 · console")
	require.Contains(t, body, "未找到可显示的匹配位置")
}

func TestReleaseSourceHonorsExplicitModuleScope(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	p := &c.Products[0]
	bindReleaseSource(p)
	for _, id := range []string{"gateway", "worker"} {
		p.Resources = append(p.Resources, catalog.Resource{Kind: "repository", Ref: id, Scope: catalog.Scope{All: true}})
		p.Versions[0].Modules = append(p.Versions[0].Modules, catalog.Module{ModuleID: id, RepositoryRef: id, Ref: "release", CommitSHA: strings.Repeat("b", 40)})
	}
	var reads, listedProduct, listedVersion []string
	c.ReadSource = func(_ context.Context, m catalog.Module, _ string) ([]source.Location, error) {
		reads = append(reads, m.ModuleID)
		return []source.Location{{File: m.ModuleID + ".go", Line: 27}}, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		listed := func(tool string) []string {
			args := map[string]any{"product_id": "nsag"}
			if tool == "get_version" {
				args["version"] = "7.0.28"
			}
			var result struct {
				Releases []struct {
					IDs []string `json:"module_ids"`
				}
			}
			require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, tool, args)), &result))
			require.Len(t, result.Releases, 1)
			return result.Releases[0].IDs
		}
		listedProduct, listedVersion = listed("get_product"), listed("get_version")
		for _, module := range []string{"admin", "gateway", "worker"} {
			args := map[string]any{"product_id": "nsag", "version": "7.0.28", "module_id": module, "query": "LoginCheck"}
			if len(listedVersion) == 0 {
				raw, status := callTool(t, in.MCP, in.MCP.Token, "query_source", args)
				require.Equal(t, 200, status)
				require.Contains(t, raw, "tool not found")
				continue
			}
			raw := toolResult(t, in, "query_source", args)
			if slices.Contains(listedVersion, module) {
				require.Contains(t, raw, `"status":"matched"`)
			} else {
				require.Equal(t, "error", raw)
			}
		}
		return ask("time", "何时发生？"), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		id, text string
		want     []string
	}{
		{"both", "请只查 admin 模块源码中的 LoginCheck 位置，不要查 gateway 模块。", []string{"admin"}},
		{"only", "仅查 GATEWAY 模块源码中的 LoginCheck。", []string{"gateway"}},
		{"only-repo", "仅看 gateway 仓库的源码定位 LoginCheck。", []string{"gateway"}},
		{"except", "请查源码定位 LoginCheck，不要查 gateway 模块。", []string{"admin", "worker"}},
		{"open", "admin 模块报错，查源码定位 LoginCheck。", []string{"admin", "gateway", "worker"}},
		{"pair", "只查 admin、gateway 两个模块的源码定位 LoginCheck。", []string{"admin", "gateway"}},
		{"context", "只查 admin 模块，gateway 模块报错，请在源码中定位 LoginCheck。", []string{"admin"}},
		{"repeated", "仅看 admin 模块和 GATEWAY 模块的源码定位 LoginCheck。", []string{"admin", "gateway"}},
		{"exclude-pair", "请查源码定位 LoginCheck，不要查 gateway 和 worker 模块。", []string{"admin"}},
		{"exclude-repeated", "请查源码定位 LoginCheck，不要查 gateway 模块和 worker 模块。", []string{"admin"}},
		{"except-last", "请查源码定位 LoginCheck，gateway、worker 模块先不要查。", []string{"admin"}},
		{"overlap", "只查 admin 与 gateway 模块源码定位 LoginCheck，不查 gateway 模块。", []string{"admin"}},
		{"version-pair", "只查 7.0.28 版本对应的 admin、gateway 模块源码定位 LoginCheck。", []string{"admin", "gateway"}},
		{"ambiguous", "请只查刚才说的两个模块的源码定位 LoginCheck。", nil},
		{"short", "只查 admin 源码中的 LoginCheck 位置。", []string{"admin"}},
		{"short-code", "只查 admin 代码中 LoginCheck 的位置。", []string{"admin"}},
		{"short-code-except", "请查源码定位 LoginCheck，不要查 gateway 的代码。", []string{"admin", "worker"}},
		{"short-case", "仅查看 GATEWAY 的源代码定位 LoginCheck。", []string{"gateway"}},
		{"short-pair", "只查 admin 和 gateway 的源码定位 LoginCheck。", []string{"admin", "gateway"}},
		{"short-overlap", "只查 admin 与 gateway 源码定位 LoginCheck，不查 gateway。", []string{"admin"}},
		{"short-negative", "查源码定位 LoginCheck，不查 gateway 和 worker。", []string{"admin"}},
		{"short-repeat", "只查源码定位 LoginCheck，只查 gateway 的源码。", []string{"gateway"}},
		{"short-except", "请查源码中的 LoginCheck，不查 gateway 的源码。", []string{"admin", "worker"}},
		{"short-post", "请查源码定位 LoginCheck，gateway 源码先不要查。", []string{"admin", "worker"}},
		{"short-version", "只查当前 7.0.28 版本对应的 gateway 源码定位 LoginCheck。", []string{"gateway"}},
		{"short-unknown", "只查 missing-server 的源码，定位 LoginCheck。", nil},
		{"product", "只查 NSAG 的源码定位 LoginCheck。", []string{"admin", "gateway", "worker"}},
		{"other-product", "只查 CA 源码定位 LoginCheck。", nil},
		{"version", "只查 7.0.28 的源码定位 LoginCheck。", []string{"admin", "gateway", "worker"}},
		{"version-product", "只查 NSAG 7.0.28 的源码定位 LoginCheck。", []string{"admin", "gateway", "worker"}},
		{"version-module", "只查 NSAG 7.0.28 的 admin 源码定位 LoginCheck。", []string{"admin"}},
		{"version-other", "只查 CA 7.0.28 的源码定位 LoginCheck。", nil},
		{"repeat-negative", "查源码定位 LoginCheck，不查 gateway，也不查 worker。", []string{"admin"}},
		{"symbol", "不要改 gateway 源码，只定位 LoginCheck。", []string{"admin", "gateway", "worker"}},
		{"withdraw", "不要查源码，LoginCheck 只看手册。", nil},
	} {
		reads, listedProduct, listedVersion = nil, nil, nil
		question := tc.text
		if !strings.Contains(question, "NSAG 7.0.28") {
			question = "NSAG 7.0.28，" + question
		}
		receive(t, s, message(tc.id, tc.id, question, 100))
		process(t, s)
		deliver(t, s, "sent")
		if !slices.Equal(tc.want, reads) || !slices.Equal(tc.want, listedProduct) || !slices.Equal(tc.want, listedVersion) {
			t.Errorf("%s: want %v, read %v, product %v, version %v", tc.id, tc.want, reads, listedProduct, listedVersion)
		}
	}
}

func TestSourceCitationsStayWithinTheExplicitQuestionAndTurn(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	bindReleaseSource(&c.Products[0])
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
		version := toolResult(t, in, "get_version", map[string]any{"product_id": "nsag", "version": "7.0.28"})
		require.Contains(t, version, `"module_ids":["admin"]`)
		require.Contains(t, version, `"source_reader_configured":true`)
		require.NotContains(t, version, "snapshot_ready")
		require.NotContains(t, version, "console")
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
		require.Contains(t, raw, `"status":"matched"`)
		require.Contains(t, raw, `"scope":"release"`)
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
	c.ComposeGuidance = true
	var replies []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "reply_context" {
			replies = append(replies, d.Outcome)
		}
	}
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
	require.Equal(t, []string{"independent", "corrected"}, replies)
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
