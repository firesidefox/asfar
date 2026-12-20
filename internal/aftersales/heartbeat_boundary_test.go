package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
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
