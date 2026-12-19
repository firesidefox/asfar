package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/stretchr/testify/require"
)

const pairedEchoQuestion = "两台 NSAG 7.0.29.2 网关 ping 同一后端，主机不通，备机能通。"
const checkedEchoPaths = "两台出接口、源地址和路由已核对，下一跳邻居解析正常。后端收到了主机请求，但没看到响应。"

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
