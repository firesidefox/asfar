package aftersales_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestNSAGReplayRecordsOnlyDeliveredLinkDigest(t *testing.T) {
	all := retrieval.Scope{All: true}
	const excerpt = "升级路线与资料用于查询升级包。[《升级路线与资料》](【已隐藏】"
	kb, err := retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{
			{ID: "doc", DocumentID: "list", Title: "升级手册", Original: excerpt, Content: excerpt, GitPath: "list.md", Approved: true, Revision: "r1", Scope: all},
		}}}}})
	require.NoError(t, err)
	good := approvedLink()
	stale := good
	stale.Revision = "r2"
	for _, tc := range []struct {
		name    string
		links   []a.PublishedLink
		outcome string
	}{
		{"disabled", nil, ""},
		{"matched", []a.PublishedLink{stale, good}, "attached"},
		{"stale", []a.PublishedLink{stale}, "absent"},
		{"limit", []a.PublishedLink{good}, "absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Knowledge = kb
			c.ReplyLinks = tc.links
			c.ValidateDelivery = func(d a.Delivery) error {
				if tc.name == "limit" && d.Link != nil {
					return errors.New("message limit")
				}
				return nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.NotContains(t, in.Prompt, good.URL)
				raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "升级路线与资料"})
				require.NotContains(t, raw, good.URL)
				var hits retrieval.Result
				require.NoError(t, json.Unmarshal([]byte(raw), &hits))
				require.NotEmpty(t, hits.Evidence)
				r := guide(hits.Evidence[0].ID)
				r.AnswerItems[0].Text = "**升级路线与资料用于查询升级包。**"
				return r, nil
			})
			var out bytes.Buffer
			replayNSAG(t, c, []nsagTurn{{replayRef: replayRef{Index: 1}, User: "升级路线的链接发我"}}, &out)
			require.NotContains(t, out.String(), good.URL)
			var row struct {
				Snapshot string
				Trace    []a.Diagnostic
			}
			require.NoError(t, json.Unmarshal(out.Bytes(), &row))
			base := c.Snapshot + "/replay-deadline-v2/" + a.GuidanceRevision
			if tc.outcome == "" {
				require.Equal(t, base, row.Snapshot)
				require.NotContains(t, out.String(), "published_link")
				return
			}
			canonical, err := json.Marshal(tc.links)
			require.NoError(t, err)
			require.Equal(t, base+fmt.Sprintf("/links/%x", sha256.Sum256(canonical)), row.Snapshot)
			require.GreaterOrEqual(t, len(row.Trace), 3)
			last := row.Trace[len(row.Trace)-3:]
			require.Equal(t, "execute", last[0].Stage)
			require.Equal(t, "published_link", last[1].Stage)
			require.Equal(t, tc.outcome, last[1].Outcome)
			require.Equal(t, "delivery", last[2].Stage)
			require.Equal(t, last[0].Turn, last[1].Turn)
			require.Equal(t, last[2].Turn, last[1].Turn)
			if tc.outcome == "attached" {
				raw, err := json.Marshal(good)
				require.NoError(t, err)
				require.Equal(t, []string{fmt.Sprintf("%x", sha256.Sum256(raw))[:16]}, last[1].Sources)
			} else {
				require.Empty(t, last[1].Sources)
			}
		})
	}
}
