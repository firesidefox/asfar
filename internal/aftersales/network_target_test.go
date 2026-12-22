package aftersales

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestNetworkDestinationIsIndependentOfRole(t *testing.T) {
	const backend = "两节点检测到后端资源的网络，只有一台无法 ping"
	const cluster = "对端心跳网卡丢包，集群同步端口不通"
	const advice = "先对相同目标核对实际出口、地址和选路。"
	for _, question := range []string{backend, "访问应用服务器时链路不通", "网关探测上游服务超时"} {
		target := diagnosticTarget(question)
		require.True(t, target.conflicts(cluster), question)
		require.True(t, target.conflicts("对比心跳 IP 的路由和物理接口"), question)
		require.False(t, target.conflicts(advice))
		require.False(t, target.conflicts("分别看主机和备机的后端连接结果。"))
	}
	for _, question := range []string{cluster, "主备网络怎么检查", "后端 ping 异常，同时心跳 IP 丢包", "怎么配置后端 HTTP 参数", "前端接口异常"} {
		require.False(t, diagnosticTarget(question).conflicts(cluster), question)
	}
	require.True(t, diagnosticTarget(cluster).conflicts("检查连接应用服务器的超时设置"))
	require.False(t, diagnosticTarget(cluster).conflicts("后端检测正常、用户访问正常，不能证明心跳正常。先查心跳口的丢包。"))
	require.False(t, diagnosticTarget(backend).conflicts("即使心跳正常，也要查看到后端的路由。"))
	require.True(t, diagnosticTarget(cluster).conflicts("心跳超时。首先查看后端的访问日志。"))
	require.True(t, diagnosticTarget(backend).conflicts("先查后端，再核对心跳口是否正常。"))
	require.True(t, diagnosticTarget(backend).conflicts("后端无法访问。建议确认心跳正常。"))
	require.Equal(t, peerLink, diagnosticTarget("心跳口间歇性丢包。到后端的检测一直正常，用户访问也正常。"))
	require.Equal(t, applicationEndpoint, diagnosticTarget("心跳正常，但探测应用服务器超时。"))
	require.Equal(t, bothLinks, diagnosticTarget("心跳不正常，同时后端 ping 不通"))
	require.Equal(t, unspecified, diagnosticTarget("业务地址能访问，但同时也报错，对端心跳异常，两个目标怎么验证？"))
	require.Equal(t, unspecified, diagnosticTarget("后端正常吗？心跳口不通。"))
	require.False(t, diagnosticTarget(backend).unrelatedPassage("后端和心跳有不同的故障表现"))
	require.False(t, diagnosticTarget(backend).conflicts("无需主备切换，检查两端网络"))
}

func TestProbeEvidenceStages(t *testing.T) {
	const pair = "两台网关 ping 同一后端，主机不通，备机能通。"
	const received = "后端收到了主机的请求，但没看到响应。"
	const replied = "后端确认已发出响应，主机没有收到回包。"
	first := applicationEndpoint.fallback(pair)
	for _, status := range []string{"用户经 VPN 访问正常。", "用户实际访问该资源失败。"} {
		body := applicationEndpoint.fallback(pair + status)
		require.NotContains(t, body, "是否受影响")
		require.NotContains(t, body, "是否也受影响")
		require.Contains(t, body, "不同路径")
	}
	for _, status := range []string{"", "用户经 VPN 访问是否正常？", "尚未确认用户访问是否受影响。", "如果用户访问正常，怎么查？"} {
		require.Contains(t, applicationEndpoint.fallback(pair+status), "受影响？")
	}
	require.Equal(t, 1, strings.Count(first, "邻居"))
	require.Equal(t, 1, strings.Count(first, "是否收到请求"))
	for _, partial := range []string{received, "后端已收到请求，尚未确认是否发出响应。"} {
		second := applicationEndpoint.fallback(pair + "\n" + partial)
		require.Contains(t, second, "是否发出响应")
		require.Contains(t, second, "后端出口")
		require.Contains(t, second, "ICMP 标识和序号")
		require.NotContains(t, second, "是否收到请求")
		require.NotContains(t, second, "邻居")
	}
	const uncertainResponse = "后端收到了主机的请求，还不确定是否发出了响应。"
	require.True(t, probeResult(applicationEndpoint, uncertainResponse))
	require.NotContains(t, applicationEndpoint.fallback(pair+"\n"+uncertainResponse), "是否收到请求")
	third := applicationEndpoint.fallback(pair + "\n" + received + "\n" + replied)
	require.NotContains(t, third, "是否发出响应")
	require.Contains(t, third, "ICMP 标识和序号")
	require.Contains(t, third, "主机入口")
	for _, report := range []string{received, replied} {
		mixed := applicationEndpoint.fallback(pair + "业务 TCP 连接也超时。\n" + report)
		require.NotContains(t, mixed, "ICMP 标识和序号")
		require.Contains(t, mixed, "报文标识")
	}
	require.Contains(t, third, "入口")
	require.Contains(t, third, "沿途")
	require.Contains(t, third, "接口、时段和过滤条件")
	for _, unknown := range []string{"后端未收到请求。", "不确定后端是否发出响应。", "如果后端已发出响应呢？", "后端收到了备机的请求。", "后端收到请求了吗？", "后端发出了响应吗？"} {
		require.Contains(t, applicationEndpoint.fallback(pair+unknown), "是否收到请求", unknown)
	}
	peer := peerLink.afterChange("主备心跳丢包，后端检测正常。", "先查看两端角色。")
	require.Equal(t, "先查看两端角色。", peer)
	require.Empty(t, peerLink.rejection("对照心跳端口的链路状态。", "主备心跳 IP 偶尔 ping 不通。"))
	require.Equal(t, "probe_protocol", peerLink.rejection("请提供 ping 目标端口。", "主备心跳 IP 偶尔 ping 不通。"))
}

func TestRouteAndNeighborChecksDoNotProveTransmission(t *testing.T) {
	const q = "两台网关 ping 同一后端，备机不通，主机能通。"
	for _, body := range []string{
		"若备机选路和邻居均正常，说明请求已经发出：先在后端侧核对。",
		"主机的路由和邻居解析都正常，所以主机已发出 ICMP 请求。",
		"ARP 表项正常就能证明备机已发包。",
		"路由正确，表明探测包已从主机发出。",
	} {
		require.Equal(t, "probe_capture", applicationEndpoint.rejection(body, q), body)
	}
	for _, body := range []string{
		"选路和邻居均正常，不能说明请求已经发出。",
		"路由正常不代表备机已发包。",
		"若邻居正常，请核实请求是否已发出。",
		"路由和邻居正常，后端看到该次请求，说明请求已发出。",
		"路由检查正常。出口抓包记录显示主机已发出请求。",
	} {
		require.Empty(t, applicationEndpoint.rejection(body, q), body)
	}
}

func TestPairedPingDistinguishesRoutesFromPackets(t *testing.T) {
	const q = "两台NSAG网关由7.0.29.1升级至7.0.29.2版本后，对后端同一个资源进行网络检测时发现，主机无法ping通，但是备机可ping通"
	target := diagnosticTarget(q)
	require.Equal(t, applicationEndpoint, target)
	const original = "在后端侧核对这次请求的实际来源地址，与两台的选路结果对照，判断是否只有主机的源地址或路由被后端丢弃。"
	for _, advice := range []string{
		original,
		"核实后端是否丢弃了主机的路由。",
		"检查备机的路由是否被后端服务器丢弃。",
		"判断服务器是否将备机路由丢弃，先不要改配置。",
		"不能断定主机的路由被后端丢弃，但请核实后端是否丢弃备机的路由。",
		"无需登录控制台即可判断后端是否丢弃了主机的路由。",
	} {
		require.Equal(t, "probe_capture", target.rejection(advice, q), advice)
	}
	for _, advice := range []string{
		"请核对后端是否丢弃了来自主机源地址的 ICMP 请求。",
		"后端收到请求后，核对响应是否已发出，再核对回程路由。",
		"核对后端是否丢弃路由异常的报文。",
		"并非路由被后端丢弃。",
		"后端未见请求不代表路由被后端丢弃。",
		"不能据此认定后端丢弃了主机的路由。",
		"不要把这个现象解释为主机的路由被后端丢弃。",
	} {
		require.Empty(t, target.rejection(advice, q), advice)
	}
	require.Empty(t, target.rejection(original, "两台设备到同一后端的 TCP 连接超时。"))
	require.Empty(t, target.rejection(original, "网关 ping 后端不通。"))
}

func TestProbeCaptureObservationLimits(t *testing.T) {
	const question = "两台网关 ping 同一后端，主机不通，备机能通。\n后端收到了主机的请求。\n之前看到的响应是备机的。"
	for _, advice := range []string{
		"到后端出口抓包：用系统管理员 sys 登录管理台，进入「网络配置 → 网络诊断 → 数据包捕获」。",
		"在后端服务器上打开「网络配置 → 网络诊断 → 数据包捕获」。",
		"到后端出口抓包：用 NSAG 系统管理员登录，进入「网络配置 → 网络诊断 → 数据包捕获」。",
		"如需复测，请后端与网关先分别在「网络配置 → 网络诊断 → 数据包捕获」开始采集。",
		"网关和后端均在「网络配置 → 网络诊断」抓包。",
		"先从备机发起一次 ping，再启动抓包。",
		"只见请求、不见同标识符序号的应答：后端未对主机探测发出回包。",
		"只有主机请求、没有配对回包：说明后端未向这次请求回包；未见不等于未发出，需先确认采集范围。",
		"仅有备机的请求，说明后端没有发出响应。",
		"没有配对的响应，说明后端未发出应答。",
		"后端出口没抓到回包，说明后端没有发出响应。",
		"选“后端出口采集点未见响应”表示后端也未发出回包。",
		"采集窗口内没有匹配只说明这次没覆盖到，不等于设备没收到。",
		"采集窗口内未见包只能说明该范围未覆盖，不能判定后端未发出。",
		"未匹配只说明这次没覆盖到，不能据此判定后端未发出。",
		"入口没有抓到该 Echo Reply：断点在后端出口与主机入口之间。",
		"入口未见则断点在后端出口与备机入口之间。",
	} {
		require.Equal(t, "probe_capture", applicationEndpoint.rejection(advice, question), advice)
	}
	for _, advice := range []string{
		"后端出口由服务器管理员核对。在网关上进入「网络配置 → 网络诊断 → 数据包捕获」。",
		"后端与网关同时采集，网关在「网络配置 → 网络诊断 → 数据包捕获」操作。",
		"到后端出口核对，另在主用 NSAG 进入「网络配置 → 网络诊断 → 数据包捕获」。",
		"在后端出口核对，另在备机上进入「网络配置 → 网络诊断 → 数据包捕获」。",
		"先在备机上开始抓包，再发起一次 ping，最后停止抓包。",
		"不要先从备机发起一次 ping，再启动抓包。",
		"后端出口没抓到回包，不能证明后端没有发出响应。",
		"后端出口未见响应，不表示后端没有发出回包。",
		"未匹配只说明当前记录里未见对应回包，需要核实采集范围是否覆盖该接口。",
		"未见回包可能是没有覆盖回程接口，需要核实。",
		"只有主机请求、没有配对回包时，未见不等于未发出，先确认采集范围覆盖后端出口。",
		"仅有备机的请求，不能说明后端未发出响应。",
		"入口未见，不能判定断点在后端出口与主机入口之间。",
		"只见请求，需确认后端是否发出响应。",
	} {
		require.Empty(t, applicationEndpoint.rejection(advice, question), advice)
	}
	body := applicationEndpoint.fallback(question)
	require.Contains(t, body, "先开始采集")
	require.Contains(t, body, "再由主机")
	require.Contains(t, body, "过滤")
	require.Contains(t, body, "不能据此")
	require.Empty(t, applicationEndpoint.rejection(body, question))
}

func TestProbeMenuOwnershipAndRetestLimits(t *testing.T) {
	const q = "两台 NSAG 网关 ping 同一后端，备机不通，主机能通。\n后端收到备机的请求，但没看到响应。"
	for _, advice := range []string{
		"上述采集可在后端管理台的数据包捕获中完成。",
		"两端先开始采集；采集沿用后端管理台「网络配置 → 网络诊断 → 数据包捕获」。",
		"在备机确认入口，再登录业务服务器的管理台打开「数据包捕获」。",
		"再让备机单独探测。此时段内只有备机这一条请求，不会与主机混淆。",
		"由主机单独复测即可保证唯一归属。",
		"请先开启采集，再由主机单独向后端同一目标发起一次 ping，并按本次的 ICMP 标识符、序号、地址和时间与后端已配对的那条回包核对。",
		"重新探测后，将这次的响应与后端上次抓到的包比对。",
		"不能强行判断故障，重新探测后，将这次的响应与后端上次抓到的包比对。",
	} {
		require.Equal(t, "probe_capture", applicationEndpoint.rejection(advice, q), advice)
	}
	for _, advice := range []string{
		"后端由服务器管理员采集，备机管理台进入「网络配置 → 网络诊断 → 数据包捕获」。",
		"后端管理台不一定有数据包捕获功能。",
		"不要在后端管理台找数据包捕获。",
		"不要假设只有备机这一条请求。单独复测不能保证唯一归属。",
		"若能确认该时段只有备机这一条请求，再结合地址和时间核实。",
		"重新探测时，不能将这次的响应与后端上次抓到的包比对。",
		"先核对上次同一轮记录。若要复测，请两端先同时采集，再由备机单独发起一次 ping。",
		"先由两端开始采集，再由备机单独发起一次 ping，并与后端本轮抓到的回包比对。",
		"先请后端管理员核对服务器收发。网关侧到管理台打开「数据包捕获」。",
	} {
		require.Empty(t, applicationEndpoint.rejection(advice, q), advice)
	}
}

func TestProbeCapturePointOwnership(t *testing.T) {
	const owner = "两台 NSAG 网关 ping 同一后端，主机不通，备机能通。\n后端确认已发出响应，主机没有收到回包。"
	const standby = "两台 NSAG 7.0.29.2 网关 ping 同一后端，备机不通，主机能通。用户经 VPN 访问正常，怎么继续查？"
	const menu = "需要复测时，请两端先开始采集，再由主机单独向同一后端地址发起一次 ping；采集使用“网络配置 → 网络诊断 → 数据包捕获”，过滤条件收窄到该后端地址，时长覆盖一次复现。"
	const backend = "请后端管理员按其实际出口核对是否收到请求、是否发出响应。"
	const ingress = "后端已确认发出响应，下一处核对故障主机入口的 ICMP 回包。\n\n1. 在故障主机业务出接口做一次采集：先开始采集，再由该主机单独 ping 同一后端地址一次。"
	require.Equal(t, "probe_capture", applicationEndpoint.rejection(menu, owner+"\n之前看到的响应是备机的。"))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection(backend, standby))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection(backend, standby+"\n若已确认后端收发共用同一接口。"))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection(backend, standby+"\n已确认备机收发共用同一接口。"))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection(ingress, owner))
	for _, text := range []string{
		"请两端先开始采集，再由主机单独向同一后端地址发起一次 ping；网关侧采集使用“网络配置 → 网络诊断 → 数据包捕获”。",
		"主备两端同时采集，采集使用“网络配置 → 网络诊断 → 数据包捕获”。",
		"请两端先开始采集，再分别向同一后端地址发起一次 ping；采集使用“网络配置 → 网络诊断 → 数据包捕获”。",
		"请后端管理员按其实际出口核对是否发出响应。",
		"不要让后端管理员按实际出口核对是否收到请求、是否发出响应。",
		"请后端管理员按实际入口核对是否收到请求，按实际出口核对是否发出响应。",
		"若已确认后端收发共用同一接口，" + backend,
		"在故障主机业务出接口做一次采集，确认请求发出，再核对实际回程入口。",
		"核对故障主机入口的回包。在故障主机业务出接口采集请求，在实际入口采集回包。",
	} {
		require.Empty(t, applicationEndpoint.rejection(text, owner), text)
	}
	require.Empty(t, applicationEndpoint.rejection(backend, standby+"\n已确认后端收发共用同一接口。"))
	require.Empty(t, applicationEndpoint.rejection(ingress, owner+"\n已确认主机收发使用同一接口。"))
}

func TestProbeMustNotBorrowAnotherNodesSource(t *testing.T) {
	const q = "两台 NSAG 网关 ping 同一后端，备机不通，主机能通。"
	for _, unsafe := range []string{
		"若两台选到不同出接口或源地址，请让备机指定与主机相同的源地址再测一次。",
		"请在主机上使用备机的源 IP 再测。",
		"若两台源地址不同，在主机上用备机选中的那个实际源地址再做一次指定源地址的 ping（-I 后填该实际地址，不要用备机自身配置代替主机核对）。",
		"在备机侧使用主机选用的实际源 IP 复测。",
		"主机使用备机的源地址复测但不要改路由。",
		"主机用主机的源地址而备机用主机的源地址。",
	} {
		require.Equal(t, "probe_change", applicationEndpoint.rejection(unsafe, q), unsafe)
	}
	for _, safe := range []string{
		"不要让备机指定与主机相同的源地址再测一次。",
		"请对比主机和备机的源 IP 是否相同。",
		"请让主机和备机用各自的源地址探测同一个后端 IP。",
		"请让主机用主机选中的实际源地址再测。",
		"不能在备机上用主机选中的那个实际源地址重测。",
		"不建议让主机使用备机的源 IP。",
		"两台分别核对本次实际源地址与主机的源地址是否相同。",
	} {
		require.Empty(t, applicationEndpoint.rejection(safe, q), safe)
	}
}

func TestPairedProbeCaptureStaysWithinSiteRequest(t *testing.T) {
	const q = "两台网关 ping 同一后端，备机不通，主机正常。\n后端已收到备机请求。"
	const upload = "pcap 请上传后回传链接。"
	const container = "备机本机采集条件不足时，资料记载可进入 netman 容器确认是否可抓。"
	for _, advice := range []string{
		"抓包文件不要直接发到对话，请上传 Redmine 后回传链接。",
		"抓包文件请上传 Redmine 后回传链接。",
		"抓包是只读取证，请把 pcap 上传 Redmine 后回传链接。",
		"请创建工单。",
		upload, container,
	} {
		require.Equal(t, "probe_capture", applicationEndpoint.rejection(advice, q), advice)
	}
	for _, advice := range []string{
		"请记录抓包节点、接口、过滤条件和 pcap 文件。",
		"不要将 pcap 上传 Redmine。无需进入 netman 容器。",
		"请勿上传抓包文件。禁止进入容器，不必创建工单。",
		"请回传脱敏的时间、地址、ICMP 标识和序号。",
	} {
		require.Empty(t, applicationEndpoint.rejection(advice, q), advice)
	}
	const withFile = q + "怎样上传抓包文件？"
	const withContainer = q + "怎样进入 netman 容器抓包？"
	require.Empty(t, applicationEndpoint.rejection(upload, withFile))
	require.Empty(t, applicationEndpoint.rejection(container, withContainer))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection(upload, withContainer))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection(container, withFile))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection(upload, q+"不用上传抓包文件。"))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection("请勿上传 pcap，请进入 netman 容器。", q))
	require.Equal(t, "probe_capture", applicationEndpoint.rejection("请新建工单。", withFile))
	require.Empty(t, applicationEndpoint.rejection(container, "单台网关无法 ping 通后端。"))
}

func TestProbeReassignedResponseDoesNotAdvanceAnotherProbe(t *testing.T) {
	for _, pair := range [][2]string{{"主机", "备机"}, {"备机", "主机"}} {
		failed, healthy := pair[0], pair[1]
		q := "两台网关探测同一后端，" + failed + " ping 不通，" + healthy + "能通。"
		received := "后端收到了" + failed + "的请求。"
		reply := "后端确认已发出响应。"
		correction := "之前看到的响应是" + healthy + "的。"
		previous := q + "\n" + received + "\n" + reply
		require.Contains(t, applicationEndpoint.fallback(previous), failed+"入口")
		require.Contains(t, applicationEndpoint.fallback(q+"\n后端收到了"+healthy+"的请求。"), "是否收到请求")
		for _, update := range []string{received + correction, correction, "刚才的回包属于另一次探测。"} {
			require.True(t, probeResult(applicationEndpoint, update))
			history := previous + "\n" + update
			for _, text := range []string{applicationEndpoint.hint(history), applicationEndpoint.fallback(history),
				applicationEndpoint.afterChange(history, "继续核对。")} {
				require.Contains(t, text, "是否发出响应", history)
				require.Contains(t, text, "收到"+failed+"的请求")
				require.Contains(t, text, "ICMP")
				require.NotContains(t, text, "是否收到请求", history)
				require.NotContains(t, text, healthy+"入口", history)
			}
			require.NotContains(t, applicationEndpoint.fallback(history+"\n"+reply), "是否发出响应")
		}
		for _, update := range []string{correction + "吗？", "如果之前看到的响应是" + healthy + "的呢？", "后端收到了" + healthy + "的请求。", "之前看到的响应是" + failed + "的。"} {
			require.Contains(t, applicationEndpoint.fallback(previous+"\n"+update), "沿途", update)
		}
		other := "另一次探测，后端确认已发出响应。"
		require.Contains(t, applicationEndpoint.fallback(q+"\n"+received+"\n"+other), "是否发出响应")
		require.False(t, probeResult(applicationEndpoint, other))
		require.False(t, probeResult(applicationEndpoint, "如果，"+correction))
	}
}

func TestProbeKeepsRepliesWithTheirOwnRequest(t *testing.T) {
	for _, roles := range [][2]string{{"主机", "备机"}, {"备机", "主机"}} {
		failed, healthy := roles[0], roles[1]
		first := "两台网关 ping 同一后端，" + failed + "不通，" + healthy + "能通。\n"
		request := "后端已收到" + failed + "请求。"
		other := "后端收到" + healthy + "的请求，"
		reply := "后端确认已发出响应。"
		for _, observations := range []string{other + reply, other + "\n" + reply, "后端已向" + healthy + "发出响应。"} {
			_, sent := nextPacketCheck(first + observations)
			require.False(t, sent, observations)
			body := applicationEndpoint.fallback(first + request + "\n" + observations)
			require.Contains(t, body, "收到"+failed+"的请求", observations)
			require.Contains(t, body, "是否发出响应", observations)
			require.NotContains(t, body, "沿途", observations)
		}
		correction := "之前看到的是" + healthy + "响应。"
		require.True(t, probeResult(applicationEndpoint, correction))
		require.False(t, probeResult(applicationEndpoint, "之前看到的是"+healthy+"响应吗？"))
		history := first + request + "\n" + reply + "\n" + correction
		body := applicationEndpoint.fallback(history)
		require.Contains(t, body, "之前的回包属于"+healthy)
		require.Contains(t, body, failed+"入口")
		require.NotContains(t, body, "沿途")
		for _, next := range []string{"后端已向" + failed + "发出响应。", request + reply} {
			require.Contains(t, applicationEndpoint.fallback(history+"\n"+next), "沿途", next)
		}
	}
}

func TestProbeReplyOwnershipDoesNotProveReceipt(t *testing.T) {
	for _, tc := range []struct{ failed, owner, correction string }{
		{"主机", "备机", "之前看到的响应是备机的。"},
		{"备机", "主机", "之前看到的是主机响应。"},
	} {
		t.Run(tc.owner, func(t *testing.T) {
			history := "两台网关 ping 同一后端，" + tc.failed + "不通，" + tc.owner + "能通。\n后端已收到" + tc.failed +
				"请求，但没看到响应。\n后端确认已发出响应，" + tc.failed + "没有收到回包。\n"
			q := history + tc.correction
			for _, text := range []string{
				"之前的回包属于" + tc.owner + "，不能说明另一次请求已有响应。",
				"不能证明" + tc.owner + "已收到响应。",
				"如果" + tc.owner + "收到了回包，再核实入口。",
				tc.owner + "收到响应后，再对照抓包时间。",
				tc.owner + "已收到响应吗？",
				"请核对" + tc.owner + "是否收到了回包。",
				applicationEndpoint.fallback(q),
			} {
				require.Empty(t, applicationEndpoint.rejection(text, q), text)
			}
			claim := inlineText("**" + tc.owner + "之前收到的回包，不能证明" + tc.failed + "这次请求已有响应。**")
			for _, report := range []string{
				history + tc.owner + "入口抓包确认已收到响应。" + tc.correction,
				history + tc.owner + "收到了回包。\n" + tc.correction,
				q + "\n" + tc.owner + "已收到对应回包。",
				history + "如果，" + tc.correction,
			} {
				require.Empty(t, applicationEndpoint.rejection(claim, report), report)
			}
			for _, text := range []string{claim, tc.owner + "已收到响应。", tc.owner + "收到了回包。"} {
				require.Equal(t, "probe_capture", applicationEndpoint.rejection(text, q), text)
			}
			hypothesis := history + "如果" + tc.owner + "收到了回包，我该看哪里？\n" + tc.correction
			require.Equal(t, "probe_capture", applicationEndpoint.rejection(claim, hypothesis))
		})
	}
}

func TestProbeReplyOwnerDoesNotEstablishEchoFields(t *testing.T) {
	for _, pair := range [][2]string{{"主机", "备机"}, {"备机", "主机"}} {
		failed, healthy := pair[0], pair[1]
		q := "两台网关 ping 同一后端，" + failed + "不通，" + healthy + "能通。\n后端已收到" + failed +
			"请求。\n后端确认已发出响应。\n之前看到的是" + healthy + "响应。"
		claim := healthy + "响应与" + failed + "请求的标识符、序号不同，不能互相代替。"
		same := "两台的 ICMP 标识和序号都相同。"
		different := "两台的 ICMP 标识与序号均不一致。"
		for _, report := range []string{"", "如果两台标识和序号不同，怎么区分？", "两台的标识和序号相同吗？", "不能确定两台的标识和序号是否相同。", "另一个后端两台标识和序号不同。"} {
			for _, bad := range []string{claim, same, different, "主备的标识符和序号一样。", "两台的 ICMP 标识不同。", "主备序号相同。"} {
				require.Equal(t, "probe_capture", applicationEndpoint.rejection(bad, q+"\n"+report), report+bad)
			}
		}
		for _, ok := range []string{"如果标识符、序号相同，结合时间核对。", "不能假定两台标识和序号不同。", "标识和序号不同吗？", "请核对 ICMP 标识和序号是否相同。", "主备两台的请求可能不同。", applicationEndpoint.fallback(q)} {
			require.Empty(t, applicationEndpoint.rejection(ok, q), ok)
		}
		for _, tc := range []struct{ observation, allowed, rejected string }{
			{same, same, claim}, {different, "主机和备机的标识符、序号不同。", same},
			{"两台的 ICMP 标识相同，序号不同。", "主备序号不一样。", same},
			{"两台 ICMP 标识相同。", "两台的标识符一致。", "主备序号相同。"},
		} {
			history := q + "\n" + tc.observation + "怎么确认后端有没有回" + failed + "？"
			require.Empty(t, applicationEndpoint.rejection(tc.allowed, history))
			require.Equal(t, "probe_capture", applicationEndpoint.rejection(tc.rejected, history))
			body := applicationEndpoint.fallback(history)
			require.Contains(t, body, "不能只凭")
			require.Contains(t, body, "源和目标地址")
			require.Contains(t, body, "是否发出响应")
			require.Contains(t, body, "再由"+failed+"单独")
			require.Empty(t, applicationEndpoint.rejection(body, history))
		}
		require.Empty(t, applicationEndpoint.rejection(same, "两台设备检查 TCP 连接。"))
	}
}

func TestProbeEchoAddressComparison(t *testing.T) {
	const q = "两台网关 ping 同一后端，备机不通，主机能通。\n后端已收到备机请求。\n之前看到的是主机响应。"
	for _, bad := range []string{
		"请在后端出口按同一次探测核对：源地址、目标地址、ICMP 标识符、序号和时间都与备机这次探测一致的回包。",
		"请求源地址和回包源地址应相同。",
		"应答的目的地址与请求的目标地址一致。",
		"回包的源地址和目的地址必须与请求相同。",
		"请求的源、目的地址与响应一致。",
		"确保请求与响应方向一致。请求从主机到后端，响应从后端到主机。",
		"回包和请求的方向应该相同。",
		"保证请求包、应答包的报文方向保持一致。",
	} {
		require.Equal(t, "probe_capture", applicationEndpoint.rejection(bad, q), bad)
		require.Empty(t, applicationEndpoint.rejection(bad, "两台网关 TCP 连接后端失败。"))
	}
	for _, ok := range []string{
		"请求源地址和回包目的地址应相同，请求目标地址与应答源地址对应。",
		"不能要求回包的源地址和目的地址与请求相同。",
		"请求源地址和回包源地址不一致。",
		"在后端出口和备机入口核对同一条回包的源地址和目的地址是否一致。",
		"先核对与请求一致的标识符和序号，再看响应地址。",
		"不要以为请求与响应方向一致。两者应当反向配对。",
		"在同一处观察请求和响应的方向相反，在两处观察同一响应时方向一致。",
		"请求与响应方向不一致，请反向核对源、目的地址。",
	} {
		require.Empty(t, applicationEndpoint.rejection(ok, q), ok)
	}
	const ask = "你说地址一致，我应该拿备机请求的源地址和回包的源地址比，还是和回包的目的地址比？"
	for _, history := range []string{q, q + "\n后端确认已发出响应。"} {
		body := applicationEndpoint.fallback(history + "\n" + ask)
		require.Contains(t, body, "请求源地址与回包目的地址")
		require.Contains(t, body, "请求目的地址与回包源地址")
		require.Contains(t, body, "ICMP 标识和序号")
		require.Contains(t, body, "备机")
		require.Empty(t, applicationEndpoint.rejection(body, history+"\n"+ask))
		require.Equal(t, body, applicationEndpoint.afterChange(history+"\n"+ask, body))
		require.Equal(t, history == q, strings.Contains(body, "还不能确认后端已回复备机"))
	}
	const across = "同一条回包两处源地址和目的地址怎么核对？"
	body := applicationEndpoint.afterChange(q+"\n"+across, "请查后端源地址和目的地址。")
	require.Contains(t, body, "源对源、目的对目的")
	require.Contains(t, body, "回程转换前后的映射")
	require.Equal(t, body, applicationEndpoint.afterChange(q+"\n"+across, body))
}

func TestProbeEchoAddressQuestionScope(t *testing.T) {
	const pair = "两台网关 ping 同一后端，备机不通，主机能通。"
	const ask = "备机请求的源地址该跟回包的哪个地址比？"
	for _, tc := range []struct {
		original, text string
		keep           bool
	}{
		{pair, ask, true},
		{pair, "另一个后端，" + ask, false},
		{pair, "心跳链路上" + ask, false},
		{pair, "TCP 连接中" + ask, false},
		{pair, "回包的源地址怎么配置？", false},
		{"主备心跳 ping 不通。", ask, false},
		{"备机 ping 后端不通。", ask, false},
		{"主备 HTTP 连接后端超时。", ask, false},
	} {
		prev := conversation{Original: tc.original, LastGuidance: "请对照回包。", LastComposed: true, AskedAt: 100}
		p := modelInput{}
		got := p.continueGuidance(ingress.Message{Text: tc.text, CreatedAt: 102}, prev)
		require.Equal(t, tc.keep, got != nil, tc.original+tc.text)
	}
}

func TestProbeDoesNotRepeatCompleteReplyCheck(t *testing.T) {
	const q = "两台网关 ping 同一后端，主机不通，备机能通。\n后端收到了主机的请求，但没看到响应。"
	for _, body := range []string{
		"在后端实际回程出口核对是否有 Echo Reply 发出。再比对主机入口。",
		"请后端确认对应这次请求是否已发送响应。",
	} {
		require.Equal(t, body, applicationEndpoint.afterChange(q, body))
	}
	require.Contains(t, applicationEndpoint.afterChange(q, "请核实主机是否发出响应。"), "后端出口")
	const correction = "两台网关 ping 同一后端，备机不通，主机能通。\n后端已收到备机请求。\n之前看到的是主机响应。"
	const advice = "上次回包属于主机，先在后端出口确认有没有发往备机的回显应答。"
	require.Equal(t, advice, applicationEndpoint.afterChange(correction, advice))
}

func TestEchoReplyDecisionAlreadyCoversBackendExit(t *testing.T) {
	const q = "两台网关 ping 同一后端，备机不通，主机能通。\n后端已收到备机请求。\n之前看到的是主机响应。"
	const fields = "按时间、实际源和目标地址、ICMP 标识符和序号核对。"
	for _, decision := range []string{
		"后端出口确认已发出后，再到备机入口按同组标识符、序号和时段查找。",
		"后端出口匹配到对备机的响应，可确认后端已发出，转回备机入口对照。",
		"后端出口出现上述匹配的备机 Echo Reply，才可确认后端已回备机，下一步请到备网关入口核对。",
		"只有后端出口出现目的地址为备机实际源地址的 Echo Reply，才算确认后端已对备机这次请求发出响应。再到备机入口对照。",
	} {
		require.Equal(t, fields+decision, applicationEndpoint.afterChange(q, fields+decision))
	}
	for _, incomplete := range []string{
		"后端出口匹配到对主机的响应，再到主机入口对照。",
		fields + "后端出口出现备机的请求，查备机入口。",
		fields + "后端出口未见匹配响应，先核对采集范围。",
		fields + "后端出口出现给主机的响应，先看主机入口。",
		fields + "后端出口出现给主网关的响应，先看备机入口。",
	} {
		require.Contains(t, applicationEndpoint.afterChange(q, incomplete), "是否发出响应")
	}
}

func TestEchoReplyDecisionLinksMatchingResponseToFailedNode(t *testing.T) {
	const q = "两台网关 ping 同一后端，主机不通，备机能通。\n后端已收到主机请求。\n之前看到的是备机响应。"
	const details = "在后端同一采集点按时间、地址、ICMP 标识符和序号配对。"
	const decision = "判读：出现上述回包，说明后端已向主机发出响应，再到主机入口按相同地址对、标识序号与时间找匹配回包。"
	const scope = "请回传后端出口两方向的脱敏结果。"
	body := details + decision + scope
	require.Equal(t, body, applicationEndpoint.afterChange(q, body))
	for _, incomplete := range []string{
		details + decision,
		strings.Replace(decision, "标识序号", "序号", 1) + scope,
		strings.Replace(body, "向主机", "向备机", 1),
		strings.Replace(body, "主机入口", "备机入口", 1),
		strings.Replace(body, "出现上述回包", "未出现上述回包", 1),
		strings.Replace(body, "说明后端", "不能说明后端", 1),
	} {
		require.Contains(t, applicationEndpoint.afterChange(q, incomplete), "是否发出响应", incomplete)
	}
}

func TestProbeNeedsASharedWindowForBothGateways(t *testing.T) {
	const q = "两台NSAG网关由7.0.29.1升级至7.0.29.2版本后，对后端同一个资源进行网络检测时发现，主机无法ping通，但是备机可ping通"
	const one = "请同一时刻在主机管理台看请求是否发出。请后端核对同一时段是否收到请求。"
	require.Contains(t, applicationEndpoint.afterChange(q, one), "同一时段对同一后端 IP 做相同检测")
	const both = "请两台网关在同一时段测试同一后端，分别回传完整结果。"
	require.Equal(t, 1, strings.Count(applicationEndpoint.afterChange(q, both), "同一时段"))
}

func TestProbeImpactRequestKeepsThePathReminderWithoutRepeatingTheQuestion(t *testing.T) {
	const q = "两台 NSAG 升级至 7.0.29.2 后检测同一后端，主机 ping 不通，备机正常。"
	for _, ask := range []string{
		"请说明当前受影响的实际业务范围。",
		"请告知业务影响范围。",
		"请反馈目前受影响的业务范围。",
	} {
		body := applicationEndpoint.afterChange(q, ask)
		require.NotContains(t, body, "是否也受影响", ask)
		require.Contains(t, body, "不同路径")
	}
	for _, observation := range []string{
		"还未说明当前受影响的实际业务范围。",
		"暂时无法判断业务影响范围。",
		"请说明两台的配置范围。",
	} {
		require.Contains(t, applicationEndpoint.afterChange(q, observation), "是否也受影响", observation)
	}
}

func TestEchoAbsenceDoesNotEstablishNontransmission(t *testing.T) {
	const history = "两台网关 ping 同一后端，主机不通，备机能通。\n后端已收到主机请求。\n之前看到的是备机响应。\n我想对照后端出口和主机入口的同一条回包，如果中间有地址转换，两边的源地址和目的地址该怎么比？"
	// Complete v96 delivered prose, before the host appends the source.
	const body = `**同一条回包在两处对照时，报文方向不变：回包的源地址对源地址、目的地址对目的地址；中间有地址转换时，要按回程的实际地址映射逐段换算，不能要求两处记录的地址逐一相同。**

1. 后端出口：请记录这条 Echo Reply 的源地址、目的地址、ICMP 标识符与序号、时间。这是转换前的值：源地址是后端地址，目的地址是回程到达后端时看到的网关侧地址。

2. 主机入口：同一方向的对照中，源地址是网关侧回程发包时使用的地址，目的地址是主机本次探测的实际地址。请先向承担转换的设备核对本次报文回程转换前后的实际地址对，再把后端出口的这条回包按该映射换算成主机入口应看到的值，然后配对。

3. ICMP 没有端口，地址转换设备可能改写标识符；关联请求与响应要以实际地址、回程映射、序号和时间为主，不能只凭标识或序号判定归属，也不能因为两处标识不同就否定是同一条回包。上一轮后端看到的回包属于备机，仍未确认后端是否回复了主机这次探测。

复测时请两处先开始采集，再由主机单独向同一目标发起一次探测，网关侧采集接口要覆盖业务回程经过的接口。回传脱敏对照即可：后端出口请求与回包的地址、标识、序号、时间，主机入口的同一对记录，以及核实到的回程转换映射。主机入口未见匹配回包时，先核对采集范围，再判断为未发出。`
	require.Equal(t, "probe_capture", applicationEndpoint.rejection(inlineText(body), history))
	for _, text := range []string{
		"入口未见匹配回包，先核实采集条件，再判定后端没有发出响应。",
		"确认覆盖到位仍无匹配，才说明后端侧未发出该响应。",
		"在入口没抓到应答时，核对时间范围后就可以认定为后端没发包。",
	} {
		require.Equal(t, "probe_capture", applicationEndpoint.rejection(text, history), text)
	}
	for _, text := range []string{
		"主机入口未见匹配回包时，先核对采集范围，再判断后端是否发出。",
		"主机入口没看到响应，不能据此判定为后端未发出。",
		"入口未见响应，先核对采集范围，也不能直接判断后端没有发出响应。",
		"入口未见应答。后端人员确认本次没有发送响应。",
		"仍未见匹配报文时先核对接口、方向和时段是否覆盖本次探测，不要据此判定后端未发包。",
	} {
		require.Empty(t, applicationEndpoint.rejection(text, history), text)
	}
}

func TestEchoCaptureAdviceDistinguishesSameAndOppositePackets(t *testing.T) {
	for _, s := range []string{"回包的源地址和目的地址须与请求方向对应，即源对源、目的对目的。", "同一点对照请求和响应，源对源、目的对目的。"} {
		require.True(t, wrongEchoDirection(s), s)
	}
	for _, s := range []string{"不要把请求和回包按源对源、目的对目的配对。", "核对请求和回包，不是源对源、目的对目的。", "请求和回包方向相反。跨点同一回包，源对源、目的对目的。", "同一条回包跨两点比，源对源、目的对目的。"} {
		require.False(t, wrongEchoDirection(s), s)
	}
	const history = "两台网关 ping 同一后端，备机不通，主机能通。\n后端已收到备机请求，但没看到响应。"
	const fields = "先在后端确认实际出口和采集接口、时段、过滤条件。按时间、地址、ICMP 标识符和序号配对。"
	for _, decision := range []string{
		"后端确认已发出响应后，再在备机入口查看同一回包是否到达。",
		"若配到同标识、同序号的回包，说明后端已发出，下一步转到备机入口查同次回包。",
	} {
		require.Equal(t, fields+decision, applicationEndpoint.afterChange(history, fields+decision))
		wrong := fields + strings.Replace(decision, "备机入口", "主机入口", 1)
		require.Contains(t, applicationEndpoint.afterChange(history, wrong), "是否发出响应")
	}
}

func TestProbeSeparatesPhysicalPortsAndBusinessChecksFromEcho(t *testing.T) {
	const ping = "主备心跳 IP 偶尔 ping 不通。"
	const physical = ping + "交换机端口状态正常，网卡端口没有丢包。"
	const mixed = ping + "业务 TCP 连接也超时。"
	require.Contains(t, peerLink.hint(physical), echoHint)
	require.NotContains(t, peerLink.hint(mixed), echoHint)
	for _, tc := range []struct{ question, advice, reason string }{
		{physical, "请提供 TCP 握手记录。", "probe_protocol"},
		{physical, "核对心跳端口的错误计数，查看交换机端口状态。", ""},
		{ping, "请提供 ping 目标端口，业务连接另测。", "probe_protocol"},
		{ping, "另测 TCP 业务时核对连接端口，再提供 ping 握手记录。", "probe_protocol"},
		{ping, "如另测 TCP 业务，请核对业务端口。", ""},
		{ping, "先核对 ICMP 序号，另测 TCP 业务时记录端口。", ""},
		{mixed, "核对业务连接端口。", ""},
		{mixed, "请提供此次 ping 的目标端口。", "probe_protocol"},
	} {
		require.Equal(t, tc.reason, peerLink.rejection(tc.advice, tc.question), tc.advice)
	}
}

func TestMismatchedProbeIsNotSearchEvidence(t *testing.T) {
	e := retrieval.Evidence{ID: "first", Readable: true, DocumentID: "ha", Title: "双机", Excerpt: "请确认对端心跳接口可达。"}
	good := retrieval.Evidence{ID: "second", Readable: true, DocumentID: "net", Title: "网络诊断", Excerpt: "在业务出口查看发包方向。"}
	mixed := good
	mixed.DocumentID = "ha"
	mixed.ID = "third"
	r := retrieval.Result{Evidence: []retrieval.Evidence{e, good, mixed}}
	compactGitHits(&r, diagnosticTarget("主备对后端资源进行网络检测时超时"))
	require.Equal(t, []retrieval.Evidence{good, mixed}, r.Evidence)
	r = retrieval.Result{Evidence: []retrieval.Evidence{e, good}}
	compactGitHits(&r, diagnosticTarget("两个节点心跳网卡不通"))
	require.Equal(t, e, r.Evidence[0])
}

func TestGitAdjacentNavigation(t *testing.T) {
	hit := retrieval.Evidence{
		ID: "winner", SourceType: "document", Readable: true, DocumentID: "doc", MatchStart: 9,
		ReviewStatus: "approved", SourceRef: "kb/nine", ApplicableTo: "7.0.29.2", Excerpt: "检查业务出口",
	}
	before := hit
	before.ID, before.SourceRef, before.MatchStart, before.Excerpt = "prior", "kb/eight", 8, "按实际路径核对出口"
	for _, tc := range []struct {
		name   string
		change func(*retrieval.Evidence)
	}{
		{"adjacent", nil},
		{"other-kb", func(h *retrieval.Evidence) { h.SourceRef = "other/eight" }},
		{"other-version", func(h *retrieval.Evidence) { h.ApplicableTo = "7.0.29.1" }},
		{"gap", func(h *retrieval.Evidence) { h.MatchStart = 7 }},
		{"future", func(h *retrieval.Evidence) { h.MatchStart = 10 }},
		{"oversize", func(h *retrieval.Evidence) { h.Excerpt = strings.Repeat("x", 15000) }},
		{"non-answer", func(h *retrieval.Evidence) { h.ReviewStatus = "draft" }},
		{"unrelated", func(h *retrieval.Evidence) { h.Excerpt = "请确认对端心跳接口可达。" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := before
			if tc.change != nil {
				tc.change(&row)
			}
			r := retrieval.Result{Evidence: []retrieval.Evidence{hit, row}, Leads: []retrieval.Evidence{before}}
			_, starts := compactGitHits(&r, applicationEndpoint)
			require.Equal(t, []retrieval.Evidence{hit}, r.Evidence)
			require.Empty(t, r.Leads)
			switch tc.name {
			case "adjacent":
				require.Equal(t, gitNavigation{start: 8}, starts[hit.DocumentID])
			case "gap":
				require.Equal(t, gitNavigation{additional: []int{7}}, starts[hit.DocumentID])
			default:
				require.Empty(t, starts)
			}
		})
	}
}

func TestGitDistantNavigation(t *testing.T) {
	hit := retrieval.Evidence{
		ID: "winner", SourceType: "document", Readable: true, DocumentID: "doc", MatchStart: 31,
		ReviewStatus: "approved", SourceRef: "kb/a", ApplicableTo: "7.0.29.2", Title: "双机心跳检查", Excerpt: "排查主备心跳",
	}
	part := func(n int) retrieval.Evidence {
		row := hit
		row.ID, row.SourceRef, row.MatchStart = "other", "kb/b", n
		return row
	}
	foreign, wrong, draft, wiki, version, blank := part(1), part(2), part(3), part(4), part(5), part(6)
	foreign.SourceRef, wrong.Excerpt, draft.ReviewStatus = "kb2/a", "请查后端业务服务器的访问日志", "draft"
	wiki.PageRef, version.ApplicableTo, blank.Excerpt = "topic", "7.0.29.1", ""
	r := retrieval.Result{
		Evidence: []retrieval.Evidence{hit, foreign, wrong, draft, wiki, version, blank, part(0),
			part(7), part(7), part(8), part(30), part(42), part(55)},
		Leads: []retrieval.Evidence{part(12)},
	}
	_, starts := compactGitHits(&r, peerLink)
	require.Equal(t, []retrieval.Evidence{hit}, r.Evidence)
	require.Empty(t, r.Leads)
	require.Equal(t, gitNavigation{start: 30, additional: []int{7, 42}}, starts["doc"])
	require.Equal(t, 31, hit.MatchStart)
	for _, published := range []bool{true, false} {
		wire, err := json.Marshal(searchHitViews(r.Evidence, published, starts))
		require.NoError(t, err)
		if published {
			require.Contains(t, string(wire), `"match_start":30`)
			require.Contains(t, string(wire), `"additional_starts":[7,42]`)
			require.NotContains(t, string(wire), "other")
		} else {
			require.NotContains(t, string(wire), "additional_starts")
			require.Contains(t, string(wire), `"match_start":31`)
		}
	}
	require.Equal(t, []retrieval.Evidence{hit}, r.Evidence)
	for _, result := range []retrieval.Result{
		{Evidence: []retrieval.Evidence{hit}, Leads: []retrieval.Evidence{part(7)}},
		{Leads: []retrieval.Evidence{hit, part(7)}},
		{Evidence: []retrieval.Evidence{{Readable: true, DocumentID: "big", Excerpt: strings.Repeat("a", 8193)}, hit, part(7)}},
	} {
		_, nav := compactGitHits(&result, peerLink)
		require.Empty(t, nav)
	}
}

func TestNavigationLeadsDoNotAdvertiseCitationIDs(t *testing.T) {
	res := retrieval.Result{
		Evidence: []retrieval.Evidence{
			{ID: "granted", Readable: true, DocumentID: "d1", Excerpt: "正文"},
			{ID: "over-budget", Readable: true, DocumentID: "d2", MatchStart: 11, Excerpt: strings.Repeat("a", 8193)},
		},
		Leads: []retrieval.Evidence{{ID: "navigation-only", Readable: true, DocumentID: "d3", MatchStart: 13}},
	}
	compactGitHits(&res, unspecified)
	require.Len(t, res.Evidence, 1)
	require.Equal(t, "granted", res.Evidence[0].ID)
	require.Len(t, res.Leads, 2)
	var tools turnTools
	q := retrieval.Query{ProductID: "nsag"}
	for i := range res.Leads {
		tools.retainLead(q, &res.Leads[i])
		require.True(t, tools.documents[documentGrant(q, res.Leads[i].DocumentID)])
	}
	require.Empty(t, tools.evidence)
	require.Equal(t, "d2", res.Leads[0].DocumentID)
	require.Equal(t, 13, res.Leads[1].MatchStart)
	encoded, err := json.Marshal(res.Leads)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "evidence_id")
	require.NotContains(t, string(encoded), "excerpt")
}

func TestRetrievalDiagnosticsDistinguishUnreadableResults(t *testing.T) {
	r := retrieval.Result{Status: "empty", NoEligibleSources: true}
	require.Equal(t, "no_eligible_sources", retrievalOutcome(r, 0))
	r.NoEligibleSources = false
	require.Equal(t, "empty", retrievalOutcome(r, 0))
	require.Equal(t, "off_target", retrievalOutcome(r, 2))
	r.Leads = []retrieval.Evidence{{ID: "lead"}}
	require.Equal(t, "leads_only", retrievalOutcome(r, 2))
	r.Status = "partial"
	require.Equal(t, "partial", retrievalOutcome(r, 2))
}

func TestConnectivityInvestigationDoesNotAuthorizeChanges(t *testing.T) {
	for _, instruction := range []string{
		"建议断开心跳线后观察。", "拔掉心跳网线试试。", "先关闭心跳口再测。",
		"两台都要查看成功记录，需在各自管理地址逐台串行安装。",
		"建议直接切换主备后复测。", "可以重启网关试试。", "请修改默认路由再测。",
		"先安装对应补丁。", "需要回退到升级前的版本。", "按发布记录更换路由。",
	} {
		require.True(t, applicationEndpoint.proposesChange(instruction), instruction)
		require.True(t, peerLink.proposesChange(instruction), instruction)
		require.False(t, unspecified.proposesChange(instruction), instruction)
	}
	for _, text := range []string{
		"不要断开心跳线。", "检查心跳线是否断开。", "页面显示心跳断开。",
		"不用切换主备。", "不需要重启网关。",
		"核对两台设备各自安装记录、安装包名称、补丁号。", "先不切换主备，不改路由。",
		"检查是否发生过重启。", "请确认已安装补丁号，保留现状。", "不要安装补丁。先看后端是否收包。",
	} {
		require.False(t, applicationEndpoint.proposesChange(text), text)
	}
}
