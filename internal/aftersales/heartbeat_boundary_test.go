package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestHeartbeatBoundary(t *testing.T) {
	q := retrieval.Query{ProductID: "nsag", Version: "7.0.29.2", VersionRole: "current"}
	e := retrieval.Evidence{Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: q.Version, Excerpt: "两节点只读检查 ip route get <对端心跳IP> ping -c 3 路由是否走心跳网卡"}
	require.True(t, heartbeatSettings(q, &e))
	for _, f := range []func(*retrieval.Query, *retrieval.Evidence){
		func(q *retrieval.Query, e *retrieval.Evidence) { q.VersionRole = "previous" },
		func(q *retrieval.Query, e *retrieval.Evidence) { q.ProductID = "aisg" },
		func(q *retrieval.Query, e *retrieval.Evidence) { e.ApplicableTo = "7.0.29.1" },
		func(q *retrieval.Query, e *retrieval.Evidence) {
			e.Excerpt = "两节点只读检查 ip route get <对端心跳IP> ping -c"
		},
		func(q *retrieval.Query, e *retrieval.Evidence) { e.ReviewStatus = "draft" },
	} {
		query, row := q, e
		f(&query, &row)
		require.False(t, heartbeatSettings(query, &row))
	}
	c := conversation{Original: "两台 NSAG 7.0.29.2 主备心跳断开了。", Site: catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Version: q.Version, VersionStatus: "confirmed"}}}
	require.Contains(t, c.probeTimeout(), "心跳接口")
	for _, text := range []string{"主备心跳没有丢包。", "主备心跳正常，管理面登录超时。", "心跳无异常，登录超时。", "主备心跳未中断。", "心跳丢包吗？"} {
		d := c
		d.Original = "两台 NSAG 7.0.29.2 " + text
		require.Empty(t, d.probeTimeout(), text)
	}
	for _, suffix := range []string{"计划切换主备。", "请读工单。", "查源码。", "修改路由。", "实际是客户端 ping 后端超时。"} {
		d := c
		d.Original += suffix
		require.Empty(t, d.probeTimeout(), suffix)
	}
	c.ThreadID = "stale"
	require.Empty(t, c.probeTimeout())
	c.ThreadID = ""
	c.Site[0].VersionStatus = "conflict"
	require.Empty(t, c.probeTimeout())
}

func TestRedirectProbeCompletedUpgrade(t *testing.T) {
	current := catalog.Observation{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Version: "7.0.29.2", VersionStatus: "confirmed", At: 99, Source: "old"}
	before := current
	before.Role, before.Version = "previous", "7.0.29.1"
	prev := conversation{LastComposed: true, AskedAt: 100, Original: "两台 NSAG 从 7.0.29.1 升到 7.0.29.2 后心跳超时。", Site: catalog.Observations{before, current}}
	const target = "主机到后端 ping 不通，备机 ping 正常。"
	msg := ingress.Message{Text: "还是同一对网关，先不查心跳，改查" + target, CreatedAt: 101}
	p := modelInput{MessageRef: "this", Products: []retrieval.ProductInfo{{ID: "nsag"}}}
	require.Equal(t, target, p.redirectProbe(msg, prev))
	require.Equal(t, catalog.Observations{current}, p.Site)
	p.Site = nil
	prev.Site[0].ObjectRef = "another"
	require.Empty(t, p.redirectProbe(msg, prev))
	require.Empty(t, p.Site)
}

func TestHeartbeatExampleMustNotBecomeTheReply(t *testing.T) {
	require.Equal(t, "format", peerLink.rejection("本次现象能确认的范围。\n1. 核对两节点心跳网卡。", "主备心跳中断。"))
	require.Empty(t, peerLink.rejection("先核对两端记录，确认本次现象能确认的范围。", "主备心跳中断。"))
}

func TestHeartbeatPairCoverage(t *testing.T) {
	tools := turnTools{probe: bothLinks, probePair: [2]string{"peer", "network"}}
	const complete = "**主备心跳和后端需分别核查。**\n1. 核对两端心跳接口和对端地址。\n2. 逐台核对到同一后端的实际源地址和路由。"
	for _, test := range []struct {
		ids  []string
		body string
	}{
		{[]string{"peer"}, complete},
		{[]string{"network", "network"}, complete},
		{[]string{"peer", "another"}, complete},
		{[]string{"network", "peer"}, "**主备心跳和后端需分别核查。**\n1. 核对两端心跳接口和对端地址。"},
		{[]string{"peer", "network"}, "**先保留现状。**\n1. 逐台核对到同一后端的源地址和路由。"},
	} {
		_, why := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", EvidenceIDs: test.ids, Text: test.body})
		require.Equal(t, "probe_pair", why)
	}
	require.True(t, tools.coversProbePair([]string{"network", "peer"}, complete))
}

func TestHeartbeatRepairAfterUpgrade(t *testing.T) {
	current := catalog.Observation{ProductID: "nsag", ObjectRef: "gw", Role: "current", Version: "7.0.29.2", VersionStatus: "confirmed"}
	old := current
	old.Role, old.Version = "previous", "7.0.29.1"
	const detail = "两节点只读检查（未阻断或同步排障时）：ip route get <对端心跳IP> ping -c 到对端心跳 IP 路由是否走心跳网卡"
	tools := turnTools{service: &Service{}, question: "主备心跳超时", message: "主备心跳超时", site: catalog.Observations{old, current},
		probe: peerLink, preloadQuery: heartbeatKeywords, evidence: map[string]citation{}}
	q := retrieval.Query{ProductID: "nsag", ObjectRef: "gw", Version: current.Version, VersionRole: "current", Purpose: "answer"}
	e := retrieval.Evidence{ID: "row", DocumentID: "doc", Readable: true, SourceType: "document", ReviewStatus: "approved", ApplicableTo: q.Version, Title: "心跳核查", Excerpt: detail}
	tools.retainOriginal(q, &e)
	ids, why := tools.recoverySelection(false, nil)
	require.Empty(t, why)
	require.Equal(t, []string{e.ID}, ids)
	p := modelInput{ProbeTarget: "设备间通信", Site: tools.site, Manual: []manualSection{{ID: e.ID, Text: e.Excerpt, DocumentID: e.DocumentID}}}
	for _, msg := range []string{"同时核实 VPN 网段", "给出命令", "查工单", "现场业务中断", "生产业务全部不通", "用户都无法使用", "帮忙切换主备", "研发排查", "客户登录不了"} {
		require.False(t, tools.focusProbe(&p, msg), msg)
		require.Equal(t, detail, p.Manual[0].Text)
	}
	tools.answers = []string{"生产业务全部不通。"}
	require.False(t, tools.focusProbe(&p, tools.message))
	tools.answers = nil
	require.True(t, tools.focusProbe(&p, tools.message))
	require.NotContains(t, p.Manual[0].Text, "ip route get")
	require.Equal(t, detail, tools.evidence[e.ID].item.Excerpt)
	for _, tc := range []struct {
		name   string
		change func(*citation)
	}{
		{"other version", func(c *citation) { c.item.ApplicableTo = old.Version }},
		{"other role", func(c *citation) { c.role = "previous" }},
		{"other device", func(c *citation) { c.object = "other" }},
		{"hit only", func(c *citation) { c.original = false }},
		{"draft", func(c *citation) { c.item.ReviewStatus = "pending" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := tools.evidence[e.ID]
			defer func() { tools.evidence[e.ID] = c }()
			bad := c
			tc.change(&bad)
			tools.evidence[e.ID] = bad
			ids, _ := tools.recoverySelection(false, nil)
			require.Empty(t, ids)
			require.False(t, tools.focusProbe(&p, tools.message))
		})
	}
}
