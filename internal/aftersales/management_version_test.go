package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestManagementVersionAfterDeliveredGuidance(t *testing.T) {
	const original = "NSAG 管理台反代，异地临时维护本机管理台，用 UKey 登录。"
	const stage = "打开页面前就要选证书。"
	const route = "远程运维优先受控管理通道。"
	const versioned = "建立 L3VPN 后使用原管理地址，再用管理员 UKey 实测登录。"
	const request = "请补充这台 NSAG 当前安装的完整版本号。"
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Timeout = time.Minute
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "docs", Purpose: "answer", Scope: catalog.Scope{All: true}}}}}
	c.Groups = map[string][]string{"room": {"nsag"}}
	all := retrieval.Scope{All: true}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: []retrieval.Item{
		{ID: "a", Title: "运维。" + request, Content: route, Original: route, DocumentID: "generic", GitPath: "ops.md", Revision: "1", Approved: true, Scope: all},
		{ID: "b", Title: "接入", Content: versioned, Original: versioned, DocumentID: "specific", GitPath: "access.md", Revision: "1", Approved: true, Scope: retrieval.Scope{Include: []string{"7.0.29.2"}}},
	}}}}})
	require.NoError(t, err)
	var prompt string
	var keep bool
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		require.Empty(t, in.ThreadID)
		var p struct {
			Message      string
			Ref          string `json:"message_ref"`
			Observations catalog.Observations
			Previous     *struct {
				Original string
				Answers  []string
			} `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		search := func(q string) retrieval.Result {
			var found retrieval.Result
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": q})
			require.NoError(t, json.Unmarshal([]byte(raw), &found))
			return found
		}
		if p.Message == original || p.Message == stage {
			require.Len(t, p.Observations, 1)
			require.Empty(t, p.Observations[0].Version)
			for _, e := range search(versioned).Evidence {
				require.NotEqual(t, "specific", e.DocumentID)
			}
			hits := search(route).Evidence
			require.NotEmpty(t, hits)
			r := guide(hits[0].ID)
			r.AnswerItems[0].Text = "**" + route + "** 请确认 UKey 是打开页面前选证书，还是在登录页签名？"
			if p.Message == stage {
				require.NotNil(t, p.Previous)
				require.Equal(t, original, p.Previous.Original)
				r.AnswerItems[0].Text = "**" + route + "** " + prompt
			}
			return r, nil
		}
		if !keep {
			require.Nil(t, p.Previous, prompt+" / "+p.Message)
			if p.Message == "7.0.29.2" {
				require.Empty(t, p.Observations)
			}
			return ask("purpose", "请确认本次需要排查的问题。"), nil
		}
		require.NotNil(t, p.Previous, "the version is a reply to the delivered management question")
		require.Equal(t, original, p.Previous.Original)
		require.Equal(t, []string{stage}, p.Previous.Answers)
		require.Len(t, p.Observations, 1)
		o := p.Observations[0]
		require.Equal(t, "7.0.29.2", o.Version)
		require.Equal(t, "current", o.Role)
		require.Equal(t, p.Ref, o.Source)
		require.Equal(t, "nsag-1", o.ObjectRef)
		for _, e := range search(versioned).Evidence {
			if e.DocumentID == "specific" {
				require.Equal(t, "7.0.29.2", e.ApplicableTo)
				r := guide(e.ID)
				r.AnswerItems[0].Text = "**" + versioned + "**"
				return r, nil
			}
		}
		t.Fatal("version-specific passage unavailable after replying with installed version")
		return codex.Result{}, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		id, question, reply, status string
		keep                        bool
	}{
		{"bare", request, "7.0.29.2", "sent", true},
		{"named", request, "NSAG 7.0.29.2", "sent", true},
		{"unconfirmed", request, "7.0.29.2", "unknown", false},
		{"citation", "请确认登录时间。", "7.0.29.2", "sent", false},
		{"statement", "运维人员已确认当前安装的完整版本号。", "7.0.29.2", "sent", false},
		{"target", request, "NSAG 目标版本 7.0.29.2", "sent", false},
		{"primary", request, "NSAG 主机 7.0.29.2", "sent", false},
		{"standby", request, "NSAG 备机 7.0.29.2", "sent", false},
		{"series", request, "7.0", "sent", false},
		{"address", request, "10.0.1.2", "sent", false},
		{"two", request, "7.0.29.2 和 7.0.21.27", "sent", false},
		{"multipleRequests", request + "请同时提供另一台网关的版本号。", "7.0.29.2", "sent", false},
	} {
		prompt, keep = tc.question, tc.keep
		for i, text := range []string{original, stage, tc.reply} {
			receive(t, s, message(tc.id+text, tc.id, text, 1001+int64(i)))
			process(t, s)
			status := "sent"
			if i == 1 {
				status = tc.status
			}
			d := deliver(t, s, status)
			require.Equal(t, i != 2 || tc.keep, d.Composed, tc.id)
			if d.Composed {
				require.Contains(t, d.Text, []string{"选证书", tc.question, versioned}[i])
			}
		}
	}
}
