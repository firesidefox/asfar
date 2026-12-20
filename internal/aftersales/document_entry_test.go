package aftersales_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// Compare the service's first read with the published B10 backend anchor.
// A hit in the raw rank list, a search overlap or a later read is not a
// substitute for an original in the first page opened from the MCP result.
func TestPublishedNSAGDocumentEntry(t *testing.T) {
	pilot := publishedPilot(t)
	const question = "NSAG 7.0.29.2 反向代理报 502，客户端直连后端正常。应该从哪台网关核对后端地址、端口和网络路径？"
	const title = "反向代理502与后端连接检查"
	anchor := func(text string) bool {
		return strings.Contains(text, "实际处理请求的网关") && strings.Contains(text, "后端地址") &&
			strings.Contains(text, "端口") && strings.Contains(text, "网络路径")
	}
	for _, tc := range []struct{ name, query, version string }{
		{"direct", "后端连接被拒绝", "7.0.29.2"},
		{"contrast", "后端 502 直连正常", "7.0.29.2"},
		{"unknown-version", "后端 502 直连正常", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pilot(t)
			// Identify the approved document independently of the tool call.
			// A known document ID alone must not authorize a versionless read.
			raw, err := c.Knowledge.Search(t.Context(), retrieval.Query{ProductID: "nsag", Version: "7.0.29.2",
				VersionRole: "current", Purpose: "answer", Query: tc.query, OriginalQuestion: question})
			require.NoError(t, err)
			i := slices.IndexFunc(raw.Evidence, func(h retrieval.Evidence) bool {
				return h.Readable && strings.Contains(h.Title, title) && anchor(h.Excerpt)
			})
			require.GreaterOrEqual(t, i, 0)
			target := raw.Evidence[i]
			t.Logf("published anchor rank=%d part=%d", i+1, target.MatchStart)
			var called bool
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				called = true
				require.False(t, in.Repair)
				var hits retrieval.Result
				require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_product_knowledge",
					map[string]any{"product_id": "nsag", "query": tc.query})), &hits))
				require.Equal(t, tc.version, hits.Version)
				sameDocument := func(h retrieval.Evidence) bool { return h.DocumentID == target.DocumentID }
				if tc.version == "" {
					require.False(t, slices.ContainsFunc(hits.Evidence, sameDocument))
					require.False(t, slices.ContainsFunc(hits.Leads, sameDocument))
					require.Equal(t, "error", toolResult(t, in, "read_document",
						map[string]any{"product_id": "nsag", "document_id": target.DocumentID, "start": target.MatchStart}))
					return ask("version", "请补充设备当前安装的完整版本号。"), nil
				}
				index := slices.IndexFunc(hits.Evidence, sameDocument)
				require.GreaterOrEqual(t, index, 0)
				hit := hits.Evidence[index]
				require.True(t, hit.Readable)
				require.Positive(t, hit.MatchStart)
				t.Logf("MCP rank=%d part=%d anchor in excerpt=%t", index+1, hit.MatchStart, anchor(hit.Excerpt))
				read := func(start int) (bool, int) {
					var page struct {
						Previous int `json:"previous_start"`
						Passages []struct {
							ID   string `json:"evidence_id"`
							Text string
						}
					}
					require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "read_document",
						map[string]any{"product_id": "nsag", "document_id": hit.DocumentID, "start": start})), &page))
					require.NotEmpty(t, page.Passages)
					t.Logf("read start=%d passages=%d previous=%d", start, len(page.Passages), page.Previous)
					for i, p := range page.Passages {
						if anchor(p.Text) {
							require.Regexp(t, "^ev_[0-9]{15}$", p.ID)
							t.Logf("opened anchor at page offset=%d", i)
							return true, page.Previous
						}
					}
					return false, page.Previous
				}
				firstRead, prev := read(hit.MatchStart)
				if !firstRead && prev > 0 {
					found, _ := read(prev)
					t.Logf("previous confirms anchor=%t", found)
				}
				require.True(t, firstRead, "the first opened page lacks the backend verification procedure")
				return ask("fault_time", "请补充发生时间。"), nil
			})
			s := open(t, c)
			receive(t, s, message("entry", "operator", strings.Replace(question, "7.0.29.2", tc.version, 1), c.Clock().UnixMilli()+1))
			process(t, s)
			require.True(t, called)
		})
	}
}
