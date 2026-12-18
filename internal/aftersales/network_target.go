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
)

var (
	connectivity      = regexp.MustCompile(`(?i)\b(?:ping|icmp|traceroute)\b|连通|探测|不通|丢包|不可达|超时|网络检测|路由|网络诊断|链路`)
	backendEndpoint   = regexp.MustCompile(`(?i)后端|上游服务|应用服务器|业务服务器|资源服务器|业务地址|目标资源|upstream`)
	clusterLink       = regexp.MustCompile(`(?i)心跳|同步(?:口|网卡|端口|链路|网络|接口)|keepalived|vrrp`)
	ambiguousStatus   = regexp.MustCompile(`不|未|非|无|否|时而|偶尔|有时|异常|之前|原来|以前|如果|假设|？|\?`)
	checkAction       = regexp.MustCompile(`检查|核对|确认|查看|验证|排查|建议|请|执行|尝试|先查|对比|是否|需|应当`)
	operationalChange = regexp.MustCompile(`(?:逐台|串行|批量)安装|安装(?:对应|该|最新|此|指定)?补丁(?:$|[。！,，；;\s]|后|再)|` + routeChange + `|` + nodeChange + `|切换主备|主备切换后|重启(?:系统|服务|设备|网关|主机|备机)|回退到`)
	probeClause       = regexp.MustCompile(`[^，,。；;！？：:\n]+`)
	probeCaution      = regexp.MustCompile(`^(?:请)?(?:暂时|先|暂)?(?:不要|不得|不应|无需|避免|禁止|不建议|勿|不)(?:先|直接|主动|随意|盲目)?` + cautionAction + `(?:[、或和]` + cautionAction + `)*$`)
	probeCheck        = regexp.MustCompile(`(?:核对|确认|检查|查看)(?:实际|当前)?(?:(?:业务|服务|链路)是否可用|用户能否(?:正常)?访问|高可用(?:状态|告警|事件))`)
	afterUpgrade      = regexp.MustCompile(`(?:升(?:级)?(?:到|至)\s*[Vv]?\d+(?:\.\d+)+\s*(?:版本)?|升级|安装补丁|打补丁)\s*(?:完成|成功|之)?后|已经?升级`)
	uncertainUpgrade  = regexp.MustCompile(`如果|假如|假设|计划|准备|打算|预计|尚未|未升级|没有升级|是否`)
	pathVerdict       = regexp.MustCompile(`(?:说明|表明|证明|判定|断定|意味着|可见|根因是|原因是).{0,20}?(?:路径|选路|路由|出口|回程).{0,8}?(?:不同|不一致|差异|异常|有误|错误|故障|有问题|不通|丢包)`)
	uncertainVerdict  = regexp.MustCompile(`(?:不能|无法|不足以|不代表|并非|并不|未能|尚未|可能|能否|是否|不)(?:据此|直接|仅凭.{1,6}|就|完全|足以)?$`)
	pathHypothesis    = regexp.MustCompile(`可能|或许|也许|是否|有无|疑似|不一定|未必`)
	businessResult    = regexp.MustCompile(`(?i)(?:(?:用户|客户端|VPN).{0,16}(?:访问|使用|连接).{0,10}|业务(?:访问|使用|运行|连接)?(?:也|仍然|仍|已|未)?)(?:正常|失败|超时|异常|受影响|不受影响|可用|不可用|中断|不通)|用户(?:无法|不能)访问`)
	impactUnknown     = regexp.MustCompile(`(?:不能|无法|不足以|尚未)(?:据此|直接)?(?:判断|证明|推断|确定|确认|说明|判定)|不代表|不确定|不清楚`)
	businessRequest   = regexp.MustCompile(`(?i)(?:用户|业务|客户端|VPN).{0,24}(?:是否|能否|有无|有没有)|(?:确认|反馈|记录|回传|核对).{0,12}(?:用户|业务|客户端|VPN).{0,24}(?:结果|情况|影响|状态)`)
	pairedProbe       = regexp.MustCompile(`主、?备|主机.{0,36}备机|备机.{0,36}主机|两台|两个节点|双机|各节点`)
	probeWindow       = regexp.MustCompile(`同一(?:个)?时(?:间|段|刻)|相近(?:的)?时(?:间|段|刻)|同时(?:探测|检测|测试)`)
	probeOutput       = regexp.MustCompile(`完整(?:的)?(?:检测|探测|测试|命令|ping)?(?:结果|输出|截图)|(?:结果|输出)原文`)
	packageCheck      = regexp.MustCompile(`(?:实际|核对|记录|完整|确认).{0,18}(?:安装包|升级包|补丁号|补丁版本)|(?:安装包|升级包).{0,12}补丁`)
)

const routeChange = `(?:修改|改|更换|调整|添加|删除)(?:默认|静态)?路由`
const nodeChange = `(?:在(?:[主备从]节点|主机|备机|两端|各节点)上?(?:单独|手动|分别|逐台)?|单独|手动|分别|逐台)(?:修改|更改|调整|同步配置)(?:网络配置|配置|参数|路由)?`
const cautionAction = `(?:切换主备|主备切换|` + routeChange + `|` + nodeChange + `|重启(?:设备|服务|网关|系统|主机|备机)?|回退|安装补丁)`

func diagnosticTarget(question string) probeTarget {
	if !connectivity.MatchString(question) {
		return unspecified
	}
	app, cluster := backendEndpoint.MatchString(question), clusterLink.MatchString(question)
	if app && cluster {
		// An explicitly healthy comparison is context, not the fault.
		// Keep mixed or ambiguous failures unfiltered.
		app, cluster = false, false
		for _, part := range strings.FieldsFunc(question, func(r rune) bool {
			return strings.ContainsRune("，,。；;\n", r)
		}) {
			part = strings.TrimSpace(part)
			if strings.HasSuffix(part, "正常") && !ambiguousStatus.MatchString(part) {
				continue
			}
			app = app || backendEndpoint.MatchString(part)
			cluster = cluster || clusterLink.MatchString(part)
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

// Accept a direct answer to the requested checks even when the user
// replies with the result alone, without a phrase such as “查到了”.
func probeResult(original, text string) bool {
	if strings.ContainsAny(text, "？?") || checkAction.MatchString(text) {
		return false
	}
	switch diagnosticTarget(original) {
	case applicationEndpoint:
		return !clusterLink.MatchString(text) && businessResult.MatchString(text) && !impactUnknown.MatchString(text)
	case peerLink:
		return clusterLink.MatchString(text) && pairedProbe.MatchString(text) && !backendEndpoint.MatchString(text)
	}
	return false
}

func (target probeTarget) conflicts(text string) bool {
	if target == unspecified {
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
		if other.MatchString(part) && (!strings.Contains(part, "正常") || checkAction.MatchString(part)) {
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
func (target probeTarget) actions(text string) string {
	if target == unspecified {
		return text
	}
	return probeClause.ReplaceAllStringFunc(text, func(part string) string {
		if probeCaution.MatchString(strings.TrimSpace(part)) {
			return ""
		}
		return part
	})
}

func (target probeTarget) proposesChange(text string) bool {
	return target != unspecified && operationalChange.MatchString(target.actions(text))
}

// A probe outcome cannot establish the route or return path. Reject direct
// deductions, not a question, hypothesis or warning about that same inference.
func (target probeTarget) rejection(text string) string {
	if target == unspecified {
		return ""
	}
	if target.conflicts(text) {
		return "target_mismatch"
	}
	if target.proposesChange(text) {
		return "probe_change"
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

func (target probeTarget) hint() string {
	switch target {
	case applicationEndpoint:
		return "目标链路是到业务后端。结果不同不能证明路径不同。将网关本机探测与用户经网关（如 VPN）访问分别取证，不能相互证明。逐端对照实际目标、出口、源地址、匹配路由，按直连目标或下一跳核对邻居解析状态，再核回程。"
	case peerLink:
		return "目标链路是设备间通信。对齐告警时间、双端角色、接口和地址，分别从对应源接口向对端检查，再对照同期链路计数与同步事件。业务正常或一次探测成功都不能证明心跳正常。"
	default:
		return ""
	}
}

// No approved answer survived review. Request observations only, without
// inferring deployment details, naming a product feature or issuing commands.
func (target probeTarget) fallback(question string) string {
	var body string
	switch target {
	case applicationEndpoint:
		body = "暂时无法确定到后端的故障位置。请保留当前配置和运行状态，先做只读对照，将结果脱敏后发回。\n\n" +
			"1. 用户实际访问该资源是否受影响？设备本机探测和用户经网关（如 VPN）访问可能走不同路径，请分别记录结果。\n" +
			"2. 请各节点在同一时段对同一后端 IP 做相同检测，按角色标注时间、目标和完整结果，包括报错或丢包。\n" +
			"3. 逐端核对出接口、实际源 IP、命中路由和下一跳。检查邻居解析状态时，直连查目标，非直连查下一跳。若有差异，先查第一处不同。若一致，再核实目标是否收到请求、是否发出响应及源端是否收到。"
	case peerLink:
		body = "单次探测结果无法判定心跳是否正常。请保留当前角色和配置，先做只读对照，将结果脱敏后发回。\n\n" +
			"1. 按同一时段记录两端角色、心跳告警原文和时间，核对有无角色变化或两端同时为主。\n" +
			"2. 确认各自心跳接口、源地址和对端地址，从对应接口向对端做少量双向探测，分别记录完整结果。\n" +
			"3. 对照告警时段的接口错误、丢包计数和心跳收发记录，分别核实一端发出时另一端是否收到，区分单向和双向异常。"
	default:
		return ""
	}
	return target.afterChange(question, body)
}

// Ask for missing observations only. A probe result cannot establish user
// impact and the upgrade mentioned in the question may omit installed fixes.
func (target probeTarget) afterChange(question, body string) string {
	if target == unspecified {
		return body
	}
	var upgraded, impactKnown bool
	for _, part := range probeClause.FindAllString(question, -1) {
		upgraded = upgraded || afterUpgrade.MatchString(part) && !uncertainUpgrade.MatchString(part)
		impactKnown = impactKnown || businessResult.MatchString(part) && !impactUnknown.MatchString(part) && !strings.Contains(part, "是否")
	}
	context := question + "\n" + body
	var ask string
	paired := target == applicationEndpoint && pairedProbe.MatchString(question)
	// Stating that business impact is unknown does not ask for a test result.
	for _, part := range probeClause.FindAllString(body, -1) {
		if businessRequest.MatchString(part) && !impactUnknown.MatchString(part) {
			impactKnown = true
			break
		}
	}
	if target == applicationEndpoint && (paired || upgraded) && !impactKnown {
		ask = "用户经网关（如 VPN）实际访问该资源是否也受影响？请和网关本机探测结果分开记录。"
	}
	if paired {
		window, output := probeWindow.MatchString(context), probeOutput.MatchString(context)
		switch {
		case !window && !output:
			ask += "请两端在同一时段对同一后端 IP 做相同检测，按角色回传完整结果，包括报错或丢包。"
		case !window:
			ask += "请确认两端是在同一时段对同一后端 IP 做相同检测。"
		case !output:
			ask += "请按角色回传两端检测的完整结果，包括报错或丢包。"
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
