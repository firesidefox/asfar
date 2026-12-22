package aftersales_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedNSAGDocumentSections(t *testing.T) {
	c := publishedPilot(t)(t)
	const question = "NSAG 7.0.29.2 反向代理资源的后端连接与请求头怎么核对？"
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_product_knowledge",
			map[string]any{"product_id": "nsag", "query": "HTTP反向代理资源配置项"})), &hits))
		var id string
		for _, hit := range append(hits.Evidence, hits.Leads...) {
			if hit.Title == "HTTP反向代理资源配置项.md" && hit.Readable {
				id = hit.DocumentID
				break
			}
		}
		require.NotEmpty(t, id)
		type page struct {
			ID       string                      `json:"document_id"`
			Sections []retrieval.DocumentSection `json:"section_links"`
			Passages []struct {
				ID   string `json:"evidence_id"`
				Text string
			}
		}
		read := func(start int) page {
			var p page
			require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "read_document",
				map[string]any{"product_id": "nsag", "document_id": id, "start": start})), &p))
			require.Equal(t, id, p.ID)
			require.NotEmpty(t, p.Passages)
			return p
		}
		first := read(1)
		for _, tc := range []struct{ anchor, heading string }{
			{"后端连接与请求头", "后端连接与请求头"},
			{"single-resource-portal-sso-modes", "三种模式选型与版本边界"},
		} {
			i := slices.IndexFunc(first.Sections, func(s retrieval.DocumentSection) bool { return s.Anchor == tc.anchor })
			require.NotEqual(t, -1, i, "missing %s", tc.anchor)
			start := first.Sections[i].Start
			require.Greater(t, start, len(first.Passages))
			target := read(start)
			t.Logf("section %s -> %d (first page %d)", tc.anchor, start, len(first.Passages))
			require.Regexp(t, "^ev_[0-9]{15}$", target.Passages[0].ID)
			require.NotContains(t, first.Passages, target.Passages[0])
			require.Contains(t, target.Passages[0].Text, tc.heading)
		}
		return ask("fault_time", "请说明发生时间。"), nil
	})
	s := open(t, c)
	receive(t, s, message("section", "operator", question, c.Clock().UnixMilli()+1))
	process(t, s)
	deliver(t, s, "sent")
}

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

// The full question and the short search refer to the same incident. Resolve
// the second hit from the published ranking, never from a guessed part number.
func TestPublishedNSAGDistantDocumentEntry(t *testing.T) {
	pilot := publishedPilot(t)
	const full = "双机提示心跳超时，两台网关如何检查彼此的心跳链路？"
	const heartbeat = "NSAG 7.0.29.2，" + full
	const short = "双机热备心跳断开"
	const backend = "NSAG 7.0.29.2，主机对后端资源进行网络检测时 ping 不通，备机能 ping 通，怎么排查？"
	const switches = "双机切换异常.md"
	type entry struct {
		retrieval.Evidence
		Additional []int `json:"additional_starts"`
	}
	for _, tc := range []struct{ name, message, query, title string }{
		{"full", heartbeat, full, "双机与高可用.md"},
		{"direct", heartbeat, "主备心跳 IP 互通", switches},
		{"short", heartbeat, short, switches},
		{"backend", backend, short, switches},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pilot(t)
			raw, err := c.Knowledge.Search(t.Context(), retrieval.Query{ProductID: "nsag", Version: "7.0.29.2",
				VersionRole: "current", Purpose: "answer", Query: tc.query, OriginalQuestion: tc.message})
			require.NoError(t, err)
			var ranked []int
			for _, h := range raw.Evidence {
				if h.Readable && h.Title == tc.title {
					ranked = append(ranked, h.MatchStart)
				}
			}
			require.NotEmpty(t, ranked)
			var called bool
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				called = true
				require.False(t, in.Repair)
				var hits struct {
					Version  string
					Evidence []entry
					Leads    []entry
				}
				require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_product_knowledge",
					map[string]any{"product_id": "nsag", "query": tc.query})), &hits))
				require.Equal(t, "7.0.29.2", hits.Version)
				var matches []entry
				for _, h := range hits.Evidence {
					if h.Title == tc.title {
						matches = append(matches, h)
					}
				}
				if tc.message == backend {
					// The backend filter may omit the entire document. Neither
					// evidence nor leads may point at the peer-only passage.
					require.GreaterOrEqual(t, len(ranked), 2)
					for _, h := range append(matches, hits.Leads...) {
						if h.Title == tc.title {
							require.NotEqual(t, ranked[1], h.MatchStart)
							require.NotContains(t, h.Additional, ranked[1])
						}
					}
					t.Logf("backend excluded heartbeat part=%d", ranked[1])
					return ask("fault_time", "请补充发生时间。"), nil
				}
				require.Len(t, matches, 1)
				hit := matches[0]
				require.True(t, hit.Readable)
				require.Regexp(t, "^ev_[0-9]{15}$", hit.ID)
				require.False(t, slices.ContainsFunc(hits.Leads, func(h entry) bool { return h.DocumentID == hit.DocumentID }))
				t.Logf("published parts=%v primary=%d additional=%v", ranked, hit.MatchStart, hit.Additional)
				require.Equal(t, ranked[0], hit.MatchStart)
				read := func(start int) bool {
					var page struct {
						Passages []struct {
							ID   string `json:"evidence_id"`
							Text string
						}
					}
					require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "read_document",
						map[string]any{"product_id": "nsag", "document_id": hit.DocumentID, "start": start})), &page))
					require.NotEmpty(t, page.Passages)
					for i, p := range page.Passages {
						if tc.title == switches && strings.Contains(p.Text, "对端心跳IP") && strings.Contains(p.Text, "心跳 IP 互通") ||
							tc.title != switches && strings.Contains(p.Text, "ip route get <对端心跳IP>") && strings.Contains(p.Text, "ping -c") {
							require.Regexp(t, "^ev_[0-9]{15}$", p.ID)
							if start != hit.MatchStart {
								require.NotEqual(t, hit.ID, p.ID)
							}
							t.Logf("read start=%d anchor part=%d", start, start+i)
							return true
						}
					}
					t.Logf("read start=%d passages=%d no heartbeat anchor", start, len(page.Passages))
					return false
				}
				found := read(hit.MatchStart)
				if tc.query == short {
					require.False(t, found)
					require.GreaterOrEqual(t, len(ranked), 2)
					require.Less(t, ranked[1]+1, hit.MatchStart)
					require.Equal(t, []int{ranked[1]}, hit.Additional)
					found = read(hit.Additional[0])
				}
				require.True(t, found)
				return ask("fault_time", "请补充发生时间。"), nil
			})
			s := open(t, c)
			receive(t, s, message("entry", "operator", tc.message, c.Clock().UnixMilli()+1))
			process(t, s)
			require.True(t, called)
		})
	}
}
