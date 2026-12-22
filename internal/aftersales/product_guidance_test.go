package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// Unlike routing markers, published Git originals must survive composition,
// attribution and repeat delivery. These two short manuals are test fixtures.
func TestIndependentProductOriginals(t *testing.T) {
	const question = "请分别看看 NSAG 登录超时和 AISG 转发 502。"
	const login = "请记录登录超时发生时间和浏览器的完整提示。"
	const proxy = "请核对转发请求的响应状态与上游访问日志。"
	const nsag = "**NSAG 登录超时**\n\n" + login
	const aisg = "**AISG：转发 502**\n\n" + proxy
	const a1 = nsag + "〔nsag · 登录核对〕"
	const a2 = aisg + "〔aisg · 转发核对〕"
	for _, tc := range []struct{ name, input, want string }{
		{"both", question, a1 + "\n\n" + a2},
		{"alias-first", "请分别看看 AISG706 转发 502 和 NSAG 7.0.29.2 登录超时。", a2 + "\n\n" + a1},
		{"mixed", question, ""},
		{"duplicate", question, ""},
		{"search-only", question, ""},
		{"wrong-alias", question, ""},
		{"wrong-code", question, ""},
		{"unsupported-403", "请分别看看 NSAG 登录返回 403 和 AISG 转发 502。", ""},
		{"question-403", question, ""},
		{"partial", question, a1 + "\n\nAISG 的问题本轮尚未核实，请单独追问。"},
		{"second-only", question, a2 + "\n\nNSAG 的问题本轮尚未核实，请单独追问。"},
		{"mislabelled", question, ""},
		{"partial-shared", "请分别看看 NSAG 和 AISG 转发 502。", ""},
		{"borrowed", question, ""},
		{"label-only", question, ""},
		{"wrong-version", "请分别看看 NSAG 7.0.29.2 登录超时和 AISG 转发 502。", ""},
		{"joint", "NSAG 登录超时和 AISG 转发 502 是同一个问题吗？", ""},
		{"shared", "请分别看看 NSAG 和 AISG 转发 502。", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := demoFixture(t, "", nil)
			cfg.Clock = func() time.Time { return time.UnixMilli(1000) }
			all := retrieval.Scope{All: true}
			var products []retrieval.Product
			for _, doc := range []struct{ id, title, text string }{
				{"nsag", "登录核对", "NSAG " + login}, {"aisg", "转发核对", "AISG " + proxy},
			} {
				products = append(products, retrieval.Product{ID: doc.id, Name: strings.ToUpper(doc.id), Enabled: true,
					Bindings: []retrieval.Binding{{KBID: "fixture-" + doc.id, Scope: all, Items: []retrieval.Item{{
						ID: doc.id + "-1", DocumentID: doc.id + "-check", Title: doc.title, Content: doc.text, Original: doc.text,
						GitPath: doc.id + ".md", GitPart: 1, Approved: true, Scope: all, Revision: "1",
					}}}}})
			}
			var err error
			cfg.Knowledge, err = retrieval.New(products)
			require.NoError(t, err)
			var accepted [][]string
			cfg.Observe = func(d a.Diagnostic) {
				if d.Stage == "guidance" && d.Outcome == "accepted" {
					accepted = append(accepted, d.Sources)
				}
			}
			calls := 0
			cfg.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.False(t, in.Repair)
				var prompt struct {
					Questions []struct {
						ID string `json:"product_id"`
					} `json:"product_questions"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
				if tc.name == "joint" || tc.name == "shared" || tc.name == "partial-shared" {
					require.Empty(t, prompt.Questions)
				} else {
					require.Len(t, prompt.Questions, 2)
					require.Equal(t, tc.name == "alias-first", prompt.Questions[0].ID == "aisg")
				}
				openGuide := func(product, query, text string) codex.AnswerItem {
					var hits retrieval.Result
					require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_product_knowledge",
						map[string]any{"product_id": product, "query": query})), &hits))
					require.Len(t, hits.Evidence, 1)
					hit := hits.Evidence[0]
					require.True(t, hit.Readable)
					id := hit.ID
					if tc.name != "search-only" || product == "nsag" {
						var page struct {
							Passages []struct {
								ID string `json:"evidence_id"`
							}
						}
						require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "read_document",
							map[string]any{"product_id": product, "document_id": hit.DocumentID, "start": 1})), &page))
						require.Len(t, page.Passages, 1)
						id = page.Passages[0].ID
					}
					return codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: []string{id}}
				}
				x := openGuide("nsag", "登录超时", nsag)
				y := openGuide("aisg", "转发请求", aisg)
				switch tc.name {
				case "both":
					y.Text += "见下图。"
				case "mixed":
					y.EvidenceIDs = append(y.EvidenceIDs, x.EvidenceIDs...)
				case "duplicate":
					y.EvidenceIDs = append(y.EvidenceIDs, y.EvidenceIDs...)
				case "wrong-alias":
					x.Text += "请一并核对 AISG706。"
				case "wrong-code":
					x.Text += "请核对报错 502。"
				case "unsupported-403":
					x.Text += "HTTP 403 说明是后端接口拒绝。"
				case "question-403":
					return ask("time", "NSAG 的 HTTP 403 说明是后端接口拒绝。请补充发生时间。"), nil
				case "partial", "partial-shared", "mislabelled", "second-only":
					if tc.name == "second-only" {
						x = y
					}
					if tc.name == "mislabelled" {
						x.Text = aisg
					}
					return codex.Result{ThreadID: "thread", AnswerItems: []codex.AnswerItem{x}, Escalations: []json.RawMessage{}}, nil
				case "borrowed":
					y.Text += "同上。"
				case "label-only":
					x.Text = "**NSAG 现场核查**\n\n" + proxy
				case "wrong-version":
					y.Text += "请核对 7.0.29.2。"
				}
				return codex.Result{ThreadID: "thread", AnswerItems: []codex.AnswerItem{y, x}, Escalations: []json.RawMessage{}}, nil
			})
			s := open(t, cfg)
			send := func(id, text string, ts int64) a.Delivery {
				receive(t, s, message(id, "user", text, ts))
				process(t, s)
				d := deliver(t, s, "sent")
				none(t, s)
				return d
			}
			d := send("input", tc.input, 100)
			if tc.want == "" {
				require.NotEmpty(t, d.Text)
				if tc.name == "partial-shared" || tc.name == "shared" {
					require.Contains(t, d.Text, "NSAG 和 AISG")
					require.Contains(t, d.Text, "各自")
				}
				require.NotContains(t, d.Text, "后端接口拒绝")
				if tc.name == "question-403" {
					require.Contains(t, d.Text, "请求")
				}
				require.NotContains(t, d.Text, "〔")
				require.NotContains(t, d.Text, proxy)
				require.Empty(t, accepted)
				return
			}
			require.Equal(t, tc.want, d.Text)
			require.True(t, d.Composed)
			require.Nil(t, d.Link)
			require.Len(t, accepted, 1)
			require.Len(t, accepted[0], strings.Count(tc.want, "〔"))
			require.Empty(t, d.AtUserIDs)
			require.Equal(t, tc.want, send("repeat", "再发一次", 1100).Text)
			require.Equal(t, 1, calls)
		})
	}
}
