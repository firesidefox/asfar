package aftersales_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"
)

// Follow the paths the service actually returned, then open the published
// original. The prompt contains no expected title, path, or page number.
func TestPublishedNSAGModuleDocuments(t *testing.T) {
	c := publishedPilot(t)(t)
	question := fixtureQuestions(t, "SYN-20261218-SPA-ACCEPTANCE-001")[0]
	var calls int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.False(t, in.Repair)
		var prompt struct {
			Skills []retrieval.SkillInfo `json:"product_skills"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
		i := slices.IndexFunc(prompt.Skills, func(s retrieval.SkillInfo) bool { return s.Name == "nsag-diagnostic-next-action" })
		require.NotEqual(t, -1, i)
		type page struct {
			Related   []string                    `json:"related_references"`
			Documents []retrieval.RelatedDocument `json:"related_documents"`
		}
		openRef := func(path, term string) page {
			t.Helper()
			args := map[string]any{"product_id": "nsag", "path": path}
			if term != "" {
				args["query"] = term
				var search struct{ Locations []retrieval.ReferenceLocation }
				raw := toolResult(t, in, "search_product_references", args)
				require.NoError(t, json.Unmarshal([]byte(raw), &search))
				require.NotEmpty(t, search.Locations, term)
				require.Equal(t, path, search.Locations[0].Path)
				args["start"] = search.Locations[0].Start
				delete(args, "query")
			}
			raw := toolResult(t, in, "read_product_reference", args)
			var result page
			require.NoError(t, json.Unmarshal([]byte(raw), &result))
			require.True(t, strings.Contains(raw, `"reference_only":true`))
			require.False(t, strings.Contains(raw, "evidence_id"))
			return result
		}
		linked := func(p page, suffix string) string {
			t.Helper()
			i := slices.IndexFunc(p.Related, func(path string) bool { return strings.HasSuffix(path, suffix) })
			require.NotEqual(t, -1, i, suffix)
			return p.Related[i]
		}
		skill := openRef(prompt.Skills[i].Path, "")
		registry := openRef(linked(skill, "/_MODULE_REGISTRY.toml"), "[modules.spa]")
		facts := linked(registry, "/SPA/_FACTS.toml")
		var id string
		for _, doc := range []struct{ term, title string }{
			{"administrator_guide =", "SPA管理员启用与配置闭环"},
			{"runbook =", "SPA单包认证故障分诊"},
		} {
			ref := openRef(facts, doc.term)
			i := slices.IndexFunc(ref.Documents, func(d retrieval.RelatedDocument) bool {
				return strings.Contains(strings.ReplaceAll(d.Title, " ", ""), doc.title)
			})
			require.NotEqual(t, -1, i, doc.title)
			link := ref.Documents[i]
			args := map[string]any{"product_id": "nsag", "document_id": link.DocumentID}
			if link.Start > 0 {
				args["start"] = link.Start
			}
			var original struct {
				Passages []struct {
					ID   string `json:"evidence_id"`
					Text string
				}
			}
			raw := toolResult(t, in, "read_document", args)
			require.NoError(t, json.Unmarshal([]byte(raw), &original))
			require.NotEmpty(t, original.Passages)
			for _, p := range original.Passages {
				require.NotEmpty(t, p.ID)
				if doc.term == "runbook =" && strings.Contains(p.Text, "telnet") && strings.Contains(p.Text, "不能证明") {
					id = p.ID
				}
			}
		}
		require.NotEmpty(t, id)
		answer := guide(id)
		answer.AnswerItems[0].Text = "**telnet 连通不能证明 SPA 已放行。** 请确认同一终端访问该资源能否看到目标内容。"
		return answer, nil
	})
	s := open(t, c)
	receive(t, s, message("spa", "one", question, 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, 1, calls)
	require.Empty(t, d.AtUserIDs)
	require.Contains(t, d.Text, "同一终端")
	require.Contains(t, strings.ReplaceAll(d.Text, " ", ""), "SPA单包认证故障分诊")
	require.NotContains(t, d.Text, "_FACTS.toml")
}

func TestPublishedNSAGReferenceTerms(t *testing.T) {
	c := publishedPilot(t)(t)
	var outcomes []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "reference_search" {
			outcomes = append(outcomes, d.Outcome)
			require.Empty(t, d.Sources)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		search := func(query string) []retrieval.ReferenceLocation {
			t.Helper()
			raw := toolResult(t, in, "search_product_references", map[string]any{"product_id": "nsag", "query": query})
			var response struct {
				Locations []retrieval.ReferenceLocation
				Mode      string `json:"match_mode"`
			}
			require.NoError(t, json.Unmarshal([]byte(raw), &response))
			require.Contains(t, raw, `"reference_only":true`)
			require.NotContains(t, raw, "evidence_id")
			if len(response.Locations) > 0 {
				require.Equal(t, "terms", response.Mode)
			}
			return response.Locations
		}
		// Follow the returned position, without a hard-coded path or line.
		locations := search("apisix 60000")
		require.NotEmpty(t, locations)
		i := slices.IndexFunc(locations, func(hit retrieval.ReferenceLocation) bool {
			return strings.HasSuffix(hit.Path, "/Apisix/_FACTS.toml")
		})
		require.NotEqual(t, -1, i)
		hit := locations[i]
		raw := toolResult(t, in, "read_product_reference", map[string]any{"product_id": "nsag", "path": hit.Path, "start": hit.Start})
		var page struct {
			Text      string
			Documents []retrieval.RelatedDocument `json:"related_documents"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &page))
		require.Contains(t, page.Text, "60000")
		require.NotContains(t, raw, "evidence_id")
		i = slices.IndexFunc(page.Documents, func(doc retrieval.RelatedDocument) bool {
			return strings.Contains(doc.Title, "APISIX运维速查")
		})
		require.NotEqual(t, -1, i)
		doc := page.Documents[i]
		raw = toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": doc.DocumentID, "start": max(doc.Start, 1)})
		var original struct {
			Passages []struct {
				ID   string `json:"evidence_id"`
				Text string
			}
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &original))
		var id string
		for _, part := range original.Passages {
			if strings.Contains(part.Text, "7.0.28.0") && strings.Contains(part.Text, "kong") {
				id = part.ID
			}
		}
		require.NotEmpty(t, id)
		require.Empty(t, search("7.0.21.27 apisix 60000"), "do not discard the release")
		result := guide(id)
		result.AnswerItems[0].Text = "**7.0.21.27 标准部署使用 Kong。** 7.0.28.0 及以前使用 Kong，7.0.28.1 起使用 APISIX。请只读核对实际部署的组件。"
		return result, nil
	})
	s := open(t, c)
	receive(t, s, message("gw", "me", "NSAG 7.0.21.27 管理面使用哪个网关组件？", c.Clock().UnixMilli()+1))
	process(t, s)
	reply := deliver(t, s, "sent")
	require.True(t, reply.Composed, reply.Text)
	require.Contains(t, reply.Text, "APISIX运维速查")
	require.NotContains(t, reply.Text, "_FACTS")
	require.Equal(t, []string{"terms", "empty"}, outcomes)
}

func TestPublishedNSAGReferenceLongLines(t *testing.T) {
	c := publishedPilot(t)(t)
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		for _, tc := range []struct{ query, suffix, mode string }{
			{"历史包", "/nsag-upgrade-route/SKILL.md", ""},
			{"历史包 配置管理员", "/nsag-upgrade-route/SKILL.md", "terms"},
			{"switch/return", "/references/claim-evidence-playbook.md", ""},
			{"lua_shared_dicts", "/Apisix/_FACTS.toml", ""},
		} {
			raw := toolResult(t, in, "search_product_references", map[string]any{"product_id": "nsag", "query": tc.query})
			var result retrieval.ReferenceSearch
			require.NoError(t, json.Unmarshal([]byte(raw), &result))
			require.Contains(t, raw, `"reference_only":true`)
			require.NotContains(t, raw, "evidence_id")
			i := slices.IndexFunc(result.Locations, func(hit retrieval.ReferenceLocation) bool {
				return strings.HasSuffix(hit.Path, tc.suffix)
			})
			if i < 0 {
				t.Errorf("no read position for %q", tc.query)
				continue
			}
			require.Equal(t, tc.mode, result.MatchMode)
			hit := result.Locations[i]
			raw = toolResult(t, in, "read_product_reference", map[string]any{"product_id": "nsag", "path": hit.Path, "start": hit.Start})
			var page struct{ Text string }
			require.NoError(t, json.Unmarshal([]byte(raw), &page))
			require.Contains(t, raw, `"reference_only":true`)
			require.NotContains(t, raw, "evidence_id")
			line, _, _ := strings.Cut(page.Text, "\n")
			for term := range strings.FieldsSeq(tc.query) {
				require.Contains(t, line, term)
				if !strings.Contains(result.Text, term) {
					t.Errorf("preview missing %q at %s:%d", term, tc.suffix, hit.Start)
				}
			}
		}
		return ask("fault_time", "请补充发生时间。"), nil
	})
	s := open(t, c)
	receive(t, s, message("refs", "me", "NSAG 7.0.29.2 的历史包如何查证？", c.Clock().UnixMilli()+1))
	process(t, s)
	require.Empty(t, deliver(t, s, "sent").AtUserIDs)
	require.Equal(t, 1, calls)
}

func TestPublishedNSAGReferenceNumbers(t *testing.T) {
	c := publishedPilot(t)(t)
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		numbers := regexp.MustCompile(`[0-9]+(?:\.[0-9]+)*`)
		for _, query := range []string{"443", "6000", "60000", "8080", "7.0.21.2", "7.0.21.27"} {
			raw := toolResult(t, in, "search_product_references", map[string]any{"product_id": "nsag", "query": query})
			var result retrieval.ReferenceSearch
			require.NoError(t, json.Unmarshal([]byte(raw), &result))
			require.Contains(t, raw, `"reference_only":true`)
			require.NotContains(t, raw, "evidence_id")
			if query == "443" || query == "60000" || query == "7.0.21.27" {
				require.NotEmpty(t, result.Locations, query)
			}
			matched := 0
			for _, hit := range result.Locations {
				raw = toolResult(t, in, "read_product_reference", map[string]any{"product_id": "nsag", "path": hit.Path, "start": hit.Start})
				var page struct{ Text string }
				require.NoError(t, json.Unmarshal([]byte(raw), &page))
				require.NotContains(t, raw, "evidence_id")
				first, _, _ := strings.Cut(page.Text, "\n")
				line, ok := strings.CutPrefix(first, fmt.Sprintf("%d ", hit.Start))
				require.True(t, ok)
				if slices.Contains(numbers.FindAllString(line, -1), query) {
					matched++
				}
			}
			t.Logf("query=%s exact=%d/%d", query, matched, len(result.Locations))
			if matched != len(result.Locations) {
				t.Errorf("incorrect numeric reference for %q", query)
			}
		}
		return ask("fault_time", "请补充发生时间。"), nil
	})
	s := open(t, c)
	receive(t, s, message("refs", "me", "NSAG 7.0.21.27 的 443 端口访问异常。", c.Clock().UnixMilli()+1))
	process(t, s)
	require.Empty(t, deliver(t, s, "sent").AtUserIDs)
	require.Equal(t, 1, calls)
}

func referenceScope(p catalog.Product, version string) retrieval.Query {
	q := retrieval.Query{ProductID: p.ID, Purpose: "answer", Version: version, AllowedKBs: []string{}}
	for _, r := range p.Resources {
		if r.Kind == "document" && r.Purpose == q.Purpose && r.Scope.Covers(version) {
			q.AllowedKBs = append(q.AllowedKBs, r.Ref)
		}
	}
	return q
}

// Follow only the selected reference tree. Each document must be readable
// at the returned section in the same publication and version.
func verifyPublishedLinks(t *testing.T, engine *retrieval.Engine, q retrieval.Query, refs []string, follow func(string, string) bool) {
	t.Helper()
	roots := len(refs)
	docs := map[string]bool{}
	pages, links := 0, 0
	for i := 0; i < len(refs); i++ {
		seen := map[retrieval.RelatedDocument]bool{}
		for start := 1; start != 0; {
			page, err := engine.ReadGitReference(q, refs[i], start, 120)
			require.NoError(t, err)
			require.NotEmpty(t, page.Text)
			require.True(t, page.NextStart == 0 || page.NextStart > start)
			start = page.NextStart
			pages++
			for _, path := range page.Related {
				if follow(refs[i], path) && !slices.Contains(refs, path) {
					refs = append(refs, path)
				}
			}
			for _, d := range page.Documents {
				if seen[d] {
					continue
				}
				seen[d] = true
				body, err := engine.ReadGitDocument(t.Context(), q, d.DocumentID, max(1, d.Start))
				require.NoError(t, err)
				require.Equal(t, d.Title, body.Title)
				require.NotEmpty(t, body.Passages)
				docs[d.DocumentID] = true
				links++
			}
		}
	}

	require.Greater(t, len(refs), roots)
	require.NotEmpty(t, docs)
	t.Logf("roots=%d linked references=%d pages=%d entries=%d originals=%d", roots, len(refs)-roots, pages, links, len(docs))
}

// Start from the active skill catalog and follow every published guide,
// including cycles between siblings. Registry navigation is tested below.
func TestPublishedNSAGSkillIndex(t *testing.T) {
	c := publishedPilot(t)(t)
	p, ok := catalog.Find(c.Products, "nsag")
	require.True(t, ok)
	for _, version := range []string{"", "7.0.21.27", "7.0.29.2"} {
		t.Run("version="+version, func(t *testing.T) {
			q := referenceScope(p, version)
			_, skills := c.Knowledge.GitWorkflow(q)
			require.NotEmpty(t, skills)
			var refs []string
			for _, s := range skills {
				refs = append(refs, s.Path)
			}
			verifyPublishedLinks(t, c.Knowledge, q, refs, func(_, path string) bool {
				return strings.HasPrefix(path, ".agents/skills/")
			})
		})
	}
}

// Check every document entry exposed by the installed module registry.
// The same document can have different visible sections across releases.
func TestPublishedNSAGModuleIndex(t *testing.T) {
	c := publishedPilot(t)(t)
	p, ok := catalog.Find(c.Products, "nsag")
	require.True(t, ok)
	for _, version := range []string{"", "7.0.x", "7.0.21.26", "7.0.21.27", "7.0.28.9", "7.0.28.10", "7.0.29.0", "7.0.29.1", "7.0.29.2"} {
		t.Run("version="+version, func(t *testing.T) {
			const registry = "00_产品事实/产品模块/_MODULE_REGISTRY.toml"
			verifyPublishedLinks(t, c.Knowledge, referenceScope(p, version), []string{registry}, func(source, path string) bool {
				if source != registry {
					return false
				}
				require.True(t, strings.HasSuffix(path, "/_FACTS.toml"))
				return true
			})
		})
	}
}

// Traverse only IDs granted by MCP. The inventory supplies a count for
// comparison, never a document ID for a read. An unlinked manual can still
// be reached by an ordinary search. No provider or live group is involved.
func TestPublishedNSAGOriginalNavigation(t *testing.T) {
	pilot := publishedPilot(t)
	for _, version := range []string{"", "7.0.21.27", "7.0.29.2"} {
		t.Run("version="+version, func(t *testing.T) {
			c := pilot(t)
			product, ok := catalog.Find(c.Products, "nsag")
			require.True(t, ok)
			q := referenceScope(product, version)
			// This product also has separately approved non-Git excerpts.
			// Count the same binding that provides the guide we will open.
			var gitKBs []string
			for _, kb := range q.AllowedKBs {
				one := q
				one.AllowedKBs = []string{kb}
				if _, err := c.Knowledge.GitReferences(one); err == nil {
					gitKBs = append(gitKBs, kb)
				}
			}
			require.Len(t, gitKBs, 1)
			q.AllowedKBs = gitKBs
			inventory, err := c.Knowledge.Browse(t.Context(), q, "document", "")
			require.NoError(t, err)
			require.NotEmpty(t, inventory)
			type page struct {
				ID       string `json:"document_id"`
				Title    string
				Next     int                         `json:"next_start"`
				Links    []retrieval.RelatedDocument `json:"related_documents"`
				Passages []struct {
					ID   string `json:"evidence_id"`
					Text string
				}
			}
			seen := map[string]string{}
			var queue []string
			add := func(id, title string) {
				require.NotEmpty(t, id)
				require.NotEmpty(t, title)
				if prior, ok := seen[id]; ok {
					require.Equal(t, prior, title)
					return
				}
				seen[id] = title
				queue = append(queue, id)
			}
			pages, parts, linked := 0, 0, 0
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.False(t, in.Repair)
				read := func(tool, key, name string) {
					for start := 1; start != 0; {
						raw := toolResult(t, in, tool, map[string]any{"product_id": "nsag", key: name, "start": start})
						var p page
						require.NoError(t, json.Unmarshal([]byte(raw), &p))
						if tool == "read_document" {
							require.Equal(t, name, p.ID)
							require.Equal(t, seen[name], p.Title)
							require.NotEmpty(t, p.Passages)
							for _, span := range p.Passages {
								require.True(t, strings.HasPrefix(span.ID, "ev_"))
								require.NotEmpty(t, span.Text)
							}
							pages++
							parts += len(p.Passages)
						} else {
							require.Empty(t, p.Passages)
						}
						for _, ref := range p.Links {
							add(ref.DocumentID, ref.Title)
						}
						require.True(t, p.Next == 0 || p.Next > start)
						start = p.Next
					}
				}
				visit := func() {
					for len(queue) > 0 {
						id := queue[0]
						queue = queue[1:]
						read("read_document", "document_id", id)
					}
				}
				read("read_product_reference", "path", "AGENTS.md")
				require.NotEmpty(t, queue)
				visit()
				linked = len(seen)
				raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "nginx容器部署 常用测试"})
				var res retrieval.Result
				require.NoError(t, json.Unmarshal([]byte(raw), &res))
				for _, hit := range append(res.Evidence, res.Leads...) {
					if hit.Readable {
						add(hit.DocumentID, hit.Title)
					}
				}
				visit()
				return ask("purpose", "请提供需要核实的具体场景。"), nil
			})
			s := open(t, c)
			receive(t, s, message("walk", "one", "NSAG "+version+" 现场支持有哪些排查方向？", 100))
			process(t, s)
			t.Logf("via_guide=%d with_search=%d pages=%d parts=%d scoped=%d", linked, len(seen), pages, parts, len(inventory))
			require.Positive(t, linked)
			require.Equal(t, len(inventory), parts, "review new unlinked originals or changes to the publication scope")
		})
	}
}

func TestSkillDocumentNeedsExplicitReadBeforeCitation(t *testing.T) {
	for _, r := range []struct{ path, prefix string }{
		{".agents/skills/nsag-check/SKILL.md", "../../../"},
		{"AGENTS.md", ""},
		{"10_现场支持/_素材/查证.md", "../../"},
		{"00_产品事实/认证/source-material/check.md", "../../../"},
	} {
		t.Run(r.path, func(t *testing.T) { checkReferenceDocument(t, r.path, r.prefix) })
	}
}

func checkReferenceDocument(t *testing.T, path, prefix string) {
	c := setup(t)
	c.ComposeGuidance, c.Products = true, pair(t)
	const original = "核对该节点实际使用的出接口。"
	scope := catalog.Scope{Include: []string{"7.0.29.2"}}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: scope}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{
		KBID: "kb", Scope: scope, GitReferences: map[string]string{path: "[登录](" + prefix + "00_产品事实/认证与登录.md#核对)"},
		Items: []retrieval.Item{{ID: "p1", DocumentID: "auth", GitPath: "00_产品事实/认证与登录.md", GitPart: 1,
			Title: "认证与登录", Approved: true, Scope: scope, Revision: "a", Content: original, Original: "## 核对\n" + original}},
	}}}})
	require.NoError(t, err)
	checked := false
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		args := map[string]any{"product_id": "nsag", "document_id": "auth"}
		read := func() string { return toolResult(t, in, "read_document", args) }
		if path == "AGENTS.md" {
			var prompt struct {
				Documents []retrieval.RelatedDocument `json:"product_guide_documents"`
			}
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
			require.Equal(t, []retrieval.RelatedDocument{{DocumentID: "auth", Title: "认证与登录", Start: 1, Anchor: "核对"}}, prompt.Documents)
			require.NotContains(t, in.Prompt, original)
			require.NotContains(t, in.Prompt, `"evidence_id"`)
			// The already delivered root guide authorizes opening its visible
			// original, but only a read returns the actual citation.
			args["product_id"] = "ca"
			require.Equal(t, "error", read())
			args["product_id"] = "nsag"
			args["start"] = prompt.Documents[0].Start
			body := read()
			require.Contains(t, body, original)
			require.Contains(t, body, `"evidence_id":"ev_`)
			checked = true
			return ask("purpose", "请提供实际检测结果。"), nil
		}
		require.Equal(t, "error", read())
		search := toolResult(t, in, "search_product_references", map[string]any{"product_id": "nsag", "query": "登录"})
		require.NotContains(t, search, "related_documents")
		require.Equal(t, "error", read())
		res := toolResult(t, in, "read_product_reference", map[string]any{"product_id": "nsag", "path": path})
		require.Contains(t, res, `"reference_only":true`)
		require.NotContains(t, res, "evidence_id")
		require.NotContains(t, res, original)
		var nav struct {
			Links []retrieval.RelatedDocument `json:"related_documents"`
		}
		require.NoError(t, json.Unmarshal([]byte(res), &nav))
		require.Equal(t, []retrieval.RelatedDocument{{DocumentID: "auth", Title: "认证与登录", Start: 1, Anchor: "核对"}}, nav.Links)
		for _, invalid := range []any{nil, 0, -1, 1.5, "invalid", "1", true} {
			args["start"] = invalid
			require.Equal(t, "error", read(), "invalid page must not grant an unrelated passage")
		}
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

func TestProductSkillCatalogSelectsObservedDevice(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Products = pair(t)
	c.Groups = map[string][]string{"room": {"nsag"}}
	paths := map[string]string{
		"7.0.29.2": ".agents/skills/nsag-network/SKILL.md",
		"7.0.29.3": ".agents/skills/nsag-check/SKILL.md",
	}
	var bindings []retrieval.Binding
	for _, version := range []string{"7.0.29.2", "7.0.29.3"} {
		scope := catalog.Scope{Include: []string{version}}
		ref := "kb-" + version
		c.Products[0].Resources = append(c.Products[0].Resources, catalog.Resource{Kind: "document", Ref: ref, Scope: scope})
		bindings = append(bindings, retrieval.Binding{
			KBID: ref, Scope: scope,
			GitReferences: map[string]string{
				"AGENTS.md":    "查证 " + version,
				paths[version]: "检测步骤 " + version,
			},
			Items: []retrieval.Item{{ID: ref, DocumentID: ref, Title: "检测", Content: "核对源地址", Original: "核对源地址",
				Approved: true, Revision: "1", Scope: scope, GitPath: "00_产品事实/检测.md"}},
		})
	}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: bindings}})
	require.NoError(t, err)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var prompt struct{ Observations catalog.Observations }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
		require.Len(t, prompt.Observations, 2)
		require.NotContains(t, in.Prompt, "product_skills")

		raw, status := toolRPC(t, in.MCP, in.MCP.Token, "tools/list", nil)
		require.Equal(t, 200, status)
		var list struct{ Result mcp.ListToolsResult }
		require.NoError(t, json.Unmarshal([]byte(raw), &list))
		i := slices.IndexFunc(list.Result.Tools, func(tool mcp.Tool) bool { return tool.Name == "get_product" })
		require.NotEqual(t, -1, i)
		schema := list.Result.Tools[i].InputSchema
		require.Equal(t, []string{"product_id"}, schema.Required)
		for _, field := range []string{"object_ref", "version_role", "evidence_refs"} {
			require.Contains(t, schema.Properties, field)
		}
		for _, args := range []map[string]any{
			{"product_id": "nsag"},
			{"product_id": "nsag", "object_ref": "unknown"},
			{"product_id": "nsag", "evidence_refs": []string{prompt.Observations[0].Source}},
			{"product_id": "nsag", "object_ref": prompt.Observations[0].ObjectRef, "version_role": "target"},
			{"product_id": "nsag", "object_ref": prompt.Observations[0].ObjectRef, "version": prompt.Observations[1].Version},
		} {
			info := toolResult(t, in, "get_product", args)
			require.Contains(t, info, `"id":"nsag"`)
			require.NotContains(t, info, "product_skills")
			require.NotContains(t, info, "product_guide")
			require.Contains(t, info, "object_ref")
		}
		for i, observation := range prompt.Observations {
			args := map[string]any{"product_id": "nsag", "object_ref": observation.ObjectRef,
				"version_role": observation.Role, "evidence_refs": []string{observation.Source}}
			info := toolResult(t, in, "get_product", args)
			require.Contains(t, info, "查证 "+observation.Version)
			var directory struct {
				Skills []retrieval.SkillInfo `json:"product_skills"`
			}
			require.NoError(t, json.Unmarshal([]byte(info), &directory))
			require.Len(t, directory.Skills, 1)
			require.Equal(t, paths[observation.Version], directory.Skills[0].Path)
			args["path"] = directory.Skills[0].Path
			require.Contains(t, toolResult(t, in, "read_product_reference", args), "检测步骤 "+observation.Version)
			args["object_ref"] = prompt.Observations[1-i].ObjectRef
			require.Equal(t, "error", toolResult(t, in, "read_product_reference", args))
		}
		return ask("time", "什么时候发生？"), nil
	})
	s := open(t, c)
	receive(t, s, message("pair", "member", "两台 NSAG 主机 7.0.29.2，备机 7.0.29.3，网络检测异常", 100))
	process(t, s)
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
		for _, params := range []map[string]any{
			{"path": []string{".agents/skills"}, "query": "NETMAN"},
			{"path": "private-note", "query": "NETMAN"},
			{"path": ".agents/skills", "query": "re:["},
		} {
			params["product_id"] = "nsag"
			require.Equal(t, "error", toolResult(t, in, "search_product_references", params))
		}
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
	var invalid []string
	for _, d := range trace {
		if d.Stage == "reference_search" && strings.HasPrefix(d.Outcome, "invalid_") {
			invalid = append(invalid, d.Outcome)
		}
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
	require.Equal(t, []string{"invalid_path", "invalid_path", "invalid_query"}, invalid)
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

// The real product guide points to the architecture originals. The runtime
// can open the scoped document without an additional AGENTS.md tool call.
func TestPublishedNSAGGuideDirectNavigation(t *testing.T) {
	c := publishedPilot(t)(t)
	checked := false
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var prompt struct {
			Documents  []retrieval.RelatedDocument `json:"product_guide_documents"`
			References []string                    `json:"product_guide_references"`
			Skills     []retrieval.SkillInfo       `json:"product_skills"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
		require.Len(t, prompt.Skills, 7)
		require.Contains(t, prompt.References, "00_产品事实/产品模块/_MODULE_REGISTRY.toml")
		i := slices.IndexFunc(prompt.Documents, func(d retrieval.RelatedDocument) bool {
			return strings.Contains(d.Title, "业务链路") || strings.Contains(d.Title, "BUSINESS_FLOWS")
		})
		require.NotEqual(t, -1, i, "product guide should expose the published business flow")
		doc := prompt.Documents[i]
		args := map[string]any{"product_id": "nsag", "document_id": doc.DocumentID}
		if doc.Start > 0 {
			args["start"] = doc.Start
		}
		body := toolResult(t, in, "read_document", args)
		require.Contains(t, body, `"evidence_id":"ev_`)
		checked = true
		t.Logf("skills=%d guide documents=%d reference links=%d direct original readable", len(prompt.Skills), len(prompt.Documents), len(prompt.References))
		return ask("purpose", "请提供具体业务类型。"), nil
	})
	s := open(t, c)
	receive(t, s, message("guide-nav", "one", "NSAG 7.0.29.2，想了解产品架构和浏览器 HTTP 反向代理请求经过的模块。", 100))
	process(t, s)
	require.True(t, checked)
}
