package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticLoadMetricLookup(t *testing.T) {
	const passage = "集群自负载 负载状态 转发地址 连接数 包数 计数不能单独证明备节点收到同一请求。"
	c := probePublication(t)
	c.Groups = map[string][]string{"room": {"nsag"}}
	all := catalog.Scope{All: true}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: all, Items: []retrieval.Item{{
			ID: "metrics", Kind: "document", DocumentID: "metrics", GitPath: "metrics.md", GitPart: 1,
			Title: "metrics", Content: passage, Original: passage, Approved: true, Scope: all, Revision: "1",
		}}},
	}}})
	require.NoError(t, err)
	type modelPrompt struct {
		Message string
		Manual  []struct {
			ID   string `json:"evidence_id"`
			Text string `json:"passage"`
		}
	}
	var prompt modelPrompt
	var draft, rejected string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "guidance" && rejected == "" {
			rejected = d.Outcome
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
		if draft == "" || len(prompt.Manual) == 0 {
			return ask("fault_time", "需要核实哪次访问？"), nil
		}
		r := guide(prompt.Manual[0].ID)
		r.AnswerItems[0].Text = "**请查看负载状态。** " + draft
		return r, nil
	})
	s := open(t, c)
	const formal = "NSAG 自负载如何查看转发地址和包数？"
	for _, tc := range []struct {
		name, message string
		match         bool
		claim         string
	}{
		{"original", formal, true, ""},
		{"destination", "NSAG 集群自负载，想查转发到哪个 IP、每台有几条连接。", true, ""},
		{"traffic", "自负载状态在哪看？每个节点连了多少，一共走了多少个包？", true, ""},
		{"counters", "NSAG 自负载模式，每台网关的连接量和报文数在哪查？", true, ""},
		{"read-only", "NSAG 自负载开关已关闭。只查各节点转发地址和包数，不修改配置。", true, ""},
		{"existing", "NSAG 已配置自负载，麻烦查看节点的转发地址和连接数", true, ""},
		{"other", "AISG 自负载如何看各节点连接数和包数？", false, ""},
		{"other-mode", "外部负载和自负载怎么选？需要看转发地址和连接数吗？", false, ""},
		{"edit", "NSAG 自负载怎么修改转发地址并重置连接数？", false, ""},
		{"plan", "NSAG 想配置自负载，转发地址和连接数量怎么填？", false, ""},
		{"only-limit", "NSAG 自负载最大连接数在哪里看？", false, ""},
		{"statement", "NSAG 自负载转发地址、连接数和包数已经记录完毕。", false, ""},
		{"switch", "NSAG 集群自负载开关在哪里？", false, ""},
		{"unrelated", "NSAG 反代资源哪里查目的地址、连接数和包数？", false, ""},
		{"switch-claim", formal, true, "开关是开的，说明备机分到了请求。"},
		{"counter-claim", formal, true, "累计包数在涨，就证明备机收到了这次请求。"},
		{"node-claim", formal, true, "备节点的连接数涨了，就能说明备节点接到了请求。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft, prompt, rejected = tc.claim, modelPrompt{}, ""
			receive(t, s, message(tc.name, tc.name, tc.message, 100))
			process(t, s)
			d := deliver(t, s, "sent")
			require.Equal(t, tc.message, prompt.Message)
			if !tc.match {
				require.Empty(t, prompt.Manual)
				return
			}
			require.Len(t, prompt.Manual, 1)
			require.Equal(t, passage, prompt.Manual[0].Text)
			require.NotEmpty(t, prompt.Manual[0].ID)
			if tc.claim != "" {
				require.Equal(t, "reachability_inference", rejected)
				require.NotContains(t, d.Text, tc.claim)
			}
		})
	}
}
