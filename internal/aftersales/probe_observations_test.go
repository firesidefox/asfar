package aftersales

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

const pairedEchoQuestion = "两台 NSAG 7.0.29.2 网关 ping 同一后端，主机不通，备机能通。"
const checkedEchoPaths = "两台出接口、源地址和路由已核对，下一跳邻居解析正常。后端收到了主机请求，但没看到响应。"

func TestGatewayEchoSourceIsNotClientForwarding(t *testing.T) {
	history := pairedEchoQuestion + "VPN 用户访问正常。\n" + checkedEchoPaths
	for _, claim := range []string{
		"请求的源地址是主机经网关转发时的实际源地址、目的地址是后端地址。",
		"请求源为经网关转发时的实际源地址、目的为后端地址。",
		"本机 ping 的源 IP 就是 VPN 用户转发后的地址。",
		"本机 ping 与转发流量的源地址一定不同。",
		"VPN 用户访问正常只证明经主设备转发的业务请求正常，与本机发起的 ping 来源地址不同，不能据此认为本机路由或源地址没问题。",
	} {
		require.Equal(t, "probe_origin", applicationEndpoint.rejection(claim, history), claim)
	}
	for _, ok := range []string{
		"请核对各自的实际源地址。经路由转发时才查下一跳。",
		"VPN 用户访问正常只验证业务转发。本机 ping 需另查实际源地址。",
		"不能认为请求源为经网关转发时的实际源地址。",
		"如果有地址转换，请按实测映射和同一轮记录核对。",
		"VPN 业务请求源为经网关转发时的实际源地址。本机探测要另外核对。",
		"VPN 用户访问正常，与本机发起的 ping 来源地址可能不同。",
		"VPN 用户访问正常，不能认为与本机发起的 ping 来源地址不同。",
		"经地址转换后的回包目的地址与本机 ping 源地址不同，请按实际映射核对。",
	} {
		require.Empty(t, applicationEndpoint.rejection(ok, history), ok)
	}
	const forwarded = "VPN 用户在客户端经两台网关 ping 后端，主机不通，备机能通。"
	require.Empty(t, applicationEndpoint.rejection("请求源为经网关转发时的实际源地址。", forwarded))
	require.NotContains(t, applicationEndpoint.hint(forwarded), "各用本机")
	require.NotContains(t, applicationEndpoint.hint(forwarded), "独立配置")
	const compared = "VPN 流量与本机 ping 源地址不同。"
	require.Equal(t, "probe_origin", applicationEndpoint.rejection(compared, history+"\n假如"+compared))
	require.Empty(t, applicationEndpoint.rejection(compared, history+"\n抓包确认"+compared))
}

func TestGatewayEchoCannotRelyOnlyOnClientSNAT(t *testing.T) {
	tools := turnTools{probe: applicationEndpoint, question: pairedEchoQuestion, evidence: map[string]citation{
		"client": {product: "nsag", item: retrieval.Evidence{Title: "L3VPN 开启 SNAT", Excerpt: "VPN 用户访问后端收到请求。"}},
		"local":  {product: "nsag", item: retrieval.Evidence{Title: "数据包捕获", Excerpt: "核对实际出口与源地址。"}},
	}}
	item := codex.AnswerItem{Kind: "guidance", Text: "**核对实际出口与源地址。** 请确认后端收到请求。", EvidenceIDs: []string{"client"}}
	_, reason := tools.publishedGuidance(item)
	require.Equal(t, "probe_basis", reason)
	item.EvidenceIDs = append(item.EvidenceIDs, "local")
	_, reason = tools.publishedGuidance(item)
	require.Equal(t, "probe_basis", reason, "unrelated client citation")
	tools.question += "VPN 用户访问正常。"
	item.Text += "VPN 用户访问需与本机探测分开核对。"
	_, reason = tools.publishedGuidance(item)
	require.Empty(t, reason)
}

func TestProbeObservationUpdatesOnlyReportedFacts(t *testing.T) {
	history := pairedEchoQuestion + "\n" + checkedEchoPaths
	observed := observeProbe(history)
	require.Equal(t, "主机", observed.Node)
	require.True(t, observed.RequestSeen)
	require.False(t, observed.ReplySent)
	require.Equal(t, "未说明采集点", observed.MissedAt)
	require.Equal(t, map[string]string{"出口": checkedOnly, "源地址": checkedOnly, "路由": checkedOnly, "邻居": "正常"}, observed.Path)
	for _, question := range []string{"后端是否发出响应？", "如果后端已发出响应，在哪看？", "另一个后端已发出响应。", "没说路由正常。", "后端已向备机发出响应。", "VPN 用户路由正常。"} {
		require.Equal(t, observed, observeProbe(history+"\n"+question), question)
	}
	history += "\n两台的出口、源地址和路由都符合规划。后端确认已向主机发出响应。"
	updated := observeProbe(history)
	require.True(t, updated.ReplySent)
	require.Empty(t, updated.MissedAt)
	require.Equal(t, "符合规划", updated.Path["路由"])
	history += "\n之前看到的响应是备机的。"
	corrected := observeProbe(history)
	require.True(t, corrected.RequestSeen)
	require.False(t, corrected.ReplySent)
	require.Equal(t, "备机", corrected.OtherReply)
	require.Equal(t, updated, observeProbe(history+"\n后端已向主机发出响应。"))
	perNode := observeProbe(pairedEchoQuestion + "\n主机路由正常，备机路由异常。")
	require.Equal(t, map[string]string{"主机路由": "正常", "备机路由": "异常"}, perNode.Path)
	require.Equal(t, "probe_inference", perNode.unsupportedClaim("备机路由正常。"))
}

func TestProbeRequestCorrectionRetractsOnlyMisattributedEvidence(t *testing.T) {
	for _, pair := range [][2]string{{"主机", "备机"}, {"备机", "主机"}} {
		node, peer := pair[0], pair[1]
		first := "两台 NSAG 网关 ping 同一后端，" + node + "不通，" + peer + "能通。"
		report := "下一跳邻居解析正常。后端收到了" + node + "的请求。后端已发出响应。"
		history := first + "\n" + report + "\n"
		owner := "之前看到的请求是" + peer + "的。"
		correct := "更正，后端收到了" + peer + "的请求，没有收到" + node + "的。"
		for _, text := range []string{correct, owner, "更正一下，刚才看到的是" + peer + "的请求。下一步怎么查？",
			"更正，后端收到的是" + peer + "的请求。", correct + "下一步怎么查？"} {
			require.True(t, probeResult(applicationEndpoint, text), text)
			updated := history + text
			o := observeProbe(updated)
			require.False(t, o.RequestSeen, text)
			require.False(t, o.ReplySent, text)
			require.Equal(t, "正常", o.Path["邻居"])
			require.Equal(t, "probe_capture", applicationEndpoint.rejection("后端已收到"+node+"的请求。", updated))
			require.Empty(t, applicationEndpoint.rejection("后端收到了"+peer+"的请求。", updated))
			body := applicationEndpoint.afterChange(updated, "请核对后端是否发出响应。")
			require.Contains(t, body, node+"出口")
			require.Contains(t, body, "后端入口")
			require.False(t, observeProbe(updated+"\n后端已发出响应。").ReplySent)
			retested := updated + "\n后端已收到" + node + "的请求。"
			require.True(t, observeProbe(retested).RequestSeen)
			require.False(t, observeProbe(retested).ReplySent)
		}
		for _, text := range []string{"如果" + correct, "另一个后端，" + correct, "后端收到了" + peer + "的请求。",
			"之前看到的请求是" + peer + "的吗？", "之前看到的请求不是" + peer + "的。", "之前看到的响应是" + peer + "的。"} {
			require.True(t, observeProbe(history+text).RequestSeen, text)
		}
		// An independently directed response stays with the prior probe.
		directed := history + "后端已向" + node + "发出响应。" + node + "入口已看到匹配回包。\n" + owner
		require.True(t, observeProbe(directed).ReplySent)
		require.Equal(t, ingressHit, observeProbe(directed).Ingress)
		fresh := observeProbe(directed + "\n单独复测，后端已收到" + node + "的请求。")
		require.True(t, fresh.RequestSeen)
		require.False(t, fresh.ReplySent)
		require.Empty(t, fresh.Ingress)
	}
}

func TestProbeRetestStartsIndependentPacketEvidence(t *testing.T) {
	require.False(t, confirmedProbeRetest("", "单独复测，后端已收到请求。"))
	for _, pair := range [][2]string{{"主机", "备机"}, {"备机", "主机"}} {
		node, peer := pair[0], pair[1]
		first := "两台 NSAG 7.0.29.2 网关 ping 同一后端，" + node + "不通，" + peer + "能通。"
		receipt := "后端收到了" + node + "的请求"
		retest := "这次只让" + node + "复测，" + receipt
		history := first + "\n下一跳邻居解析正常。" + receipt + "，后端已向" + node + "发出响应，" + node + "入口未见回包。\n"
		previous := observeProbe(history)
		require.True(t, previous.ReplySent)
		require.Equal(t, ingressMiss, previous.Ingress)
		for _, report := range []string{retest + "。", "单独复测，" + receipt + "。", node + "重新测了一次，" + receipt + "。",
			node + "又测了一次，" + receipt + "。", "这次" + node + "重新 ping 了一次，" + receipt + "。",
			"我刚才重新在" + node + "上测了一次，" + receipt + "。",
			"我刚才让" + node + "单独复测了，" + receipt + "。"} {
			require.True(t, confirmedProbeRetest(node, report), report)
			current := history + report
			obs := observeProbe(current)
			require.Equal(t, probeObservations{Node: node, Path: previous.Path, RequestSeen: true}, obs, report)
			check, sent := nextPacketCheck(current)
			require.False(t, sent)
			require.Contains(t, check, "后端出口是否发出响应")
			require.NotContains(t, check, "入口未见回包")
			require.Equal(t, "probe_capture", applicationEndpoint.rejection("后端已向"+node+"发出响应。", current))
		}
		// Observations in this retest must survive, including a fresh response.
		updated := observeProbe(history + retest + "，后端已发出响应。" + node + "入口看到匹配回包。")
		require.True(t, updated.ReplySent)
		require.Equal(t, ingressHit, updated.Ingress)
		require.Empty(t, updated.MissedAt)
		// A reply from the comparison gateway belonged to the old request.
		corrected := history + "之前看到的响应是" + peer + "的。\n"
		require.Equal(t, peer, observeProbe(corrected).OtherReply)
		require.Empty(t, observeProbe(corrected+retest+"。").OtherReply)
		for _, report := range []string{node + "重新测了一次，" + node + "入口未见回包。", "重新测了一次，" + node + "入口未见回包。"} {
			require.True(t, confirmedProbeRetest(node, report), report)
			got := observeProbe(history + report)
			require.False(t, got.RequestSeen)
			require.False(t, got.ReplySent)
			require.Equal(t, ingressMiss, got.Ingress)
			require.Equal(t, previous.Path, got.Path)
			check, sent := nextPacketCheck(history + report)
			require.False(t, sent)
			require.Contains(t, check, "后端是否收到")
			require.NotContains(t, check, "后端已确认发出响应")
		}
		miss := "这次只让" + node + "复测，后端没有收到" + node + "的请求。"
		require.True(t, confirmedProbeRetest(node, miss))
		require.Equal(t, "probe_capture", applicationEndpoint.rejection("后端已收到"+node+"的请求。", history+miss))
		require.Equal(t, "probe_capture", applicationEndpoint.rejection("后端已向"+node+"发出响应。", history+miss))
		check, sent := nextPacketCheck(history + miss)
		require.False(t, sent)
		require.Contains(t, check, node+"出口")
		require.Contains(t, check, "后端入口")
		require.NotContains(t, check, node+"入口未见回包")
		negative := "后端没收到" + node + "请求。"
		for _, prefix := range []string{"", node + "入口没看到回包，", "更正一下，", "我前面说错了，", "之前说错了，"} {
			current := history + prefix + negative
			got := observeProbe(current)
			require.False(t, got.RequestSeen, current)
			require.False(t, got.ReplySent, current)
			require.Equal(t, previous.Path, got.Path)
			check, sent := nextPacketCheck(current)
			require.False(t, sent)
			require.Contains(t, check, "后端入口")
			require.NotContains(t, check, "本次复测")
			require.Equal(t, prefix == "" || strings.Contains(prefix, "入口"), strings.Contains(check, "是否同一次探测"), check)
			require.Equal(t, "probe_capture", applicationEndpoint.rejection("后端已向"+node+"发出响应。", current))
		}
		for _, text := range []string{
			"假设" + negative, "请确认" + negative, "另一个后端，" + negative, peer + "入口未见回包，" + negative,
			"更正一下，后端没有收到" + peer + "的请求。", "后端没收到" + node + "请求吗？",
			"如果" + retest + "。", "还没复测，" + receipt + "。", "如需复测，" + receipt + "。",
			"这次只让" + peer + "复测，" + receipt + "。", "另一个后端，" + retest + "。",
			receipt + "，需要复测吗？", retest + "了吗？", "单独复测，后端已收到" + peer + "的请求。",
			"单独复测，后端已收到请求。", "准备复测，" + receipt + "。", "单独复测，如果" + receipt + "。",
			"单独复测，" + receipt + "，这是另一次探测。", "单独复测，" + receipt + "，这是 TCP 握手。",
			"如果" + miss, "准备" + miss, "还没" + miss, "这次只让" + peer + "复测，后端没有收到" + node + "的请求。",
			"这次只让" + node + "复测，后端没有收到" + peer + "的请求。", "这次只让" + node + "复测，后端没有收到请求。",
			"这次只让" + node + "复测，后端没有收到" + node + "的请求吗？", "另一个后端，" + miss,
			"单独复测，" + peer + "入口未见回包。", "这次" + node + "复测，后端没有收到" + node + "的请求，这是 TCP 握手。",
		} {
			require.False(t, confirmedProbeRetest(node, text), text)
			require.Equal(t, previous, observeProbe(history+text), text)
		}
	}
}

func TestProbeObservationDoesNotConvertChecksIntoConclusions(t *testing.T) {
	history := pairedEchoQuestion + "\n" + checkedEchoPaths
	for _, bad := range []string{
		"两台出接口、源地址、路由和下一跳邻居解析已核对正常，无需重查。",
		"已确认路由正常。",
		"出接口和源地址均符合规划。",
		"备机没有到该后端或出口不同时，问题就在这一层。",
		"如果两台的出接口不同，故障就定位在路由。",
	} {
		require.Equal(t, "probe_inference", applicationEndpoint.rejection(bad, history), bad)
	}
	for _, bad := range []string{
		"若后端未见自身发出回包，说明响应未从后端发出。未见不能据此判断。",
		"只在一个接口没有抓到应答，因此回包没有从服务器发出。",
		"后端已收到请求，已经发出响应。",
		"再与主机入口同一时段的记录按反方向配对。",
	} {
		require.Equal(t, "probe_capture", applicationEndpoint.rejection(bad, history), bad)
	}
	for _, ok := range []string{
		"出接口、源地址和路由已核对，下一跳邻居解析正常。",
		"请先核实路由是否正常。",
		"仅知道主机出口不同，不能判定故障就在这里。",
		"如果路由正常，再对照请求是否发出。",
		"后端未见自身发出回包，不能说明响应未从后端发出。",
		"在后端同一点，对请求和响应按反方向配对。",
		"若后端已经发出响应，再检查主机入口。",
		"请确认后端是否已经发出响应。",
		"备机的路由正常吗？",
	} {
		require.Empty(t, applicationEndpoint.rejection(ok, history), ok)
	}
	confirmed := history + "\n网络组确认两台的出口、源地址和路由都符合规划。后端确认已向主机发出响应。"
	require.Empty(t, applicationEndpoint.rejection("出接口和源地址均符合规划。后端已向主机发出响应。", confirmed))
	require.Empty(t, applicationEndpoint.rejection("路由正常。", history+"\n路由确认正常。"))
}

func TestProbeObservationFollowupRequiresAnExistingCapture(t *testing.T) {
	prev := conversation{Original: pairedEchoQuestion, LastComposed: true, LastGuidance: "请核对源地址。", AskedAt: 100}
	follow := func(text string) bool {
		p := modelInput{}
		return p.continueGuidance(ingress.Message{Text: text, CreatedAt: 110}, prev) != nil
	}
	const query = "我只说核过，没说路由正常。就这一处没抓到，能断定后端没发包，还是能确定采集没覆盖？"
	require.False(t, follow(query))
	prev.Facts = []string{"出接口、源地址和路由我都核对过了。后端收到了主机的请求，但我只在后端一块网卡上抓包，没抓到回包。"}
	require.True(t, follow(query))
	for _, other := range []string{"新问题，后端没抓到回包，说明没发包吗？", "另一个后端没抓到回包，说明没发包吗？", "心跳没抓到，说明没发包吗？", "后端TCP握手没抓到，说明没发包吗？"} {
		require.False(t, follow(other), other)
	}
}

func TestGatewayIngressReportWithAQuestionKeepsOnlyItsOwnProbe(t *testing.T) {
	for _, node := range []string{"主机", "备机"} {
		peer := "备机"
		if node == peer {
			peer = "主机"
		}
		prev := conversation{Original: "两台网关 ping 同一后端，" + node + "不通，" + peer + "能通。",
			AskedAt: 100, LastComposed: true, LastGuidance: "请核对入口。"}
		follow := func(text string) bool {
			p := modelInput{}
			return p.continueGuidance(ingress.Message{Text: text, CreatedAt: 110}, prev) != nil
		}
		const ask = "未见回包，能说明后端没发包吗？"
		current := node + "入口" + ask
		prev.Facts = []string{"后端收到了" + node + "的请求。"}
		require.True(t, follow(current), current)
		require.False(t, follow("这一处"+ask))
		prev.Facts = append(prev.Facts, node+"入口未见回包。")
		require.True(t, follow("这一处"+ask))
		for _, other := range []string{peer + "入口" + ask, "另一个后端，" + current, "新问题，" + current,
			node + "入口未见 TCP 响应，能说明后端没发包吗？", node + "入口未见回包，是否说明心跳不通？",
			node + "入口未见回包，能说明心跳故障已经影响后端吗？"} {
			require.False(t, follow(other), other)
		}
	}
}

func TestReplyCorrectionWithNextStep(t *testing.T) {
	prev := conversation{Original: pairedEchoQuestion, LastGuidance: "请核对主机入口。", AskedAt: 100,
		Facts: []string{"后端已收到主机的请求。", "后端确认已发出响应。"}}
	history := prev.Original + "\n" + strings.Join(prev.Facts, "\n") + "\n"
	for _, text := range []string{
		"之前看到的响应是备机的。下一步怎么查？",
		"更正一下，刚才的回包属于备机，下一步呢？",
		"之前看到的是备机响应，下一步怎么排查？",
	} {
		p := modelInput{}
		require.NotNil(t, p.continueGuidance(ingress.Message{Text: text, CreatedAt: 110}, prev), text)
		o := observeProbe(history + text)
		require.True(t, o.RequestSeen, text)
		require.False(t, o.ReplySent, text)
		require.Equal(t, "备机", o.OtherReply, text)
		require.Equal(t, "probe_capture", applicationEndpoint.rejection("备机已收到响应。", history+text), text)
	}
	for _, text := range []string{
		"之前看到的是备机响应吗？下一步怎么查？",
		"如果之前看到的是备机响应，下一步怎么查？",
		"之前看到的不是备机响应，下一步怎么查？",
		"另一个后端，之前看到的是备机响应，下一步怎么查？",
		"另一次探测，之前看到的是备机响应。下一步怎么查？",
		"另一个后端也这样吗？更正一下，之前看到的是备机响应。",
		"之前看到的是备机响应。另一台网关下一步怎么查？",
		"之前看到的是备机响应。下一步怎么查 TCP 握手？",
	} {
		p := modelInput{}
		require.Nil(t, p.continueGuidance(ingress.Message{Text: text, CreatedAt: 110}, prev), text)
		require.True(t, observeProbe(history+text).ReplySent, text)
	}
}

func TestBothGatewayIngressReportsKeepFailedNodeInEitherOrder(t *testing.T) {
	for _, pair := range [][2]string{{"主机", "备机"}, {"备机", "主机"}} {
		node, peer := pair[0], pair[1]
		first := "两台 NSAG 网关 ping 同一后端，" + node + "不通，" + peer + "能通。"
		prev := conversation{Original: first, LastGuidance: "请核对" + node + "入口。", AskedAt: 100}
		for _, tc := range []struct{ current, other, ingress, missed string }{
			{node + "入口没看到回包", peer + "入口看到了回包", ingressMiss, node + "入口"},
			{node + "入口已抓到匹配的回包", peer + "入口未见回包", ingressHit, ""},
		} {
			for _, text := range []string{tc.current + "，" + tc.other + "。", tc.other + "，" + tc.current + "。"} {
				p := modelInput{}
				require.NotNil(t, p.continueGuidance(ingress.Message{Text: text, CreatedAt: 110}, prev), text)
				o := observeProbe(first + "\n" + text)
				require.Equal(t, tc.ingress, o.Ingress, text)
				require.Equal(t, tc.missed, o.MissedAt, text)
				require.False(t, o.ReplySent, text)
				require.Equal(t, "probe_capture", applicationEndpoint.rejection(text, first), text)
			}
		}
		for _, text := range []string{
			peer + "入口看到回包，" + node + "入口没看到回包吗？",
			peer + "入口看到回包，如果" + node + "入口没看到回包呢？",
			peer + "入口看到回包，另一个后端，" + node + "入口没看到回包。",
		} {
			p := modelInput{}
			require.Nil(t, p.continueGuidance(ingress.Message{Text: text, CreatedAt: 110}, prev), text)
		}
	}
}

func TestGatewayIngressMissSurvivesBackendConfirmationInEitherOrder(t *testing.T) {
	for _, node := range []string{"主机", "备机"} {
		opening := "两台 NSAG 网关 ping 同一后端，" + node + "不通。"
		entry := node + "实际入口未见回包。"
		sent := "后端确认已向" + node + "发出响应。"
		for _, report := range []string{sent + entry, entry + sent, entry + "\n" + sent, sent + "\n" + entry} {
			history := opening + "\n" + report
			o := observeProbe(history)
			require.True(t, o.ReplySent, report)
			require.Equal(t, ingressMiss, o.Ingress, report)
			require.Equal(t, node+"入口", o.MissedAt, report)
			p := modelInput{}
			prev := conversation{Original: opening, Facts: strings.Split(report, "\n"), AskedAt: 100, LastGuidance: "请核对采集条件。"}
			require.NotNil(t, p.continueGuidance(ingress.Message{Text: "这一处没抓到回包，能确定丢包点吗？", CreatedAt: 110}, prev))
			updated := observeProbe(history + "\n" + node + "入口已看到匹配的回包。")
			require.Empty(t, updated.MissedAt)
			require.Equal(t, ingressHit, updated.Ingress)
			require.True(t, updated.ReplySent)
		}
	}
}

func TestGatewayIngressMissMovesPastConfirmedSend(t *testing.T) {
	for _, node := range []string{"主机", "备机"} {
		before := "两台网关 ping 同一后端，" + node + "不通。\n" + node + "入口未见回包。"
		after := before + "\n后端确认已向" + node + "发出响应。"
		const ask = "请在后端出口核实是否发出响应，确认后再对照网关入口。"
		require.Empty(t, applicationEndpoint.rejection(ask, before))
		require.Equal(t, "probe_capture", applicationEndpoint.rejection(ask, after))
		for _, ok := range []string{
			"如需复测，" + ask,
			"不用再核实后端是否发出响应，直接对齐同次记录。",
			"请核实后端发出的响应是否到达下一跳。",
			"请核实后端出口采集的响应是否属于本次探测。",
		} {
			require.Empty(t, applicationEndpoint.rejection(ok, after), ok)
		}
	}
}

func TestIngressMissAfterCorrectionAdvancesTheCheck(t *testing.T) {
	for _, node := range []string{"主机", "备机"} {
		other := "主机"
		if node == other {
			other = "备机"
		}
		start := "两台 NSAG 网关 ping 同一后端，" + node + "不通，" + other + "能通。\n后端已收到" + node + "请求。\n后端确认已发出响应。\n之前看到的是" + other + "响应。下一步怎么查？"
		history := start + "\n" + other + "入口看到回包，" + node + "入口没看到回包。"
		before := applicationEndpoint.fallback(start)
		require.Contains(t, before, echoPairing)
		got := applicationEndpoint.fallback(history)
		for _, term := range []string{node + "入口未见回包", "后端出口是否发出响应", "实际回程入口", "过滤条件", "相邻观测点", "两端先开始采集", node + "单独", "ICMP 标识和序号"} {
			require.Contains(t, got, term)
		}
		require.NotContains(t, got, echoPairing)
		require.NotContains(t, got, "是否收到"+node+"的请求")
		require.Empty(t, applicationEndpoint.rejection(got, history))
	}
}

func TestGatewayIngressMissDoesNotEstablishBackendTraffic(t *testing.T) {
	for _, node := range []string{"主机", "备机"} {
		opening := "两台网关 ping 同一后端，" + node + "不通。\n"
		miss := node + "入口未见回包，能说明后端没发包吗？"
		assertion := "后端已向" + node + "发出响应。"
		for _, received := range []string{"", "后端收到了" + node + "的请求。"} {
			history := opening + received + miss
			require.Equal(t, "probe_capture", applicationEndpoint.rejection(assertion, history))
			require.Empty(t, applicationEndpoint.rejection("若"+assertion, history))
			answer := applicationEndpoint.fallback(history)
			require.Contains(t, answer, node+"入口未见")
			require.NotContains(t, answer, "哪一端")
			require.Contains(t, answer, "是否发出响应")
			require.Equal(t, received == "", strings.Contains(answer, "是否收到"), answer)
			require.Equal(t, received != "", strings.Contains(answer, "后端已收到"), answer)
			require.Contains(t, answer, "过滤条件")
			require.Contains(t, answer, "两端先开始采集")
			require.Empty(t, applicationEndpoint.rejection(answer, history))
		}
		confirmed := opening + assertion + miss
		require.Empty(t, applicationEndpoint.rejection(assertion, confirmed))
		answer := applicationEndpoint.fallback(confirmed)
		require.NotContains(t, answer, "是否发出响应")
		require.Contains(t, answer, "后端已确认发出响应")
		require.Contains(t, answer, node+"入口未见")
		require.Empty(t, applicationEndpoint.rejection(answer, confirmed))
	}
}

func TestGatewayIngressNeedsAnExplicitSameNodeObservation(t *testing.T) {
	const feedback = "后端确认已发出响应，主机没有收到回包。"
	const history = pairedEchoQuestion + "\n" + feedback
	const standby = "两台网关 ping 同一后端，备机不通，主机能通。\n后端确认已发出响应，备机没有收到回包。"
	require.Equal(t, "probe_capture", applicationEndpoint.rejection("后端已确认发出响应，备机入口未见回包：先核实备机侧采集范围，再对照相邻观测点。", standby))
	for _, assertion := range []string{
		"后端已确认发出响应，主机入口未见回包。先核对接口。",
		"主机入口已抓到匹配的回包，继续查本机。",
		"选择本次 ping 实际使用的出接口（回包也应由该接口进入）。",
	} {
		require.Equal(t, "probe_capture", applicationEndpoint.rejection(assertion, history), assertion)
	}
	for _, proposal := range []string{
		"若主机入口未见回包，先核对采集范围。",
		"主机入口未见回包时，先核对接口。入口已看到时再查本机。",
		"不能假定回包也应由该接口进入。",
		"请确认主机入口是否已抓到匹配的回包。",
	} {
		require.Empty(t, applicationEndpoint.rejection(proposal, history), proposal)
	}
	const missed = "主机入口没抓到对应的回包。"
	const seen = "主机入口已抓到匹配的回包，ping 还是超时。"
	require.Empty(t, applicationEndpoint.rejection("主机入口未见回包。", history+"\n"+missed))
	require.Empty(t, applicationEndpoint.rejection("主机入口已抓到匹配的回包。", history+"\n"+seen))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection("主机入口未见回包。", history+"\n"+missed+"\n"+seen))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection("主机入口已抓到匹配的回包。", history+"\n"+seen+"\n之前看到的响应是备机的。"))

	previous := conversation{Original: pairedEchoQuestion, Facts: []string{feedback}, LastGuidance: "请核对主机入口。", LastComposed: true, AskedAt: 100}
	follow := func(text string) bool {
		p := modelInput{}
		return p.continueGuidance(ingress.Message{Text: text, CreatedAt: 110}, previous) != nil
	}
	require.True(t, follow(missed))
	require.True(t, follow(seen))
	for _, other := range []string{"备机入口未见回包。", "另一个后端，主机入口没有抓到回包。", "如果主机入口已看到回包。", "主机入口未见 TCP 响应。", "新问题，主机入口未见回包。"} {
		require.False(t, follow(other), other)
	}
	body := applicationEndpoint.fallback(history + "\n" + seen)
	require.Contains(t, body, "本机接收")
	require.NotContains(t, body, "入口没看到")
	require.Contains(t, applicationEndpoint.fallback(history), "两端先开始采集")
	require.Contains(t, applicationEndpoint.fallback(pairedEchoQuestion+"\n"+seen), "本机接收")
	require.Equal(t, ingressHit, observeProbe(history+"\n"+seen).Ingress)
	require.Empty(t, observeProbe(history+"\n如果主机入口已看到匹配回包，下一步查什么？").Ingress)
}

func TestIngressEvidenceProgressAndCorrections(t *testing.T) {
	const opening = "两台 NSAG 7.0.29.2 网关做主备，ping 同一个后端，主机能通，备机超时。后端出口已经确认给备机发了对应的回包，接下来查哪里？"
	const hypothesis = "如果我在备机实际入口看到了与后端出口同一轮、地址和标识都匹配的回包，但本机 ping 仍超时，先查哪里？"
	const pending = "我还没去备机上抓包。照现在的记录，能确定回包已经到备机了吗？"
	const matched = "这次两端一起抓了，备机实际入口已看到同一条回包，和后端出口的时间、地址、ICMP 标识和序号都对上了，备机 ping 还是超时。下一步怎么查？"
	const correction = "更正一下，备机入口那条回包是上一轮的。这一轮只确认后端已向备机发出响应。还能按本机接收异常处理吗？"
	prev := conversation{Original: opening, LastGuidance: "请核对备机实际入口。", LastComposed: true, AskedAt: 100}
	follows := func(text string) bool {
		p := modelInput{}
		return p.continueGuidance(ingress.Message{Text: text, CreatedAt: 110}, prev) != nil
	}
	for _, unrelated := range []string{
		"如果我在主机入口看到匹配回包，先查哪里？",
		"另一个后端，备机实际入口看到匹配的回包，下一步呢？",
		"如果备机入口没抓到 TCP 响应，下一步呢？",
		"新问题，备机入口看到回包，怎么查？",
		"我还没去主机上抓包。能确定回包到主机了吗？",
	} {
		require.False(t, follows(unrelated), unrelated)
	}
	history := opening
	for _, step := range []struct{ text, status string }{
		{"", ""}, {hypothesis, ""}, {pending, ""}, {matched, ingressHit}, {correction, ""},
	} {
		if step.text != "" {
			require.True(t, follows(step.text), step.text)
			prev.Facts = append(prev.Facts, step.text)
			history += "\n" + step.text
		}
		o := observeProbe(history)
		require.Equal(t, "备机", o.Node)
		require.True(t, o.ReplySent, step.text)
		require.Equal(t, step.status, o.Ingress, step.text)
		answer := applicationEndpoint.fallback(history)
		require.Contains(t, answer, "本机接收", step.text)
		if step.status == ingressHit {
			require.Contains(t, answer, "备机入口已看到匹配回包")
		} else {
			require.NotContains(t, answer, "备机入口已看到匹配回包")
			require.Contains(t, answer, "过滤条件")
		}
	}
}

func TestIngressDoesNotInventAMatchingPacket(t *testing.T) {
	const sent = pairedEchoQuestion + "\n后端已向主机发出响应。"
	for _, unlinked := range []string{
		"主机入口看到回包，还没有核实是哪一次的。",
		"如果主机入口抓到匹配的响应呢？",
		"假设这次两端都采集了，主机入口抓到对应回包，要怎么查？",
		"我在备机入口看到了匹配的回包。",
		"主机入口看到了匹配回包吗？",
	} {
		require.NotEqual(t, ingressHit, observeProbe(sent+"\n"+unlinked).Ingress, unlinked)
	}
	for _, update := range []string{"后端出口已给备机发了对应回包。", "如果后端出口确认给主机发了响应呢？", "后端出口能确认给主机发了回包吗？"} {
		require.False(t, observeProbe(pairedEchoQuestion+"\n"+update).ReplySent, update)
	}
	const hit = sent + "\n主机入口确认抓到匹配回包，ping 仍超时。"
	require.Equal(t, ingressHit, observeProbe(hit).Ingress)
	require.Equal(t, ingressHit, observeProbe(hit+"\n备机入口的回包是上一轮的。").Ingress)
	require.Empty(t, observeProbe(hit+"\n主机入口的回包属于上一次探测。").Ingress)
	require.Empty(t, observeProbe(hit+"\n更正，我还没去主机上抓包。").Ingress)
	require.Equal(t, ingressHit, observeProbe(hit+"\n如果我还没去主机上抓包，怎么查？").Ingress)
}

func TestProbeAddsOnlyMissingIngressDecision(t *testing.T) {
	const history = pairedEchoQuestion + "\n后端已向主机发出响应。"
	const unseen = "若主机入口未见匹配回包，请先核对采集接口、时段和过滤条件。"
	const seen = "如果主机入口已看到对应响应，继续核对主机本机接收和处理。"
	answer := applicationEndpoint.afterChange(history, unseen)
	require.Contains(t, answer, "本机接收")
	require.Equal(t, 1, strings.Count(answer, "过滤条件"))
	require.Equal(t, seen+unseen, applicationEndpoint.afterChange(history, seen+unseen))
	const missingAtEntry = "主机入口看不到，请核对采集接口、过滤表达式和抓取时段。"
	require.Equal(t, seen+missingAtEntry, applicationEndpoint.afterChange(history, seen+missingAtEntry))
	const disclaimer = "入口看到包不能证明本机接收正常。"
	require.Contains(t, applicationEndpoint.afterChange(history, disclaimer+unseen), "回包目的地址")
	require.Contains(t, applicationEndpoint.afterChange(history, seen), "过滤条件")
	withHit := history + "\n主机入口已看到匹配的回包。"
	next := applicationEndpoint.afterChange(withHit, "请按同次探测核对标识。")
	require.Contains(t, next, "本机接收")
	require.NotContains(t, next, "过滤条件")
	const pair = "两台网关 ping 同一后端，备机不通，主机能通。\n后端已收到备机请求。\n之前看到的是主机响应。"
	const covered = "后端已收到备机的请求。之前回包属于主机。按时间、地址、ICMP 标识和序号确认这一轮。只有后端确认对备机请求发出响应后，再对照备机入口。"
	added := applicationEndpoint.afterChange(pair, covered)
	require.Equal(t, 1, strings.Count(added, "收到备机"))
	require.Contains(t, added, "后端出口")
}

func TestEchoComparisonAlreadyCoversDecisionAndRetest(t *testing.T) {
	const question = pairedEchoQuestion + "\n后端收到了主机的请求。\n之前看到的回包是备机的。\n两台的 ICMP 标识和序号都不同，怎么判断后端有没有回主机？"
	const body = "请在后端同一采集点按实际地址、时间、ICMP 标识和序号配对。出现这条匹配的 echo reply，说明后端已对主机发出响应，下一步再对照主机入口采集。未见时先核对过滤条件。如需复测，请两端先开启采集，再由主机单独发起一次探测。"
	require.Equal(t, body+"\n\n请在后端出口核实是否发出响应。", applicationEndpoint.afterChange(question, body))
	complete := strings.Replace(body, "后端同一采集点", "后端出口同一采集点", 1)
	require.Equal(t, complete, applicationEndpoint.afterChange(question, complete))
	other := strings.ReplaceAll(body, "主机", "备机")
	require.Contains(t, applicationEndpoint.afterChange(question, other), "是否发出响应")
	const acrossSteps = "请按时间、地址、ICMP 标识和序号配对，方向要确认是从后端出口发出的。未见时核对采集和过滤范围；确认匹配回包已发出后，再对照主机入口同一时段是否收到来自后端目标地址、发往主机源地址的对应回包。"
	require.Equal(t, acrossSteps, applicationEndpoint.afterChange(question, acrossSteps))
	for _, change := range [][2]string{
		{"主机入口", "备机入口"}, {"主机源地址", "备机源地址"},
		{"确认匹配", "尚未确认匹配"}, {"匹配回包", "匹配请求"}, {"序号", ""},
	} {
		incomplete := strings.Replace(acrossSteps, change[0], change[1], 1)
		require.Contains(t, applicationEndpoint.afterChange(question, incomplete), "是否发出响应")
	}
}
