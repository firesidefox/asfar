package aftersales

import (
	"regexp"
	"strings"
)

// Only narrow an explicit connectivity question. Equipment roles alone do
// not establish which link was tested. Mixed cases keep all candidates.
type probeTarget uint8

const (
	unspecified probeTarget = iota
	applicationEndpoint
	peerLink
	bothLinks
)

const heartbeatLoss = `心跳(?:口|线|网卡|接口|链路)?(?:已经?|突然|频繁|间歇性|反复|持续|仍然?|还是|依然|继续)?(?:断开|中断)`

var (
	connectivity      = regexp.MustCompile(`(?i)\b(?:ping|icmp|traceroute)\b|连通|探测|不通|丢包|不可达|超时|网络检测|路由|网络诊断|链路`)
	backendEndpoint   = regexp.MustCompile(`(?i)后端|上游服务|应用服务器|业务服务器|资源服务器|业务地址|目标资源|upstream`)
	clusterLink       = regexp.MustCompile(`(?i)心跳|同步(?:口|网卡|端口|链路|网络|接口)|keepalived|vrrp`)
	heartbeatOutage   = regexp.MustCompile(heartbeatLoss)
	plannedHeartbeat  = regexp.MustCompile(`(?:拟|(?:计划|准备|打算|模拟|假设|如果|假如|若)[^，,。；;！？?但\n]{0,16}?)(?:` + heartbeatLoss + `|` + disconnectHeartbeat + `)`)
	probeFault        = regexp.MustCompile(`超时|不通|不可达|不正常|丢包|中断|异常|` + heartbeatLoss)
	noProbeFault      = regexp.MustCompile(`(?:无|没有)(?:丢包|异常|超时)$`)
	persistentFault   = regexp.MustCompile(`(?:仍然?|还是|依然|继续)(?:有|会|出现)?(?:超时|不通|不可达|不正常|丢包|中断|断开|异常)`)
	ambiguousStatus   = regexp.MustCompile(`不|未|非|无|否|时而|偶尔|有时|异常|超时|丢包|报错|故障|失败|中断|断开|之前|原来|以前|如果|假设|？|\?`)
	confirmedProbe    = regexp.MustCompile(`(^|[，,。；;\n])\s*(?:用户|您|你|现场)?已经?确认(?:过)?`)
	checkAction       = regexp.MustCompile(`检查|核对|确认|查看|验证|排查|建议|请|执行|尝试|先查|对比|是否|需|应当`)
	operationalChange = regexp.MustCompile(`(?:逐台|串行|批量)安装|安装(?:对应|该|最新|此|指定)?补丁(?:$|[。！,，；;\s]|后|再)|` + routeChange + `|` + nodeChange + `|` + disconnectHeartbeat + `|切换主备|主备切换后|重启(?:系统|服务|设备|网关|主机|备机)|回退到`)
	probeClause       = regexp.MustCompile(`[^，,。；;！？：:\n]+`)
	probeCaution      = regexp.MustCompile(`^(?:请|也)?(?:暂时|先|暂)?(?:不要|不得|不应|无需|不用|不需要|避免|禁止|不建议|勿|不)(?:先|直接|主动|随意|盲目|为此)?` + cautionAction + `(?:[、或和]` + cautionAction + `)*$`)
	probeCheck        = regexp.MustCompile(`(?:核对|确认|检查|查看)(?:实际|当前)?(?:(?:业务|服务|链路)是否可用|用户能否(?:正常)?访问|高可用(?:状态|告警|事件))`)
	afterUpgrade      = regexp.MustCompile(`(?:升(?:级)?(?:到|至)\s*[Vv]?\d+(?:\.\d+)+\s*(?:版本)?|升级|安装补丁|打补丁)\s*(?:完成|成功|之)?后|已经?升级`)
	uncertainUpgrade  = regexp.MustCompile(`如果|假如|假设|计划|准备|打算|预计|尚未|未升级|没有升级|是否`)
	pathVerdict       = regexp.MustCompile(`(?:说明|表明|证明|判定|断定|意味着|可见|根因是|原因是).{0,20}?(?:路径|选路|路由|出口|回程).{0,8}?(?:不同|不一致|差异|异常|有误|错误|故障|有问题|存在问题|不通|丢包)|` +
		`(?:判断|判定|认定|断定|确定|说明|表明|证明)(?:为|是)?(?:(?:物理|心跳)?链路(?:问题|故障|异常|正常)|心跳(?:机制)?正常)|` +
		`(?:方向在|问题在|故障在|原因在|根因在|锁定|就是)(?:后端|目标端|服务器)?(?:回程|回包路径|返回路径|(?:物理|心跳)?链路)`)
	uncertainVerdict = regexp.MustCompile(`(?:不能|不要|无法|不足以|不代表|并非|并不|未能|尚未|可能|能否|是否|不)(?:据此|直接|仅凭.{1,6}|就|完全|足以)?(?:判定|断定|确定|说明|证明)?$`)
	pathHypothesis   = regexp.MustCompile(`可能|或许|也许|是否|有无|疑似|不一定|未必`)
	businessResult   = regexp.MustCompile(`(?i)(?:(?:用户|客户端|VPN).{0,16}(?:访问|使用|连接).{0,10}|业务(?:访问|使用|运行|连接)?(?:也|仍然|仍|已|未)?)(?:正常|失败|超时|异常|受影响|不受影响|可用|不可用|中断|不通)|用户(?:无法|不能)访问`)
	impactUnknown    = regexp.MustCompile(`(?:不能|无法|不足以|尚未)(?:据此|直接)?(?:判断|证明|推断|确定|确认|说明|判定)|不代表|不确定|不清楚`)
	businessRequest  = regexp.MustCompile(`(?i)(?:用户|业务|客户端|VPN).{0,24}(?:是否|能否|有无|有没有)|(?:确认|反馈|记录|回传|核对).{0,12}(?:用户|业务|客户端|VPN).{0,24}(?:结果|情况|影响|状态)|` +
		`请(?:说明|告知|反馈)(?:当前|目前)?(?:受影响的(?:实际)?业务范围|业务影响范围)`)
	pairedProbe       = regexp.MustCompile(`主、?备|主机.{0,36}备机|备机.{0,36}主机|两台|两个?节点|双机|各节点`)
	probeWindow       = regexp.MustCompile(`同一(?:个)?时(?:间|段|刻|点)|相近(?:的)?时(?:间|段|刻)|同时(?:间窗|探测|检测|测试)`)
	probeMissing      = regexp.MustCompile(`还没|尚未|没有拿到|没拿到|未(?:在|确认|提供|检查|核对|查看|拿到|获取)|不确定|不清楚`)
	neighborCheck     = regexp.MustCompile(`(?i)邻居|\b(?:arp|ndp)\b|ip\s+neigh|ARP表|NDP表`)
	endpointReceived  = regexp.MustCompile(endpointPrefix + `(?:收到了?|接收到|看到)(?:来自)?(?:(主机|备机)的?|网关的?)?(?:ICMP\s*)?(?:请求包?|探测包)` + endpointEnd)
	endpointReplied   = regexp.MustCompile(endpointPrefix + `(?:(?:向|给)(主机|备机))?(?:(?:发出了?|发了|发送了?|返回了?)(?:对应的?)?(?:响应包?|应答|回包)|已回包|回包了)` + endpointEnd)
	failedProbeNode   = regexp.MustCompile(`(?i)(?:^|[，,。；;\s])(?:只有|仅|但(?:是)?)?(主机|备机)\s*(?:(?:无法|不能)\s*ping|(?:(?:ping|探测|检测)\s*(?:同一(?:个)?)?(?:后端|目标)?\s*)?(?:不通|超时|不可达|丢包|失败))`)
	reassignedReply   = regexp.MustCompile(correctionPrefix + `(?:响应包?|应答|回包)(?:其实|实际)?(?:是|来自|属于)(主机|备机|另一次探测)的?[。！!]?$`)
	reassignedOwner   = regexp.MustCompile(correctionPrefix + `(?:其实|实际)?是(主机|备机|另一次探测)的?(?:响应包?|应答|回包)[。！!]?$`)
	receiptClaim      = regexp.MustCompile(`(?i)(?:^|[。；;\n])\s*(主机|备机)(?:侧|入口)?(?:之前|此前|先前|刚才)?(?:已经?接?收到[了的]?|接?收到[了的])` + replyPacketEnd)
	receiptReport     = regexp.MustCompile(`(?i)(?:^|[，,。；;\n])\s*(?:在|抓包确认|已经?确认)?(主机|备机)(?:侧|入口|这边)?(?:抓包确认|确认|之前|此前|先前|刚才)?(?:已经?|确实)?(?:接?收到|看到|抓到)了?的?` + replyPacketEnd)
	uncertainPacket   = regexp.MustCompile(`^\s*(?:假如|如果|假设|可能是|不确定|怀疑|是否)`)
	differentProbe    = regexp.MustCompile(`另一次(?:探测|检测|测试)|另一个(?:后端|目标)`)
	checkReceipt      = regexp.MustCompile(`(?:目标|后端|服务器).{0,12}(?:是否|有没有|有无|能否).{0,6}(?:收到|接收|看到)`)
	checkReply        = regexp.MustCompile(`(?i)(?:(?:后端|目标|服务器)[^。；;\n]{0,36}(?:是否|有没有|有无|能否).{0,6}(?:发出|发送|返回|回包|响应|回显应答|应答)|(?:是否有?|有没有|有无)\s*echo reply\s*(?:发出|发送|返回))`)
	backendMenu       = regexp.MustCompile(`(?:在|到|从)(?:后端|目标端|业务服务器)[^。；;\n]{0,50}?(?:网络配置\s*→\s*网络诊断|进入.{0,10}数据包捕获)`)
	serverConsole     = regexp.MustCompile(`(?:后端(?:服务器)?|目标端|业务服务器)的?管理台(?:的|中|里|上|进入|打开|使用|选择|[「“\s])*(?:网络配置|网络诊断|数据包捕获)`)
	onlyProbe         = regexp.MustCompile(`(?:只有|只会有)(?:主机|备机)(?:的|这)?一条请求|不会与(?:主机|备机)混淆|(?:单独|单台)(?:复测|探测)(?:即)?可保证唯一归属`)
	renewProbe        = regexp.MustCompile(`(?i)复测|重(?:新)?(?:测|探测)|发起一次\s*(?:ping|探测)`)
	previousPacket    = regexp.MustCompile(`(?:与|和|拿|用)(?:后端)?(?:已配对的那条|上次(?:抓到)?的|上一轮的|之前的|原来那条|旧的)(?:回包|响应|包|记录)(?:进行)?(?:核对|配对|比对|对照|对齐)`)
	sharedProbeMenu   = regexp.MustCompile(`(?:(?:后端|服务器)(?:和|与|、)(?:网关|主机|备机)|(?:网关|主机|备机)(?:和|与|、)(?:后端|服务器))(?:两端|双方)?(?:先|都|各自|均|分别|同时|一起|在|进入|打开|登录|管理台|使用|[「“\s]){1,12}网络配置\s*→\s*网络诊断`)
	peerSource        = regexp.MustCompile(`(?i)(主机|备机)(?:上|侧)?(?:指定|使用|设置|改用|选择|用)(?:与|和)?(主机|备机)(?:相同|一样|选[中用择])?的?(?:那个|该)?(?:实际)?源(?:地址|\s*IP)`)
	missingCoverage   = regexp.MustCompile(`(?:没有匹配|未匹配|未见(?:包|响应|回包)?|没抓到回包)[，,\s]*(?:只|只能|就)?(?:说明|证明|表明)(?:本次|这次|该范围|采集范围)?(?:未|没|没有)覆盖`)
	gatewayContext    = regexp.MustCompile(`(?i)(?:在|到|从)\s*(?:主用|备用|主、?备)?\s*(?:网关|NSAG|主机|备机|主用设备|备用设备)`)
	lateCapture       = regexp.MustCompile(`(?i)(?:^|[。；;\n])\s*请?先[^，,。；;\n]{0,20}\bping\b[^，,。；;\n]{0,12}[，,]\s*再(?:开始|启动|开启)(?:抓包|采集)`)
	captureVerdict    = regexp.MustCompile(`(?:[只仅][见有](?:(?:主机|备机)的?)?请求|未见|不见|(?:没(?:有)?|未)(?:看到|抓到)|没有(?:配对|匹配|对应)的?(?:回包|响应|应答))[^。；;\n]{0,22}[：:，,]\s*(?:说明|证明|表明|可见|所以|因此)?(?:(?:后端|目标端|服务器)(?:并)?(?:未|没有|没)[^，,。；;\n]{0,12}(?:发出|发送|返回|回复|响应|回包|应答)|(?:回包|响应|应答)(?:未|没有|没)(?:从|由)(?:后端|服务器|目标端)(?:发出|发送|返回))`)
	routeImpliesSend  = regexp.MustCompile(`(?i)(?:选路|路由|邻居|arp|ndp)[^，,。；;\n]{0,16}(?:正常|正确|可达)[，,]?\s*(?:就能|即可|就)?(?:说明|证明|表明|所以|因此)(?:主机|备机|网关)?(?:探测包|请求包?)?已经?(?:从(?:主机|备机|网关))?(?:发出|发包|发送)`)
	ingressVerdict    = regexp.MustCompile(`入口(?:未见|没(?:有)?(?:看到|抓到)|未(?:看到|抓到))[^。；;，,\n]{0,22}?(?:[：:，,]|则)\s*(?:说明|证明|表明)?(?:断点|丢包点)在`)
	captureUpload     = regexp.MustCompile(`(?i)(?:pcap|抓包文件|Redmine|工单).{0,12}上传|上传.{0,12}(?:pcap|抓包文件|Redmine|工单)`)
	captureTicket     = regexp.MustCompile(`(?i)(?:创建|新建|提交|提)\s*(?:Redmine\s*)?工单`)
	captureContainer  = regexp.MustCompile(`(?i)(?:进入|登录|登入)\s*(?:[a-z0-9_-]+\s*)?容器|docker\s+exec\b`)
	captureCaution    = regexp.MustCompile(`不要|不得|不应|无需|不用|不需要|不要求|不必|避免|禁止|不建议|勿`)
	peerSourceCaution = regexp.MustCompile(`(?:不能|不可|` + captureCaution.String() + `)(?:让|在|由)?$`)
	echoProbe         = regexp.MustCompile(`(?i)\b(?:ping|icmp|icmpv6)\b`)
	connectionProbe   = regexp.MustCompile(`(?i)\b(?:tcp|udp|https?|tls)\b|端口|握手`)
	connectionRequest = regexp.MustCompile(`(?i)端口|握手|\bport\b`)
	linkPort          = regexp.MustCompile(`(?:交换机|物理|心跳|网卡|链路)(?:的)?端口|端口(?:状态|统计|计数|丢包)`)
	otherTest         = regexp.MustCompile(`(?:另(?:行)?(?:测|查|检查)|单独(?:测试|验证)|业务连接|业务请求)`)
	notRequired       = regexp.MustCompile(`无需|不需要|不要|不涉及|不使用|不适用|不用|没有端口|无端口`)
	wrongNeighbor     = regexp.MustCompile(`(?:^|[，,。；;：:\n]|若|如果)(?:目标|后端)?直连(?:时)?(?:[，,]核对[^，,。；;\n]{1,24})?[，,]?(?:并|请|先|需)?(?:查|确认|核对|检查)下一跳(?:的)?(?:邻居|解析|ARP)`)
	probeOutput       = regexp.MustCompile(`完整(?:的)?(?:检测|探测|测试|命令|ping)?(?:结果|输出|截图)|(?:结果|输出)原文`)
	packageCheck      = regexp.MustCompile(`(?:实际|核对|记录|完整|确认).{0,18}(?:安装包|升级包|补丁号|补丁版本)|(?:安装包|升级包).{0,12}补丁`)
)

const routeChange = `(?:修改|改|更换|调整|添加|删除)(?:默认|静态)?路由`
const nodeChange = `(?:在(?:[主备从]节点|主机|备机|两端|各节点)上?(?:单独|手动|分别|逐台)?|单独|手动|分别|逐台)(?:修改|更改|调整|同步配置)(?:网络配置|配置|参数|路由)?`
const disconnectHeartbeat = `(?:断开|拔掉|拔出|关闭|禁用)(?:主机|备机|两端)?(?:的)?心跳(?:网线|线|网口|口|接口|链路)?`
const cautionAction = `(?:切换主备|主备切换|` + routeChange + `|` + nodeChange + `|` + disconnectHeartbeat + `|` + protectionChange + `|重启(?:设备|服务|网关|系统|主机|备机)?|回退|安装补丁)`

const disableProtection = `(?:删除|取消|移除|关闭|禁用)`
const defaultRSACert = `(?:默认的?\s*RSA\s*|RSA\s*默认)(?:站点)?证书`
const protectionChange = `(?i:(?:` + disableProtection + `|替换)\s*` + defaultRSACert + `|` + disableProtection + `\s*SPA\b)`

var (
	removeProtection    = regexp.MustCompile(protectionChange)
	unsupportedBypass   = regexp.MustCompile(`(?i)(?:不能|无法|不足以)(?:据此|单独|直接)?证明(?:实际)?(?:业务|请求)?(?:已|已经)?绕过\s*SPA\b`)
	noClient            = regexp.MustCompile(`(?i)(?:没有|未|没)(?:安装|装)\s*(?:SPA\s*)?客户端`)
	telnetProbe         = regexp.MustCompile(`(?i)\btelnet\b`)
	clientInstalled     = regexp.MustCompile(`(?i)(?:已经?|后来|现在)(?:安装|装好)了?\s*(?:SPA\s*)?客户端`)
	clientInvestigation = regexp.MustCompile(`(?i)客户端(?:侧|的|运行|程序){0,2}日志|客户端.{0,24}(?:发包|发.{0,8}报文|向.{0,8}UDP)|cgroup|BPF\s*挂载`)
	probeVerdict        = regexp.MustCompile(`(?i)(?:telnet|端口|TCP)\s*(?:连接|建连|连通|能通|通|成功){1,2}[，,]?\s*(?:就)?(?:说明|证明|意味着)\s*SPA\s*(?:已经?)?(?:失效|放行)|` +
		`(?:超时|复位|被拒绝)[，,]?\s*(?:就)?(?:说明|证明|意味着)\s*(?:请求|业务)?被\s*(?:SPA\s*)?拦截`)
	// A login prompt is an observable response, not an example of
	// successfully retrieving protected content.
	loginAsBusiness = regexp.MustCompile(`(?:业务|受保护的?)(?:内容|页面|数据)\s*[（(，,]?\s*(?:例如|如|比如|包括)[^，,。；;）)\n]{0,20}登录(?:页|表单|界面)`)
)

// Restrict only the initial connectivity check. A later business result or
// a new installation must not inherit a missing-client assumption.
func absentClientProbe(message string) bool {
	return noClient.MatchString(message) && telnetProbe.MatchString(message) &&
		!clientInstalled.MatchString(message) && !businessResult.MatchString(message)
}

// Only explicit observations at the target count. Questions, hypotheses
// and traffic from the working standby must not advance the diagnosis.
const endpointPrefix = `(?i)(?:^|[，,。；;\n])\s*(?:后端(?:服务器)?|目标端|目标主机)(?:实际)?(?:出口)?(?:已经?)?(?:确认|抓包确认)?(?:已经?|确实)?`
const endpointEnd = `(?:[，,。；;\n]|$)`
const replyPacketEnd = `(?:对应的?)?\s*(?:ICMP\s*)?(?:响应包?|应答|回包)` + endpointEnd
const correctionPrefix = `(?:^|[，,：:。；;])\s*(?:之前|刚才|先前|上次)(?:看到|抓到|说|记录)?的`

// A request for the next check may follow a complete correction. Keep
// both clauses anchored so questions about ownership and other probes
// cannot retract a confirmed result.
const nextStepSuffix = `[，,。；;]\s*(?:请问)?(?:下一步|接下来)(?:(?:怎么|如何)(?:查|排查|做)|查(?:哪里|哪儿|什么))?呢?[？?。]?`

var correctionWithNextStep = regexp.MustCompile(`^(?:更正(?:一下)?[，,：:]\s*)?([^，,：:。；;？?\n]+)` + nextStepSuffix + `$`)

// A second node's request is ordinarily additive. Require an explicit
// reassignment or a contrast with a missing request from the other node.
const requestEnd = `(?:[。！!]?|` + nextStepSuffix + `)$`

var correctedRequest = regexp.MustCompile(`^(?:(?:更正(?:一下)?[，,：:]\s*)?(?:之前|刚才|先前|上次)|更正(?:一下)?[，,：:]\s*后端)(?:看到|抓到|收到|说|记录)?的` +
	`(?:请求(?:其实|实际)?(?:是|来自|属于)(主机|备机)的?|(?:其实|实际)?是(主机|备机)的?请求)` + requestEnd)
var contrastedRequests = regexp.MustCompile(`^(?:(?:更正(?:一下)?|查到了)[，,：:]\s*)?后端(?:服务器)?(?:只)?(?:收到了?|看到了?|抓到了?)(主机|备机)的?请求[，,。；;]\s*` +
	`(?:但(?:是)?)?(?:后端)?(?:没(?:有)?|未)(?:收到|看到|抓到|见)(主机|备机)(?:的(?:请求)?|请求)` + requestEnd)

func correctedRequestOwner(text string) string {
	if m := contrastedRequests.FindStringSubmatch(text); m != nil && m[1] != m[2] {
		return m[1]
	}
	if m := correctedRequest.FindStringSubmatch(text); m != nil {
		return m[1] + m[2]
	}
	return ""
}

func correctedReplyOwner(text string) string {
	if m := correctionWithNextStep.FindStringSubmatch(text); m != nil {
		text = m[1]
	} else if strings.ContainsAny(text, "？?") {
		return ""
	}
	for _, pattern := range []*regexp.Regexp{reassignedReply, reassignedOwner} {
		if m := pattern.FindStringSubmatch(text); m != nil {
			return m[1]
		}
	}
	return ""
}

// A correction identifies which request a reply belongs to. It does not
// establish where the reply was observed. Only guard the correction turn.
func unconfirmedReplyReceipt(question string) string {
	last := strings.TrimSpace(question[strings.LastIndexByte(question, '\n')+1:])
	owner := correctedReplyOwner(last)
	if (owner != "主机" && owner != "备机") || uncertainPacket.MatchString(last) {
		return ""
	}
	for _, report := range receiptReport.FindAllStringSubmatch(question, -1) {
		if report[1] == owner {
			return ""
		}
	}
	return owner
}

const echoHint = "本次 ping 用 ICMP 标识符、序号、地址和时间关联请求与响应，不要求端口、握手或应用层日志。"

func echoOnly(question string) bool {
	return echoProbe.MatchString(question) && !connectionProbe.MatchString(linkPort.ReplaceAllString(question, ""))
}

const echoPairing = "在后端同一采集点，请求与回包方向相反。请把请求源地址与回包目的地址、请求目的地址与回包源地址配对。"
const echoTracking = "两处对照同一条回包时方向不变，源对源、目的对目的。如果有地址转换，按本次回程转换前后的映射核对实际地址和可能改写的标识符。"

// The gateway uses its route to send an echo request. The backend can drop
// the packet. Keep "路由异常的报文" and similar packet descriptions valid.
const probeBackend = `(?:后端(?:服务器)?|服务器|目标端)(?:侧)?`
const nodeRoute = `(?:(?:主机|备机|网关)的?)?(?:源地址[或和、])?路由`

var (
	droppedRoute = regexp.MustCompile(nodeRoute + `(?:是否)?被` + probeBackend + `(?:直接)?丢弃|` +
		probeBackend + `(?:是否|有没有|会|已|直接)?(?:丢弃了?` + nodeRoute + `[吗呢]?\s*$|[将把]` + nodeRoute + `丢弃)`)
	routeDropCaution = regexp.MustCompile(`(?:不能|不可|无法|并非|不是|不代表|不足以|` + captureCaution.String() +
		`)(?:据此|直接|就)?(?:判定|断定|认定|判断|认为|推断|说明|证明|说|写成|把.{0,8}解释为)?[「“]?$`)
)

var (
	echoAddress       = regexp.MustCompile(`(?i)(?:源|目的|目标)(?:地址|\s*IP)`)
	echoReply         = regexp.MustCompile(`回包|应答|响应`)
	echoComparison    = regexp.MustCompile(`比|对照|对应|配对|匹配|核对|对齐|一致|相同`)
	echoQuestion      = regexp.MustCompile(`[？?哪]|怎么|如何|应该|是否`)
	echoTranslation   = regexp.MustCompile(`(?i)转换|映射|NAT`)
	echoSameField     = regexp.MustCompile(`(请求|回包|应答|响应)包?的?(源|目的|目标)地址(?:和|与|跟)(请求|回包|应答|响应)包?的?(源|目的|目标)地址(?:应当?|必须|要|需)?(?:相同|一致|一样|对应|匹配|对照|比对|比较)`)
	crossPointReverse = regexp.MustCompile(`(?:入口|两处|两端|跨点|同一(?:条|个)?(?:回包|应答|响应)).{0,20}?(?:反方向|反向|方向相反)(?:配对|匹配|核对|对照|比对)`)
	echoSameAddresses = regexp.MustCompile(`源(?:地址)?[、和与及](?:目标|目的)地址.{0,40}(?:与|跟|和).{0,10}(?:请求|探测|回包|响应|应答)(?:完全|保持)?(?:一致|相同|一样)`)
	echoSameDirection = regexp.MustCompile(`(?:请求包?[与和、及](?:回包|应答|响应)包?|(?:回包|应答|响应)包?[与和、及]请求包?)的?(?:报文)?方向(?:应当?|应该|必须|完全|保持|要|需)?(?:相同|一致|一样)`)
)

// Only the latest turn can ask for a field comparison. A question about
// addresses is not itself a new observation of a packet.
func echoAddressAdvice(text string) string {
	text = strings.TrimSpace(text)
	text = text[strings.LastIndexByte(text, '\n')+1:]
	if differentProbe.MatchString(text) || connectionProbe.MatchString(text) || otherTest.MatchString(text) ||
		!echoReply.MatchString(text) || !echoAddress.MatchString(text) || !echoComparison.MatchString(text) || !echoQuestion.MatchString(text) {
		return ""
	}
	if strings.Contains(text, "请求") {
		return echoPairing
	}
	if strings.Contains(text, "同一") {
		return echoTracking
	}
	return ""
}

// A comma may separate the named packets from their comparison direction.
var sameWayPair = regexp.MustCompile(`(?:请求[^，,。；;\n]{0,12}(?:回包|应答|响应)|(?:回包|应答|响应)[^，,。；;\n]{0,18}请求)(?:方向)?(?:对应|比对|配对)?[，,：:]?\s*(?:即|按|应按)?源对源[、，,]目的对目的`)

// A request and its reply travel in opposite directions. Two observations of
// the same reply can legitimately have the same source and destination.
func wrongEchoDirection(text string) bool {
	for _, bounds := range sameWayPair.FindAllStringIndex(text, -1) {
		prefix := text[:bounds[0]]
		prefix = prefix[max(0, strings.LastIndexAny(prefix, "。；;，,\n")):]
		if !captureCaution.MatchString(prefix) && !strings.Contains(prefix, "不能") {
			return true
		}
	}
	for _, part := range probeClause.FindAllString(text, -1) {
		if captureCaution.MatchString(part) || strings.Contains(part, "不能") {
			continue
		}
		if !strings.Contains(part, "请求") && crossPointReverse.MatchString(part) {
			return true
		}
		if !echoReply.MatchString(part) || uncertainFields.MatchString(part) {
			continue
		}
		if echoSameDirection.MatchString(part) ||
			(strings.Contains(part, "请求") || strings.Contains(part, "探测")) && echoSameAddresses.MatchString(part) {
			return true
		}
		for _, match := range echoSameField.FindAllStringSubmatch(part, -1) {
			if (match[1] == "请求") != (match[3] == "请求") && (match[2] == "源") == (match[4] == "源") {
				return true
			}
		}
	}
	return false
}

// The owner of a reply and the fields observed in two requests are
// independent facts. A proposed comparison is not a measurement.
const echoID = `(?:标识符?|\bidentifier|\bid)`
const echoSeq = `(?:序列?号|\bseq(?:uence)?)`

var echoFields = regexp.MustCompile(`(?i)(` + echoID + `(?:\s*(?:、|和|与|及|/)\s*` + echoSeq + `)?|` + echoSeq +
	`)\s*(?:均|都|完全)?(?:是|为)?(不同|不一致|不一样|相同|一样|一致)(?:[，,。；;！!\n]|$)`)
var echoIdentifier = regexp.MustCompile(`(?i)` + echoID)
var echoSequence = regexp.MustCompile(`(?i)` + echoSeq)
var uncertainFields = regexp.MustCompile(`如果|假设|假如|若|即使|即便|可能|不一定|不确定|未确认|是否|能否|无法|不能|不要|假定|推断|不代表|未必|并非|核对|检查|假想`)

type echoField uint8

const (
	idField echoField = 1 << iota
	seqField
)

func echoComparisons(text string) (same, different echoField) {
	for _, match := range echoFields.FindAllStringSubmatchIndex(text, -1) {
		before := text[:match[0]]
		clause := before[strings.LastIndexAny(before, "，,。；;！？?\n")+1:]
		if uncertainFields.MatchString(clause) {
			continue
		}
		var fields echoField
		if echoIdentifier.MatchString(text[match[2]:match[3]]) {
			fields |= idField
		}
		if echoSequence.MatchString(text[match[2]:match[3]]) {
			fields |= seqField
		}
		if strings.HasPrefix(text[match[4]:match[5]], "不") {
			different |= fields
		} else {
			same |= fields
		}
	}
	return
}

// Carry an explicit comparison from this observation only. Do not reuse
// measurements from a previous run after a fresh probe or correction.
func reportedEchoFields(question string) (same, different echoField) {
	question = strings.TrimSpace(question)
	last := strings.TrimSpace(question[strings.LastIndexByte(question, '\n')+1:])
	if !pairedProbe.MatchString(last) || differentProbe.MatchString(last) || uncertainPacket.MatchString(last) {
		return 0, 0
	}
	same, different = echoComparisons(last)
	if same&different != 0 {
		return 0, 0
	}
	return
}

// Only split a contrast between different destinations. In “心跳正常但有时丢包”
// both observations still describe the heartbeat.
func probeStatements(question string) []string {
	var statements []string
	for _, part := range strings.FieldsFunc(question, func(r rune) bool {
		return strings.ContainsRune("，,。；;\n", r)
	}) {
		left, right, ok := strings.Cut(part, "但")
		if ok && (backendEndpoint.MatchString(left) && clusterLink.MatchString(right) ||
			clusterLink.MatchString(left) && backendEndpoint.MatchString(right)) {
			statements = append(statements, left)
			part = right
			if !strings.HasPrefix(part, "是否") {
				part = strings.TrimPrefix(part, "是")
			}
		}
		statements = append(statements, part)
	}
	return statements
}

func diagnosticTarget(question string) probeTarget {
	// A proposed failover drill is not a report of a lost heartbeat.
	if strings.Contains(question, "心跳") {
		question = plannedHeartbeat.ReplaceAllString(question, "")
	}
	if !connectivity.MatchString(question) && !heartbeatOutage.MatchString(question) {
		return unspecified
	}
	app, cluster := backendEndpoint.MatchString(question), clusterLink.MatchString(question)
	if app && cluster {
		// An explicitly healthy comparison is context, not the fault.
		// Keep mixed or ambiguous failures unfiltered.
		app, cluster = false, false
		var appFault, peerFault bool
		for _, part := range probeStatements(question) {
			// A negative loss report is a comparison, not another fault.
			part = noProbeFault.ReplaceAllString(strings.TrimSpace(part), "正常")
			if strings.HasSuffix(part, "正常") && !ambiguousStatus.MatchString(part) &&
				!checkAction.MatchString(confirmedProbe.ReplaceAllString(part, "")) {
				continue
			}
			hasApp, hasPeer := backendEndpoint.MatchString(part), clusterLink.MatchString(part)
			app = app || hasApp
			cluster = cluster || hasPeer
			if probeFault.MatchString(part) && !strings.ContainsAny(part, "？?") && !strings.Contains(part, "是否") {
				appFault = appFault || hasApp
				peerFault = peerFault || hasPeer
			}
		}
		if appFault && peerFault {
			return bothLinks
		}
	}
	switch {
	case app && !cluster:
		return applicationEndpoint
	case cluster && !app:
		return peerLink
	default:
		return unspecified
	}
}

// An explicit update to both links supersedes their initial comparison.
// Never let an instruction, proposed check or partial status narrow a probe.
func remainingProbe(text string) probeTarget {
	if !backendEndpoint.MatchString(text) || !clusterLink.MatchString(text) ||
		!persistentFault.MatchString(text) || checkAction.MatchString(text) || strings.ContainsAny(text, "？?") {
		return unspecified
	}
	target := diagnosticTarget(text)
	if target == applicationEndpoint || target == peerLink {
		return target
	}
	return unspecified
}

func currentProbe(original string, answers []string) probeTarget {
	initial := diagnosticTarget(original)
	if len(answers) == 0 {
		return initial
	}
	if initial == bothLinks {
		for i := len(answers) - 1; i >= 0; i-- {
			if diagnosticTarget(answers[i]) == bothLinks {
				return bothLinks
			}
			if target := remainingProbe(answers[i]); target != unspecified {
				return target
			}
		}
		return bothLinks
	}
	return diagnosticTarget(original + "\n" + strings.Join(answers, "\n"))
}

// Accept a direct answer to the requested checks even when the user
// replies with the result alone, without a phrase such as “查到了”.
func probeResult(target probeTarget, text string) bool {
	if strings.ContainsAny(text, "？?") {
		return target == applicationEndpoint && (correctedReplyOwner(text) != "" || correctedRequestOwner(text) != "")
	}
	switch target {
	case bothLinks:
		return remainingProbe(text) != unspecified
	case applicationEndpoint:
		if clusterLink.MatchString(text) || uncertainPacket.MatchString(text) {
			return false
		}
		if correctedReplyOwner(text) != "" || correctedRequestOwner(text) != "" {
			return true
		}
		return !differentProbe.MatchString(text) && (endpointReceived.MatchString(text) || endpointReplied.MatchString(text) ||
			!checkAction.MatchString(text) && businessResult.MatchString(text) && !impactUnknown.MatchString(text))
	case peerLink:
		return !checkAction.MatchString(text) && clusterLink.MatchString(text) && pairedProbe.MatchString(text) && !backendEndpoint.MatchString(text)
	}
	return false
}

func (target probeTarget) conflicts(text string) bool {
	if target == unspecified || target == bothLinks {
		return false
	}
	other, expected := clusterLink, backendEndpoint
	if target == peerLink {
		other, expected = backendEndpoint, clusterLink
	}
	if !other.MatchString(text) {
		return false
	}
	if !expected.MatchString(text) {
		return true
	}
	// A known-good comparison may be restated in the answer. Never
	// accept an instruction to diagnose that other link as a comparison.
	for _, part := range strings.FieldsFunc(text, func(r rune) bool {
		return strings.ContainsRune("，,。；;\n", r)
	}) {
		part = noProbeFault.ReplaceAllString(strings.TrimSpace(part), "正常")
		link := other.FindStringIndex(part)
		if link == nil {
			continue
		}
		// In “心跳超时但后端正常”, the timeout belongs to the first link.
		before, _, ok := strings.Cut(part[link[1]:], "正常")
		if !ok || ambiguousStatus.MatchString(before) || checkAction.MatchString(part) {
			return true
		}
	}
	return false
}

func (target probeTarget) unrelatedPassage(text string) bool {
	return target == applicationEndpoint && clusterLink.MatchString(text) && !backendEndpoint.MatchString(text) ||
		target == peerLink && backendEndpoint.MatchString(text) && !clusterLink.MatchString(text)
}

// Only a complete warning can exclude an action from the change checks.
// A new clause or an instruction following the list must still be checked.
func withoutChangeWarnings(text string) string {
	return probeClause.ReplaceAllStringFunc(text, func(part string) string {
		if probeCaution.MatchString(strings.TrimSpace(part)) {
			return ""
		}
		return part
	})
}

func (target probeTarget) proposesChange(text string) bool {
	return target != unspecified && operationalChange.MatchString(withoutChangeWarnings(text))
}

// A capture guide can mention uploading a file or entering a container
// even when the operator only needs to compare two packet observations.
func captureAction(text string, action *regexp.Regexp) bool {
	if !action.MatchString(text) {
		return false
	}
	for _, part := range probeClause.FindAllString(text, -1) {
		if action.MatchString(part) && !captureCaution.MatchString(part) {
			return true
		}
	}
	return false
}

// A retest may involve both the server and a gateway. An unqualified
// instruction after that joint step must not assign the NSAG menu to both.
var jointCaptureMenu = regexp.MustCompile(`(?:^|[，,。；;：:\n])\s*请?(?:两端|双方)(?:先|同时|开始|开启|启动)*(?:采集|抓包)[^。\n]{0,20}(?:主机|备机|网关)单独向(?:同一)?(?:后端|服务器)[^。\n]{0,30}[；;，,]\s*(?:采集|抓包)(?:使用|用|沿用|进入)[「“"\s]*网络配置\s*→\s*网络诊断`)

var (
	wrongEchoSender  = regexp.MustCompile(`(?i)(?:(?:网关|主机|备机)(?:本机)?(?:出口|出接口)?|后端(?:服务器)?(?:入口|入接口))(?:核对|核实|检查|确认)?(?:是否|有没有|已|能否)?(?:发出|发送)了?\s*(?:ICMP\s*)?(?:响应|回包|应答|echo\s*reply)`)
	serverEgressOnly = regexp.MustCompile(`(?:请|让)?后端(?:服务器|管理员|侧)?(?:按|在|用|从)(?:其)?(?:实际)?(?:出口|出接口)(?:核对|核实|确认|检查)(?:是否|有没有)(?:收到|看到|抓到)请求[、，,和及](?:是否|有没有)?(?:发出|发送)响应`)
	ingressOnEgress  = regexp.MustCompile(`(?i)(?:核对|检查|查看)(?:故障)?(主机|备机)(?:回程)?入口的?\s*(?:ICMP\s*)?(?:回包|响应)[。；;：:\s]+(?:\d+[.、]\s*)?请?在(?:故障)?(主机|备机)(?:业务)?(?:出接口|出口)(?:做一次|开始)?(?:采集|抓包)(?:[：:。；;]|$)`)
	sharedInterface  = regexp.MustCompile(`(?:^|[。；;，,\n])\s*(若|如|如果)?已确认(后端|主机|备机)收发(?:共用|使用|走)?同一(?:个|块)?(?:接口|网卡)[。；;，,]?\s*$`)
)

// An outgoing interface does not establish the incoming capture point.
// Keep checks of the outgoing request or outgoing response alone valid.
func wrongCapturePoint(text, question string) bool {
	// In a gateway-originated ping, the gateway sends the request.
	// An echo reply leaves the backend, even if both NICs are shared.
	if gatewayEcho(question) {
		for _, m := range wrongEchoSender.FindAllStringIndex(text, -1) {
			before := strings.TrimSpace(text[:m[0]])
			if !peerSourceCaution.MatchString(before) && !strings.HasSuffix(before, "向") && !strings.HasSuffix(before, "给") {
				return true
			}
		}
	}
	// A condition on the instruction is valid. A hypothetical user
	// question is not confirmation that the two directions share a NIC.
	qualified := func(node, prefix string) bool {
		if peerSourceCaution.MatchString(strings.TrimSpace(prefix)) {
			return true
		}
		condition := sharedInterface.FindStringSubmatch(prefix)
		confirmed := sharedInterface.FindStringSubmatch(question)
		return condition != nil && condition[1] != "" && condition[2] == node ||
			confirmed != nil && confirmed[1] == "" && confirmed[2] == node
	}
	for _, step := range serverEgressOnly.FindAllStringIndex(text, -1) {
		if !qualified("后端", text[:step[0]]) {
			return true
		}
	}
	for _, step := range ingressOnEgress.FindAllStringSubmatchIndex(text, -1) {
		if node := text[step[2]:step[3]]; node == text[step[4]:step[5]] && !qualified(node, text[:step[0]]) {
			return true
		}
	}
	return false
}

// Missing one capture proves neither non-transmission nor a loss on
// the path. A conclusion may immediately follow the observation on its
// own line. Don't carry that context into a separate diagnostic step.
var captureConclusion = regexp.MustCompile(`(?:判断|断定|判定|认定|确定|说明|证明|表示|表明)(?:为|是)?(?:` +
	`(?:(?:后端|服务器|目标端)侧?)?也?(?:未|没(?:有)?)(?:发出|发包|发送|回包|回复)|` +
	`(?:中间|回程|返回|中间的)?(?:网络|链路|路径)(?:上|发生了?|存在|出现了?)?丢包)`)
var continuedVerdict = regexp.MustCompile(`^\s*(?:这|因此|所以|由此|据此)?(?:就|可以|可|能|即可)?$`)

func infersCaptureOutcome(text string) bool {
	previousMiss := false
	for _, sentence := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。；;！？?\n", r) }) {
		for _, m := range captureConclusion.FindAllStringIndex(sentence, -1) {
			before := sentence[:m[0]]
			if uncertainVerdict.MatchString(before) {
				continue
			}
			if captureMiss.MatchString(before) || strings.Contains(before, "无匹配") || previousMiss && continuedVerdict.MatchString(before) {
				return true
			}
		}
		previousMiss = captureMiss.MatchString(sentence) && captureSubject.MatchString(sentence)
	}
	return false
}

// Each gateway probes the other gateway. Scope a shared target to the
// paired subject, not a subsequent instruction for one named node.
const pairedLatency = `(?:双向|两端|主备)(?:探测)?(?:响应时间|时延|延迟|耗时)`

// The short excerpt authorizes observing the two nodes, not prescribing
// their addressing plan or a particular heartbeat protocol.
var heartbeatRequirement = regexp.MustCompile(
	`(?:确保|保证|必须|要求|应当?|需要)[^，。；\n]{0,15}同一?(?:网段|子网)|` +
		`(?:主|备)(?:机|节点|设备)(?:必须|应当?|需要)(?:能|持续|主动|定期){0,2}(?:发送心跳|接收并响应)`)

var heartbeatInference = regexp.MustCompile(
	`(?:两台(?:网关|设备|主机)?|主、?备(?:两端)?|两端|双端)上?(?:分别)?(?:(?:确认|核对|检查)(?:主备)?角色[，,]\s*)?(?:都|均|需|要|请|先|应){0,3}` +
		`(?:(?:核对|确认|检查)?(?:对端)?心跳地址(?:是否)?(?:为|指向)|向|指向|探测)(?:对端)?(?:主机|主节点|备机|备节点)的?(?:心跳)?(?:地址|IP)|` +
		`(?:(?:判据为|判据是|要求|必须)` + pairedLatency + `|` + pairedLatency + `(?:应当?|应该|必须|要求|需要))(?:完全)?(?:相同|一致)`)

// A probe outcome cannot establish the route or return path. Reject direct
// deductions, not a question, hypothesis or warning about that same inference.
func (target probeTarget) rejection(text, question string) string {
	if target == unspecified {
		return ""
	}
	opening := strings.TrimLeft(text, "* ")
	if strings.HasPrefix(opening, "本次现象能确认的范围。") || strings.HasPrefix(opening, "…") {
		return "format"
	}
	// A single target with both links in the input means the user already
	// supplied a healthy comparison. Ignore only a completed confirmation
	// prefix, and only for the destination check. Keep every later action.
	destination := text
	if backendEndpoint.MatchString(question) && clusterLink.MatchString(question) {
		destination = confirmedProbe.ReplaceAllString(text, "$1")
	}
	if target.conflicts(destination) {
		return "target_mismatch"
	}
	if target.proposesChange(text) {
		return "probe_change"
	}
	if target == peerLink || target == bothLinks {
		for _, m := range heartbeatInference.FindAllStringIndex(text, -1) {
			prefix := strings.TrimSpace(text[:m[0]])
			if !peerSourceCaution.MatchString(prefix) && !uncertainVerdict.MatchString(prefix) {
				return "probe_inference"
			}
		}
	}
	if (target == applicationEndpoint || target == bothLinks) && wrongNeighbor.MatchString(text) {
		return "probe_neighbor"
	}
	// A valid menu path still belongs to a specific device. A capture
	// without a matching response cannot establish that none was sent.
	if target == applicationEndpoint || target == bothLinks {
		// The server and gateway need simultaneous observations, but only
		// the gateway owns its console and each node owns its own addresses.
		if captureAction(text, sharedProbeMenu) || captureAction(text, serverConsole) || missingCoverage.MatchString(text) {
			return "probe_capture"
		}
		if pairedProbe.MatchString(question) && echoOnly(question) {
			if jointCaptureMenu.MatchString(text) || wrongCapturePoint(text, question) {
				return "probe_capture"
			}
			// Isolating the sender reduces ambiguity. It cannot rule out
			// background probes or make an older response part of a new test.
			for _, sentence := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。；;\n", r) }) {
				if !renewProbe.MatchString(sentence) || !previousPacket.MatchString(sentence) {
					continue
				}
				for _, part := range probeClause.FindAllString(sentence, -1) {
					if previousPacket.MatchString(part) && !captureCaution.MatchString(part) && !uncertainCheck.MatchString(part) {
						return "probe_capture"
					}
				}
			}
			for _, part := range probeClause.FindAllString(text, -1) {
				for _, drop := range droppedRoute.FindAllStringIndex(part, -1) {
					if !routeDropCaution.MatchString(part[:drop[0]]) {
						return "probe_capture"
					}
				}
				if onlyProbe.MatchString(part) && !uncertainCheck.MatchString(part) && !captureCaution.MatchString(part) {
					return "probe_capture"
				}
				// A warning after the instruction does not negate it.
				for _, pair := range peerSource.FindAllStringSubmatchIndex(part, -1) {
					node, source := part[pair[2]:pair[3]], part[pair[4]:pair[5]]
					if node != source && !peerSourceCaution.MatchString(strings.TrimSpace(part[:pair[0]])) {
						return "probe_change"
					}
				}
			}
		}
		for _, step := range backendMenu.FindAllString(text, -1) {
			if !gatewayContext.MatchString(step) {
				return "probe_capture"
			}
		}
		if captureVerdict.MatchString(text) || infersCaptureOutcome(text) || ingressVerdict.MatchString(text) || lateCapture.MatchString(text) || routeImpliesSend.MatchString(text) {
			return "probe_capture"
		}
		if pairedProbe.MatchString(question) {
			if echoOnly(question) {
				if target == applicationEndpoint {
					if gatewayEcho(question) && conflatesProbeSource(text, question) {
						return "probe_origin"
					}
					if reason := observeProbe(question).unsupportedClaim(text); reason != "" {
						return reason
					}
				}
				same, different := echoComparisons(text)
				knownSame, knownDifferent := reportedEchoFields(question)
				if same&^knownSame != 0 || different&^knownDifferent != 0 || wrongEchoDirection(text) {
					return "probe_capture"
				}
			}
			if owner := unconfirmedReplyReceipt(question); owner != "" {
				for _, claim := range receiptClaim.FindAllStringSubmatch(text, -1) {
					if claim[1] == owner {
						return "probe_capture"
					}
				}
			}
			for _, action := range []*regexp.Regexp{captureUpload, captureTicket, captureContainer} {
				if captureAction(text, action) && !captureAction(question, action) {
					return "probe_capture"
				}
			}
		}
	}
	// Packet capture guides cover TCP as well. Do not apply their
	// port and handshake fields to an ICMP observation.
	if echoProbe.MatchString(question) && connectionRequest.MatchString(text) {
		onlyEcho := echoOnly(question)
		for _, sentence := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。；;\n", r) }) {
			// A separate business test may introduce a port check in the
			// following clause. It never excuses an earlier or explicit ping.
			checkEcho := onlyEcho
			for _, part := range probeClause.FindAllString(linkPort.ReplaceAllString(sentence, ""), -1) {
				switch {
				case echoProbe.MatchString(part):
					checkEcho = true
				case otherTest.MatchString(part):
					checkEcho = false
				}
				if checkEcho && connectionRequest.MatchString(part) && !notRequired.MatchString(part) {
					return "probe_protocol"
				}
			}
		}
	}
	for _, part := range probeClause.FindAllString(text, -1) {
		for _, match := range pathVerdict.FindAllStringIndex(part, -1) {
			if !uncertainVerdict.MatchString(part[:match[0]]) && !pathHypothesis.MatchString(part[match[0]:match[1]]) {
				return "probe_inference"
			}
		}
	}
	return ""
}

func probeOrigin(question string) string {
	first, _, _ := strings.Cut(question, "\n")
	if matches := failedProbeNode.FindAllStringSubmatch(first, 2); len(matches) == 1 {
		return matches[0][1]
	}
	return "发起端"
}

// Use the user's latest packet observations, not the assistant's suggested
// steps, to decide which boundary to check next.
func nextPacketCheck(question string) (check string, replied bool) {
	if !pairedProbe.MatchString(question) {
		return "", false
	}
	obs := observeProbe(question)
	node, reassigned := obs.Node, obs.OtherReply
	received, replied := obs.RequestSeen, obs.ReplySent
	echo := echoOnly(question)
	if direction := echoAddressAdvice(question); echo && direction != "" {
		check = direction + "请结合" + node + "这次探测的实际地址、时间、ICMP 标识和序号核实归属。"
		if reassigned != "" && !replied {
			check += "之前的回包属于" + reassigned + "，还不能确认后端已回复" + node + "。"
		}
		return check, replied
	}
	if echo && (obs.OtherRequest != "" || obs.RequestMiss != "") && !replied && obs.Ingress != ingressHit {
		check = "之前看到的是" + obs.OtherRequest + "的请求，还不能确认" + node + "的请求到达后端。"
		if obs.RequestMiss != "" {
			check = "后端未见" + node + "的请求。"
			switch obs.RequestMiss {
			case requestRetest:
				check = "本次复测" + check
			case requestRevised:
				check = "更正后的记录显示" + check
			case requestConflict:
				check = "两次记录不一致，请确认是否同一次探测。最新反馈是" + check
			}
			if obs.Ingress == ingressMiss {
				check += node + "入口未见回包。"
			}
		}
		return check + "请按时间、实际源和目标地址、ICMP 标识和序号，对照" +
			node + "出口和后端入口的同一次请求。未见时先核对采集接口、时段和过滤条件。若出口已发而入口未见，再沿去程逐段对照。后端确认收到后再查响应。如需复测，请两端先开始采集，再由" +
			node + "单独探测同一目标。", false
	}
	if !received && !replied && obs.Ingress == "" {
		return "", false
	}
	key := "时间、实际源和目标地址、报文标识"
	if echo {
		key = "时间、实际源和目标地址、ICMP 标识和序号"
	}
	if obs.Ingress == ingressHit {
		return node + "入口已看到匹配回包。请核对本机接收和处理。先确认回包目的地址对应本次探测的本机源地址，再对照同一时刻的本机接收或丢弃记录。入口抓到包还不能证明探测进程收到了它，暂不能判定具体原因。", true
	}
	if replied || obs.Ingress == ingressSeen {
		last := strings.TrimSpace(question[strings.LastIndexByte(question, '\n')+1:])
		switch {
		case captureFor(node, last, earlierCapture):
			check = "上一轮的回包不能证明本轮已到达" + node + "，也不能据此认定本机接收异常。"
		case captureFor(node, last, pendingCapture):
			check = node + "入口还没采集，不能确定回包是否到达。"
		case obs.Ingress == ingressMiss:
			check = "后端已确认发出响应，" + node + "入口未见回包。仅凭入口这次采集不能推翻后端发包记录。"
		case obs.Ingress == ingressSeen:
			check = "入口看到的回包尚未与本次探测配对。"
		}
		if echo {
			check += echoTracking
		}
		return check + "请按" + key + "对齐同一次响应，从后端出口沿途核对到" + node + "入口。先确认实际回程入口，不假定与出接口相同。入口没看到时先核对采集接口、时段和过滤条件，再对照相邻观测点。入口已看到时再查本机接收和处理，暂不能确定具体丢包点。如需复测，请两端先开始采集，再由" + node + "单独探测，不拿旧记录配新请求。", true
	}
	if received {
		check = "后端已收到" + node + "的请求。"
	}
	if reassigned != "" {
		check += "之前的回包属于" + reassigned + "，不能确认这次请求已有响应。"
	}
	if obs.Ingress == ingressMiss {
		check += node + "入口未见回包，不能据此断定后端没发包。"
		if !received {
			check += "请先核实后端是否收到" + node + "的请求。"
		}
	} else if obs.MissedAt == "后端采集点" {
		check += obs.checkedWithoutResult() + "后端这一处没有看到回包，既不能断定后端没发包，也不能断定采集漏了。请先确认是否覆盖实际出口、对应方向和本次探测时段。"
	} else if reassigned == "" && obs.MissedAt != "" {
		check += "请说明在哪一端没看到响应。"
	}
	if echo {
		if same, different := reportedEchoFields(question); same != 0 || different != 0 {
			check += "不能只凭标识和序号判断归属。"
		}
		// With the ingress observation in hand, resolve the remaining
		// transmission and coverage questions before tracing the return path.
		if received && obs.Ingress == ingressMiss {
			return check + "\n\n请按" + key + "核实后端出口是否发出响应，并复核" + node + "实际回程入口的采集接口、时段和过滤条件。" +
				"只有确认发出且采集范围无误，才沿回程对照相邻观测点。如需复测，请两端先开始采集，再由" + node + "单独探测同一目标。", false
		}
		check += echoPairing
	}
	return check + "\n\n请按" + key + "核实后端出口是否发出响应，确认发出后再对照" + node + "入口。" +
		"如需复测，请两端先开始采集，再由" + node + "单独向同一目标发起一次探测。未见匹配响应时先核对接口、时段和过滤条件，不能据此判定后端未发包。", false
}

func (target probeTarget) hint(question string) string {
	var hint string
	switch target {
	case applicationEndpoint:
		if echoOnly(question) && clientEcho.MatchString(question) {
			return "先核实探测发起端。客户端经网关转发与网关本机探测分别取证，按实际路径对照本次请求与响应。" + echoHint
		}
		if check, _ := nextPacketCheck(question); check != "" {
			hint = "只答本轮变化、下一步与判据。上轮建议不能当作已执行。网关发请求，后端发响应。优先核对已有同一轮记录。需复测时后端和故障端都先开始采集，再探测。不重复已完成的步骤和菜单。" + check
		} else {
			hint = "网关本机探测和用户经网关访问分别取证。逐端核对目标、出口、源地址、路由和邻居解析。直连时查目标 IP 对应的邻居，只有经路由转发时才查下一跳。选路和邻居正常不能证明已发包，须以故障端出口发出或后端收到同次请求为据。网关发出但未见回包时，先查后端是否收到请求、是否发出响应，再查网关入口，不能直接归因于回程。"
		}
		hint = "目标链路是到业务后端。不要引入现场未报告的网段重叠、过滤机制或其他故障。" + hint
		if pairedProbe.MatchString(question) && echoOnly(question) {
			hint += "各用本机实际源地址。网关核对选路，后端核对该源地址的请求及响应，勿将路由当作报文。后端由服务器管理员核对实际出口，不能从两台网关的出口推断后端出口。写抓包菜单须注明仅网关侧适用。未见和未发分开。"
			if gatewayEcho(question) {
				hint += echoSourceHint
			}
			if !strings.Contains(strings.TrimSpace(question), "\n") {
				hint += "查找并引用当前版本主备网络独立配置的依据。未说明业务接入方式时只问实际业务影响，不假设使用 VPN。"
			}
		}
	case peerLink:
		hint = "目标链路是设备间通信。先核对两端主备角色、告警时间、心跳网卡和地址。各自从心跳接口向另一台的心跳地址做少量探测，主查备、备查主。对照同期接口丢包计数和心跳收发区分方向，不要求双向时延一致。业务正常或一次探测成功都不能证明心跳正常，单次丢包或告警时间一致也不能认定链路故障。"
	case bothLinks:
		hint = "分开核对心跳和后端探测。保留主备现状，对齐时间、双端角色、心跳接口和收发，再分别比较两台到同一后端的源地址、出口、路由和邻居。单独确认用户实际业务影响，不预设两个异常同因。"
	default:
		return ""
	}
	if (target == applicationEndpoint || target == bothLinks) && pairedProbe.MatchString(question) {
		if owner := unconfirmedReplyReceipt(question); owner != "" {
			hint += "仅凭回包归属，不能断言" + owner + "已收到回包。"
		}
		hint += "只需回传脱敏的对照结果。现场未提出时不要要求上传抓包文件、创建工单或进入容器。入口未见响应，先核对采集范围，不据此判定断点。"
	}
	if echoOnly(question) {
		hint += echoHint
		if pairedProbe.MatchString(question) {
			hint += "未提供时不得断言两台的标识或序号相同或不同。按实际地址、方向和时间区分，无法区分时两端先采集再由故障端单独复测，只比较同一轮的新记录。单独复测不能保证唯一归属。"
		}
	}
	return hint + "用中文说明检查位置和判据，避免照搬手册中的内部页面路由或参数不完整的命令。"
}

func reportedBusinessImpact(question string) bool {
	for _, part := range probeClause.FindAllString(question, -1) {
		if businessResult.MatchString(part) && !probeMissing.MatchString(part) &&
			!impactUnknown.MatchString(part) && !strings.Contains(part, "是否") && !uncertainPacket.MatchString(part) {
			return true
		}
	}
	return false
}

// No approved answer survived review. Request observations only, without
// inferring deployment details, naming a product feature or issuing commands.
func (target probeTarget) fallback(question string) string {
	var body string
	switch target {
	case applicationEndpoint:
		if check, _ := nextPacketCheck(question); check != "" {
			return check
		}
		impact := "用户实际访问该资源是否受影响？"
		if reportedBusinessImpact(question) {
			impact = ""
		}
		body = "暂时无法确定到后端的故障位置。请保留当前配置和运行状态，先做只读对照，将结果脱敏后发回。\n\n" +
			"1. " + impact + "设备本机探测和用户经网关（如 VPN）访问可能走不同路径，请分别记录结果。\n" +
			"2. 请各节点在同一时段对同一后端 IP 做相同检测，按角色标注时间、目标和完整结果，包括报错或丢包。\n" +
			"3. 逐端核对出接口、实际源 IP、命中路由和下一跳。检查邻居解析状态时，直连查目标，非直连查下一跳。若有差异，先查第一处不同。若一致，再核实目标是否收到请求、是否发出响应及源端是否收到。"
	case peerLink:
		body = "单次探测结果无法判定心跳是否正常。请保留当前角色和配置，先做只读对照，将结果脱敏后发回。\n\n" +
			"1. 按同一时段记录两端角色、心跳告警原文和时间，核对有无角色变化或两端同时为主。\n" +
			"2. 确认各自心跳接口、源地址和对端地址，从对应接口向对端做少量双向探测，分别记录完整结果。\n" +
			"3. 对照告警时段的接口错误、丢包计数和心跳收发记录，分别核实一端发出时另一端是否收到，区分单向和双向异常。"
	case bothLinks:
		body = "暂不能判定两处异常是否同因。先保留主备角色、接线和配置，按同一时段分别取证。\n\n" +
			"1. 记录两端角色和心跳告警时间，核对心跳接口、对端地址及双向收发记录。\n" +
			"2. 两端对同一后端 IP 做相同探测，按角色记录完整结果、实际源地址、出接口和路由。直连查目标的邻居解析，经路由查下一跳。若是 ping，按时间、地址、ICMP 标识和序号对照同一次探测。\n" +
			"3. 请单独确认用户实际业务是否也受影响。物理链路状态不能代替心跳或业务验证。"
	default:
		return ""
	}
	return target.afterChange(question, body)
}

// A conditional decision can already cover the outbound reply without
// asking a literal "whether" question. Require both ends of the same check.
var echoExitDecision = regexp.MustCompile(`(?i)后端出口(?:确认已发出后|(?:匹配到|出现)[^。；;，,\n]{0,40}(?:响应|应答|回包|echo\s+reply))`)
var echoIngressDecision = regexp.MustCompile(`(?:^|[。；;\n])\s*确认匹配的?(?:回包|响应|应答)已发出后[，,]\s*再(?:对照|查|看)(主机|备机)入口(?:同一时段)?是否收到(?:来自后端(?:目标地址)?[、，,])?发往(主机|备机)(?:实际)?源地址的(?:对应)?(?:回包|响应|应答)`)
var echoSentDecision = regexp.MustCompile(`(?:后端确认已发出(?:响应|应答|回包)后|(?:若|如果)配到[^。；;\n]{0,22}的(?:响应|回包|应答)[，,]说明后端已发出)[，,](?:下一步|再)?(?:转到|在|到|查|看)(主机|备机)入口`)
var echoMatchedDecision = regexp.MustCompile(`(?i)(?:^|[：:，,。；;\n])\s*(?:若|如果)?出现(?:这条)?(?:上述|对应的?|匹配的?)\s*(?:回包|响应|应答|echo\s*reply)[，,：:]\s*(?:表明|说明|可确认)后端已(?:向|对)(主机|备机)发出(?:响应|回包|应答)[，,；;。]\s*(?:下一步)?再(?:到|看|查|对照)(主机|备机)入口`)

func missingEchoCheck(question, body, check string) string {
	if !echoOnly(question) || !echoIdentifier.MatchString(body) || !echoSequence.MatchString(body) ||
		!strings.Contains(body, "地址") || !strings.Contains(body, "时间") {
		return check
	}
	node := probeOrigin(question)
	if node == "发起端" {
		return check
	}
	body = strings.ReplaceAll(strings.ReplaceAll(body, "主网关", "主机"), "备网关", "备机")
	if strings.Contains(body, "采集") && strings.Contains(body, "过滤") {
		if match := echoSentDecision.FindStringSubmatch(body); match != nil && match[1] == node {
			return ""
		}
	}
	// The capture point may be in another step. In this form the
	// conditional reply and the next ingress check must name the same node.
	for _, decision := range []*regexp.Regexp{echoMatchedDecision, echoIngressDecision} {
		for _, match := range decision.FindAllStringSubmatch(body, -1) {
			if match[1] == node && match[2] == node {
				if !strings.Contains(body, "后端出口") {
					return "请在后端出口核实是否发出响应。"
				}
				return ""
			}
		}
	}
	other := "主机"
	if node == other {
		other = "备机"
	}
	for _, match := range echoExitDecision.FindAllStringIndex(body, -1) {
		if !strings.Contains(body[match[0]:match[1]], other) && strings.Contains(body[match[1]:], node+"入口") {
			return ""
		}
	}
	// The pairing criteria are already present. If the decision is
	// incomplete, ask for the missing confirmation, not the entire checklist.
	return "请在后端出口核实是否发出响应，确认后再对照" + node + "入口。"
}

// A disclaimer about local reception is not a check the operator can perform.
var localReception = regexp.MustCompile(`(?:核对|查|对照|查看|验证|比对)[^。；;，,\n不未]{0,14}(?:本机|本地|网关自身|探测进程)(?:的|侧)?(?:收包|接收|处理|丢弃)`)
var absentAtEntry = regexp.MustCompile(`入口(?:处)?(?:看|抓|捕获|观察)不到`)

// Complement only a missing decision branch. A timeout establishes neither
// capture outcome. When a matching response was actually seen, focus on
// local delivery and do not ask for a second inconclusive capture.
func completeIngressCheck(question, body string) string {
	o := observeProbe(question)
	if o.Node == "发起端" {
		return body
	}
	var add string
	if !localReception.MatchString(body) {
		if o.Ingress != ingressHit {
			add = "若" + o.Node + "入口能看到本次匹配的回包，"
		}
		add += "请核对本机接收和处理，检查回包目的地址与本次探测的本机源地址是否对应。"
	}
	missCovered := strings.Contains(body, "过滤") && (captureMiss.MatchString(body) || absentAtEntry.MatchString(body))
	if o.Ingress != ingressHit && !missCovered {
		add += "入口未见时，先核对采集接口、时段和过滤条件，不能据此确定丢包点。"
	}
	if add == "" {
		return body
	}
	return body + "\n\n" + add
}

// Ask for missing observations only. A probe result cannot establish user
// impact and the upgrade mentioned in the question may omit installed fixes.
func (target probeTarget) afterChange(question, body string) string {
	if target == unspecified {
		return body
	}
	paired := target == applicationEndpoint && pairedProbe.MatchString(question)
	if paired {
		if check, replied := nextPacketCheck(question); check != "" {
			if direction := echoAddressAdvice(question); direction != "" && echoOnly(question) {
				if !strings.Contains(body, "源") || !strings.Contains(body, "目的") && !strings.Contains(body, "目标") ||
					direction == echoTracking && !echoTranslation.MatchString(body) {
					return body + "\n\n" + check
				}
				return body
			}
			if replied && echoOnly(question) {
				return completeIngressCheck(question, body)
			}
			if obs := observeProbe(question); obs.OtherRequest != "" || obs.RequestMiss != "" {
				if !strings.Contains(body, "后端入口") || !strings.Contains(body, probeOrigin(question)+"出口") {
					return body + "\n\n" + check
				}
				return body
			}
			if !replied && !checkReply.MatchString(body) {
				if missing := missingEchoCheck(question, body, check); missing != "" {
					return body + "\n\n" + missing
				}
			}
			return body
		}
	}
	impactKnown := reportedBusinessImpact(question)
	var upgraded bool
	var observations []string
	for _, part := range probeClause.FindAllString(question, -1) {
		upgraded = upgraded || afterUpgrade.MatchString(part) && !uncertainUpgrade.MatchString(part)
		if probeMissing.MatchString(part) {
			continue
		}
		observations = append(observations, part)
	}
	context := strings.Join(observations, "\n") + "\n" + body
	var ask string
	askedImpact := false
	// Stating that business impact is unknown does not ask for a test result.
	for _, part := range probeClause.FindAllString(body, -1) {
		if businessRequest.MatchString(part) && !impactUnknown.MatchString(part) {
			askedImpact = true
			break
		}
	}
	if target == applicationEndpoint && (paired || upgraded) && !impactKnown {
		if !askedImpact {
			ask = "用户经网关（如 VPN）实际访问该资源是否也受影响？请和网关本机探测结果分开记录。"
		} else if paired && upgraded && !strings.Contains(body, "不同路径") && !strings.Contains(body, "分开记录") {
			ask = "网关本机探测和用户经网关（如 VPN）访问可能走不同路径，请分开记录。"
		}
	}
	if paired {
		// Timing for a backend capture alone says nothing about whether
		// the gateways performed comparable tests in the same window.
		window, output := false, probeOutput.MatchString(context)
		for _, step := range strings.FieldsFunc(context, func(r rune) bool { return strings.ContainsRune("。；;\n", r) }) {
			if probeWindow.MatchString(step) && (pairedProbe.MatchString(step) || strings.Contains(step, "两端")) {
				window = true
				break
			}
		}
		switch {
		case !window && !output:
			ask += "请两端在同一时段对同一后端 IP 做相同检测，按角色回传完整结果，包括报错或丢包。"
		case !window:
			ask += "请确认两端是在同一时段对同一后端 IP 做相同检测。"
		case !output:
			ask += "请按角色回传两端检测的完整结果，包括报错或丢包。"
		}
		if !neighborCheck.MatchString(context) {
			ask += "请对照两端的邻居解析状态，直连查目标 IP，经路由查下一跳。"
		}
		if !checkReceipt.MatchString(body) || !checkReply.MatchString(body) {
			ask += "若已发出但未见回包，请核实后端是否收到请求、是否发出响应，再核对网关入口。"
		}
	}
	if upgraded && !packageCheck.MatchString(context) {
		ask += "请核对各节点安装记录中的完整升级包名、构建和补丁号。仅凭发生时间不能认定升级是原因。"
	}
	if ask == "" {
		return body
	}
	return body + "\n\n" + ask
}
