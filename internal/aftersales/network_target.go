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
	operationalChange = regexp.MustCompile(`(?:逐台|串行|批量)安装|安装(?:对应|该|最新|此|指定)?补丁(?:$|[。！,，；;\s]|后|再)|(?:修改|更换|调整|添加|删除)(?:默认|静态)?路由|切换主备|主备切换后|重启(?:系统|服务|设备|网关|主机|备机)|回退到`)
	negativeChange    = regexp.MustCompile(`(?:不要|不得|不应|无需|避免|禁止|暂不|先不|不建议|勿|不)(?:直接|主动|随意|盲目)?$`)
)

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

// A passage about how to install an update is not an instruction to
// perform it while comparing network paths. Check the repaired draft too.
func (target probeTarget) proposesChange(text string) bool {
	if target == unspecified {
		return false
	}
	for _, pos := range operationalChange.FindAllStringIndex(text, -1) {
		if !negativeChange.MatchString(text[:pos[0]]) {
			return true
		}
	}
	return false
}

func (target probeTarget) hint() string {
	switch target {
	case applicationEndpoint:
		return "目标链路是到业务后端。将网关本机探测与用户经网关（如 VPN）访问分别取证，不能相互证明。逐端对照实际目标、出口、源地址、匹配路由，按直连目标或下一跳核对邻居解析状态，再核回程。"
	case peerLink:
		return "目标链路是设备间通信。对齐告警时间、双端角色、接口和地址，分别从对应源接口向对端检查，再对照同期链路计数与同步事件。业务正常或一次探测成功都不能证明心跳正常。"
	default:
		return ""
	}
}
