package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestIndependentProductFollowup(t *testing.T) {
	const first = "请分别看看：AISG 出现配置错误。NSAG 管理页打不开。"
	const errPrompt = "请补充 AISG 的完整错误提示。"
	const timePrompt = "请补充 NSAG 报错发生时间。"
	const passage = "请核对管理页面的访问时间和浏览器响应状态，确认实际请求是否到达网关。"
	for _, tc := range []struct {
		name, field, question, answer string
		resume                        bool
	}{
		{"error", "error", errPrompt, "报错 E201", true},
		{"code", "error", errPrompt, "E201", true},
		{"named-error", "error", errPrompt, "AISG：报错 E201。", true},
		{"time", "time", timePrompt, "今天上午十点", true},
		{"named-time", "time", timePrompt, "NSAG 今天上午十点。", true},
		{"wrong-quote", "error", errPrompt, "报错 E201", false},
		{"correct-quote", "error", errPrompt, "报错 E201", true},
		{"other-user", "error", errPrompt, "E201", false},
		{"clear", "time", timePrompt, "今天上午十点", false},
		{"restart", "time", timePrompt, "今天上午十点", true},
		{"error-on-other-product", "error", "请补充 NSAG 的错误码。", "HTTP 502", true},
		{"status", "error", errPrompt, "报错 502", true},
		{"ambiguous-number", "error", errPrompt, "502", false},
		{"mixed", "error", errPrompt, "AISG 和 NSAG 都报错 E201", false},
		{"new-action", "error", errPrompt, "报错 E201。请转研发。", false},
		{"unclear", "error", "请补充完整错误提示。", "报错 E201", false},
		{"wrong-field", "error", "请补充 AISG 报错发生时间。", "报错 E201", false},
		{"version", "version", "请补充 AISG 的完整安装版本。", "7.0.6", true},
		{"named-version", "product_version", "请补充 AISG 的完整安装版本。", "AISG 7.0.6。", true},
		{"guard-anonymous", "version", "请补充完整安装版本。", "", false},
		{"guard-client", "version", "请补充 AISG 客户端版本。", "", false},
		{"guard-target", "version", "请补充 AISG 目标版本。", "", false},
		{"guard-unopened", "version", "请补充 AISG 的完整安装版本。", "", false},
		{"handoff", "error", errPrompt, "报错 E201", true},
		{"time-instead", "error", errPrompt, "今天上午十点", false},
		{"code-instead", "time", timePrompt, "E201", false},
		{"other-product", "error", errPrompt, "NSAG 报错 E201", false},
		{"new-topic", "error", errPrompt, "另一个问题，报错 E201", false},
		{"new-report", "error", errPrompt, "新装的客户端报错 E201", false},
		{"expired", "time", timePrompt, "今天上午十点", false},
		{"unknown", "time", timePrompt, "今天上午十点", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode := ""
			if tc.name == "handoff" {
				mode = "escalate"
			}
			c := demoFixture(t, mode, nil)
			now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
			c.Clock = func() time.Time { return now }
			failed, answered := "aisg", "nsag"
			pending, done := "AISG 出现配置错误", "NSAG 管理页打不开"
			if strings.Contains(tc.question, "NSAG") {
				failed, answered, pending, done = answered, failed, done, pending
			}
			// Only one product has a published document. The other search fails.
			all := retrieval.Scope{All: true}
			var err error
			c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: answered, Name: strings.ToUpper(answered), Enabled: true,
				Bindings: []retrieval.Binding{{KBID: "fixture-" + answered, Scope: all, Items: []retrieval.Item{{
					ID: "doc-1", DocumentID: "check", Title: "访问核对", Content: passage, Original: passage,
					GitPath: "guide.md", GitPart: 1, Approved: true, Scope: all, Revision: "1",
				}}}}}})
			require.NoError(t, err)
			calls := 0
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.False(t, in.Repair)
				if calls == 1 {
					search := func(id string) string {
						return toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": id, "query": "浏览器响应状态"})
					}
					require.Equal(t, "error", search(failed))
					var hits retrieval.Result
					require.NoError(t, json.Unmarshal([]byte(search(answered)), &hits))
					require.Len(t, hits.Evidence, 1)
					id := hits.Evidence[0].ID
					if tc.name != "guard-unopened" {
						var page struct {
							Passages []struct {
								ID string `json:"evidence_id"`
							} `json:"passages"`
						}
						require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "read_document", map[string]any{"product_id": answered, "document_id": hits.Evidence[0].DocumentID})), &page))
						require.Len(t, page.Passages, 1)
						id = page.Passages[0].ID
					}
					r := guide(id)
					r.AnswerItems[0].Text = "**" + passage + "**"
					r.AnswerItems = append(r.AnswerItems, ask(tc.field, tc.question).AnswerItems...)
					return r, nil
				}
				require.Empty(t, in.ThreadID)
				var prompt struct {
					Previous *struct{ Original string } `json:"previous_case"`
					Site     catalog.Observations       `json:"observations"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
				require.NotContains(t, in.Prompt, passage)
				require.NotContains(t, in.Prompt, done)
				if tc.resume {
					require.NotNil(t, prompt.Previous)
					require.Equal(t, pending, prompt.Previous.Original)
					require.Len(t, prompt.Site, 1)
					require.Equal(t, failed, prompt.Site[0].ProductID)
					if tc.field == "version" || tc.field == "product_version" {
						require.Equal(t, "7.0.6", prompt.Site[0].Version)
					}
					if tc.name == "handoff" {
						require.Equal(t, "error", toolResult(t, in, "escalate", map[string]any{
							"product_id": answered, "reason": "未解决", "summary": "异常", "pending": []string{"核实原因"},
						}))
						return final(t, decision(register(t, in, failed, ""))), nil
					}
				} else {
					require.Nil(t, prompt.Previous)
				}
				return ask("purpose", "请说明具体用途。"), nil
			})
			s := open(t, c)
			receive(t, s, message("both", "me", first, now.UnixMilli()))
			process(t, s)
			status := "sent"
			if tc.name == "unknown" {
				status = "unknown"
			}
			out := deliver(t, s, status)
			if strings.HasPrefix(tc.name, "guard-") {
				require.NotContains(t, out.Text, passage)
				require.NotContains(t, out.Text, "〔")
				require.Empty(t, out.AtUserIDs)
				return
			}
			require.Contains(t, out.Text, passage)
			require.Contains(t, out.Text, strings.ToUpper(failed)+" 资料暂不可用")
			require.Contains(t, out.Text, tc.question)
			require.Empty(t, out.AtUserIDs)
			now = now.Add(time.Minute)
			if tc.name == "expired" {
				now = now.Add(10 * time.Minute)
			}
			m := message("follow", "me", tc.answer, now.UnixMilli())
			switch tc.name {
			case "wrong-quote", "correct-quote":
				m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "out-both"
				if tc.name == "wrong-quote" {
					m.QuotedID = "out-old"
				}
			case "other-user":
				m.UserID = "someone"
			case "clear":
				receive(t, s, message("reset", "me", "/clear", now.UnixMilli()-1))
				deliver(t, s, "sent")
			case "restart":
				s = open(t, c)
			}
			receive(t, s, m)
			process(t, s)
			reply := deliver(t, s, "sent")
			if tc.name == "handoff" {
				require.Equal(t, []string{"b"}, reply.AtUserIDs)
				require.NotContains(t, reply.Text, done)
			} else {
				require.Empty(t, reply.AtUserIDs)
			}
			none(t, s)
			require.Equal(t, 2, calls)
		})
	}
}
