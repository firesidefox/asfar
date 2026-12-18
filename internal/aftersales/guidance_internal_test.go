package aftersales

import (
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestGuidanceRepairKeepsOrderedSubset(t *testing.T) {
	original := []string{"A", "B", "B", "C"}
	require.True(t, keptCitations([]string{"A", "C"}, original))
	require.True(t, keptCitations([]string{"B"}, original))
	for _, ids := range [][]string{nil, {"A", "D"}, {"B", "A"}, {"B", "B"}} {
		require.False(t, keptCitations(ids, original), ids)
	}
}

func TestPublishedGuidanceChecksRequiredCommandArguments(t *testing.T) {
	const excerpt = "核对当前配置。执行 `net show table <TableId>` 或 `device inspect <名称>`。" +
		"可执行 `device status [name]`。另有 `device list` 和 `device list <name>`。字段 `set Host <value>`。"
	tools := turnTools{evidence: map[string]citation{"A": {item: retrieval.Evidence{Title: "检查", Excerpt: excerpt}}}}
	for _, tc := range []struct {
		text, reason string
	}{
		{"依次执行 `device list`、`net show table`。", "missing_argument"},
		{"运行 `device inspect`。", "missing_argument"},
		{"\n```text\nnet show table\n```", "missing_argument"},
		{"记录实际表号，按表号核对路由。", ""},
		{"核对 `set Host` 字段的实际值。", ""},
		{"执行 `device status`。", ""},
		{"执行 `device list`。", ""},
		{"执行 `device inspect nodeA`。", ""},
		{"执行 `device inspect <名称>`。", "restricted_markup"},
		{"\n```text\ndevice status >=3.2.1\n```", "restricted_markup"},
		{"执行 `device status > result.log`。", "restricted_markup"},
		{"查看 192.168.1.1 的输出。", "private_or_invalid"},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**核对当前配置。** " + tc.text, EvidenceIDs: []string{"A"},
		})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestHTTPHeadersDoNotEstablishBodyContents(t *testing.T) {
	tools := turnTools{evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "反向代理", Excerpt: "查看响应正文。"}},
	}}
	for _, tc := range []struct{ text, reason string }{
		{"状态码和 Content-Type 只能说明反代这条链路没拿到 CSS、返回的是 HTML 正文。", "response_body_inference"},
		{"响应头证明正文是验证码图片。", "response_body_inference"},
		{"响应头不能证明正文是图片。", ""},
		{"响应头只说明类型而不能证明正文是图片。", ""},
		{"Content-Type 只说明声明的类型，正文可能是登录页。", ""},
		{"响应头与实际正文均已核实。用户在预览中确认正文是登录页。", ""},
		{"状态码说明请求失败，需检查正文是否为错误页。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**查看响应正文。** " + tc.text, EvidenceIDs: []string{"A"},
		})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestProbeCollectsMissingContextAfterChange(t *testing.T) {
	tools := turnTools{probe: applicationEndpoint, evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "网络", Excerpt: "核对出接口和源地址。"}},
	}}
	for _, tc := range []struct {
		question string
		ask      bool
	}{
		{"升级到 2.1 版本后，后端网络检测不通", true},
		{"计划升级到 2.1 版本后再测后端", false},
		{"后端网络检测不通", false},
		{"升级后后端网络检测不通，用户访问正常，已核对安装包和补丁号", false},
	} {
		tools.question = tc.question
		reply, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对出接口和源地址。**", EvidenceIDs: []string{"A"}})
		require.Empty(t, reason)
		if tc.ask {
			require.Contains(t, reply, "实际访问")
			require.Contains(t, reply, "补丁号")
		} else {
			require.NotContains(t, reply, "实际访问")
			require.NotContains(t, reply, "补丁号")
		}
	}
}

func TestProbeGuidanceSeparatesCautionsAndChecksFromClaims(t *testing.T) {
	tools := turnTools{probe: applicationEndpoint, evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "网络", Excerpt: "核对出接口和源地址。"}},
	}}
	for _, tc := range []struct{ text, reason string }{
		{"主备结果不同只说明两台本机的出网路径不一致。", "probe_inference"},
		{"两台探测一通一断，表明两台路由不同。", "probe_inference"},
		{"仅主机没有收到响应，证明回程异常。", "probe_inference"},
		{"主机已发出但无回包，方向在后端回程或中间网络对该源地址。", "probe_inference"},
		{"后端收到了请求，所以问题在回程。", "probe_inference"},
		{"只有主机未收到响应，不能据此判定问题在回程。", ""},
		{"若后端确认已发出响应而主机未收到，再核对回程路由。", ""},
		{"也可能是回程路径上的策略丢包。", ""},
		{"两端的探测结果不同，不能据此说明两台出网路径不一致。", ""},
		{"本机探测与用户经网关访问的路径可能不同。", ""},
		{"主备结果不同，说明出网路径可能存在差异。", ""},
		{"若核实两端出口不同，请分别查看对应接口。", ""},
		{"网络页面不会自动同步，须在从节点单独修改。", "probe_change"},
		{"需要在备机上手动修改配置后再测。", "probe_change"},
		{"暂时不要在从节点单独修改配置。", ""},
		{"无需在从节点单独修改。但要在备机上手动修改配置。", "probe_change"},
		{"查看从节点的修改记录。", ""},
		{"请先不要切换主备、修改路由或重启设备。", ""},
		{"不要先切换主备。核对实际业务是否可用。", ""},
		{"查看高可用状态，确认用户能否正常访问。", ""},
		{"不切换主备，建议重启设备。", "probe_change"},
		{"不得不切换主备。", "probe_change"},
		{"不要先切换主备、修改路由后再测。", "probe_change"},
		{"不要切换主备。请删除配置。", "unsafe_operation"},
		{"核对业务是否可用，当前版本支持此功能。", "unverified_claim"},
		{"高可用状态正常，当前版本已修复。", "unverified_claim"},
		{"该功能在本版本可用。", "unverified_claim"},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**核对出接口和源地址。** " + tc.text, EvidenceIDs: []string{"A"},
		})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestProbeAdviceMatchesTheReportedProtocol(t *testing.T) {
	const ping = "两台网关 ping 后端结果不同。"
	tools := turnTools{probe: applicationEndpoint, evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "网络", Excerpt: "核对两端记录。"}},
	}}
	for _, tc := range []struct{ question, advice, reason string }{
		{ping, "回传连接目标和现场端口，以及能说明有无握手的截图。", "probe_protocol"},
		{ping, "过滤表达式再叠加 port 加端口。", "probe_protocol"},
		{ping, "请提供 TCP 三次握手截图。", "probe_protocol"},
		{ping, "同时查看交换机端口的错误计数和丢包变化。", ""},
		{ping, "查看物理端口状态，另请提供目标端口。", "probe_protocol"},
		{ping, "不用切换主备，请提供 TCP 握手截图。", "probe_protocol"},
		{ping, "ICMP 不使用端口，也不需要握手。按标识符和序号对照。", ""},
		{ping, "如另测 TCP 业务，请核对业务端口。", ""},
		{ping + "业务 TCP 连接也超时。", "核对连接端口。", ""},
		{"访问后端应用超时。", "查看握手情况。", ""},
		{ping, "如果目标直连，核对该接口地址是否与目标同网段，并确认下一跳解析正常。", "probe_neighbor"},
		{ping, "目标直连时查目标邻居，经路由时查下一跳解析状态。", ""},
		{ping, "若不是直连，先核对下一跳解析。", ""},
	} {
		tools.question = tc.question
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**核对两端记录。** " + tc.advice, EvidenceIDs: []string{"A"},
		})
		require.Equal(t, tc.reason, reason, tc.advice)
	}
}

func TestPairedProbesRequestMissingObservations(t *testing.T) {
	const pair = "主机探测后端不通，备机能通。"
	const pairedEvidence = "主备在同一时段检测同一后端 IP，已提供两端完整结果。"
	for _, tc := range []struct {
		question, body string
		want, avoid    []string
	}{
		{pair, "用户经网关访问和本机探测可能走不同路径。", []string{"实际访问", "同一时段", "完整结果", "报错"}, []string{"补丁号"}},
		{pair, "先确认下一跳可达，查看网卡链路状态。", []string{"邻居", "直连", "下一跳", "是否收到请求", "是否发出响应"}, nil},
		{pair, "直连查目标，跨网段查下一跳的 ARP 表。确认后端是否收到请求、是否发出响应。", nil, []string{"邻居", "是否收到请求", "是否发出响应"}},
		{pair + "后端收到了主机的请求，但没看到响应。下一跳邻居解析正常。", "需要进一步对照。", []string{"是否发出响应"}, []string{"是否收到请求", "邻居"}},
		{pair + "后端确认已发出响应，主机没有收到回包。", "再核对返回方向。", nil, []string{"是否收到请求", "是否发出响应"}},
		{pair + "升级后，未在同一时段检测，还没拿到完整输出，尚未核对安装包和补丁号。", "保留现场。", []string{"同一时段", "完整结果", "补丁号"}, nil},
		{pair + "还不确定后端是否收到请求，未查看邻居表。", "先核实。", []string{"是否收到请求", "邻居"}, nil},
		{pair + "用户访问正常。", "请两台在同一时段测试。", []string{"完整结果"}, []string{"实际访问", "同一时段"}},
		{pair + "业务访问失败。", "请回传两端完整输出。", []string{"同一时段"}, []string{"实际访问", "完整结果"}},
		{pair + pairedEvidence, "请确认用户通过 VPN 访问是否受影响。", nil, []string{"实际访问", "同一时段", "完整结果"}},
		{pair + pairedEvidence, "本机探测不能证明用户访问正常。", []string{"实际访问"}, []string{"同一时段", "完整结果"}},
		{pair + pairedEvidence, "不能据此判断用户实际访问是否正常。", []string{"实际访问"}, nil},
		{"两台检测业务地址时有一台 ping 不通。", "请检查双方出口。", []string{"实际访问"}, nil},
		{"后端探测失败", "请核对源地址。", nil, []string{"同一时段", "完整结果"}},
	} {
		answer := applicationEndpoint.afterChange(tc.question, tc.body)
		extra := strings.TrimPrefix(answer, tc.body)
		for _, v := range tc.want {
			require.Contains(t, extra, v, tc.question)
		}
		for _, v := range tc.avoid {
			require.NotContains(t, extra, v, tc.question)
		}
	}
}
