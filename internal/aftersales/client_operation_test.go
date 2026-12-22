package aftersales_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/clientkb"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestClientOperationChecksOriginalPages(t *testing.T) {
	const lead = "以下操作仅限已确认的维护窗口。\n"
	const step = "1. 重启服务。"
	const bare = "请重启服务。"
	const guarded = "以下操作仅限已确认的维护窗口：\n- 请重启服务。"
	for _, tc := range []struct {
		name, tail, head, answer string
		pages                    []int
		allow                    bool
	}{
		{"prohibition on preceding page", "请勿", "重启服务。", bare, []int{2}, false},
		{"condition on following page", "重启服务", "前必须确认维护窗口。", bare, []int{1}, false},
		{"condition omitted in reverse order", lead, step, bare, []int{2, 1}, false},
		{"condition cited in reverse order", lead, step, guarded, []int{2, 1}, true},
		{"uncited condition", lead, step, guarded, []int{2}, false},
		{"independent step", "查看日志。\n", step, bare, []int{2}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prefix = "仅前页可见。核对诊断日志。"
			const suffix = "\n核对诊断日志。仅后页可见。"
			pad := 1600 - utf8.RuneCountInString(prefix+"。\n"+tc.tail)
			body := prefix + strings.Repeat("甲", pad) + "。\n" + tc.tail + tc.head + suffix
			path := filepath.Join(t.TempDir(), "tmp-20261220-client-operation.sqlite")
			db, err := sql.Open("sqlite3", path)
			require.NoError(t, err)
			_, err = db.Exec("CREATE TABLE entries (id TEXT PRIMARY KEY, product TEXT, kind TEXT, title TEXT, body TEXT)")
			require.NoError(t, err)
			_, err = db.Exec("INSERT INTO entries VALUES('aaaaaaaaaaaaaaaaaaaaaaaa','sslclient','support','客户端服务检查',?)", body)
			require.NoError(t, err)
			require.NoError(t, db.Close())
			require.NoError(t, os.Chmod(path, 0400))
			store, err := clientkb.Open(path)
			require.NoError(t, err)
			defer store.Close()

			c := scopedClient(t)
			c.ClientKnowledge = store
			var outcomes []string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "guidance" {
					outcomes = append(outcomes, d.Outcome)
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if in.Repair {
					return codex.Result{}, codex.ErrResult
				}
				raw := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "client": "sslclient", "query": "重启服务"})
				var hits []clientkb.Hit
				require.NoError(t, json.Unmarshal([]byte(raw), &hits))
				require.Len(t, hits, 1)
				var ids []string
				for _, part := range tc.pages {
					raw := toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": "sslclient", "id": hits[0].ID, "start": part})
					if part == 1 {
						require.NotContains(t, raw, "previous_start")
						require.NotContains(t, raw, "仅后页可见")
					} else {
						require.Contains(t, raw, `"previous_start":1`)
						require.NotContains(t, raw, "仅前页可见")
					}
					var doc struct {
						ID string `json:"evidence_id"`
					}
					require.NoError(t, json.Unmarshal([]byte(raw), &doc))
					require.NotEmpty(t, doc.ID)
					ids = append(ids, doc.ID)
				}
				r := guide(ids[0])
				r.AnswerItems[0].EvidenceIDs = ids
				r.AnswerItems[0].Text = "**核对诊断日志。**\n\n" + tc.answer
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("client", "one", "NSAG 7.0.29.2 SSLClient 如何排查？", 100))
			process(t, s)
			reply := deliver(t, s, "sent")
			require.Equal(t, tc.allow, reply.Composed, "%s %v", reply.Text, outcomes)
			if !tc.allow {
				require.Contains(t, outcomes, "unsafe_operation")
			}
			require.Equal(t, tc.allow, strings.Contains(reply.Text, "重启服务"))
		})
	}
}
