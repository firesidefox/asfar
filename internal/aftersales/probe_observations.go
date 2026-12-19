package aftersales

import (
	"regexp"
	"strings"
)

// Rebuilt only from the current question and the user's accepted follow-ups.
// An omitted observation is unknown. Handbooks and previous answers must
// never establish that a check was performed or that a packet was seen.
type probeObservations struct {
	Node        string            `json:"probe_origin"`
	Path        map[string]string `json:"path_checks,omitempty"`
	RequestSeen bool              `json:"backend_received_request,omitempty"`
	ReplySent   bool              `json:"backend_sent_response,omitempty"`
	OtherReply  string            `json:"corrected_response_owner,omitempty"`
	MissedAt    string            `json:"response_not_seen_at,omitempty"`
	Ingress     string            `json:"gateway_ingress_capture,omitempty"`
}

const checkedOnly = "已核对，未说明结果"

const (
	ingressMiss = "入口采集未见回包"
	ingressSeen = "入口见到回包，尚未确认匹配"
	ingressHit  = "入口采集已见匹配回包"
)

// A timeout at the test tool is not a capture. Require the operator to
// identify the gateway, the observation point and the result together.
const gatewayEntry = `(主机|备机)(?:侧)?(?:实际)?入口(?:处)?`

var gatewayCapture = regexp.MustCompile(`(?i)(?:^|[，,。；;：:\n])\s*(?:我在|在|已确认)?` + gatewayEntry + `(?:抓包确认|确认|抓包|采集)?` +
	`(?:(未见|(?:没(?:有)?|未)(?:看到|抓到|捕获到))|(?:已经?)?(?:看到|抓到|捕获到)了?)(对应的?|匹配的?|同一条)?` +
	`\s*(?:回包|应答|响应|echo\s*reply)(?:[，,。；;：:\n]|$)`)

// Stale evidence invalidates this node's capture, not the independently
// verified transmission at the server. A hypothetical is never a report.
var earlierCapture = regexp.MustCompile(`(?:^|[，,。；;：:\n])\s*` + gatewayEntry + `(?:看到的|抓到的|的)?(?:那条|这条)?(?:回包|响应|应答)(?:其实|实际)?(?:是|属于|来自)上(?:一)?(?:轮|次)(?:探测)?的?(?:[，,。；;\n]|$)`)
var pendingCapture = regexp.MustCompile(`(?:还没|尚未|没有|未)(?:有|去|在)?(主机|备机)(?:上|侧|入口)?(?:抓包|采集)`)

// Carry a question about the same capture point without treating it as
// a measurement. An unrelated endpoint or protocol starts a separate case.
func ingressFollowup(node, text string) bool {
	if node == "发起端" || differentProbe.MatchString(text) || connectionProbe.MatchString(text) || otherTest.MatchString(text) {
		return false
	}
	if uncertainPacket.MatchString(text) {
		return echoQuestion.MatchString(text) && strings.Contains(text, node) &&
			strings.Contains(text, "入口") && echoReply.MatchString(text) && !pairedProbe.MatchString(text)
	}
	return gatewayObservation(node, text) != "" || captureFor(node, text, earlierCapture) || captureFor(node, text, pendingCapture)
}

func captureFor(node, text string, pattern *regexp.Regexp) bool {
	m := pattern.FindStringSubmatch(text)
	return m != nil && m[1] == node
}

func gatewayObservation(node, text string) string {
	if m := gatewayCapture.FindStringSubmatch(text); m != nil && m[1] == node {
		if m[2] != "" {
			return ingressMiss
		}
		if m[3] == "" {
			return ingressSeen
		}
		return ingressHit
	}
	return ""
}

var assumedReturnInterface = regexp.MustCompile(`(?:回包|回程|响应)(?:也|就)?(?:应当?|必须|一定|必然)(?:从|由|经)(?:原|该|同一|发包|出)(?:个)?接口(?:进入|返回|入站)`)

var (
	pathItem        = regexp.MustCompile(`(?i)出接口|出口|源地址|源\s*IP|路由|选路|邻居`)
	pathChecked     = regexp.MustCompile(`已(?:经)?(?:检查|比对|核对)|核对过|检查过|核过`)
	pathResult      = regexp.MustCompile(`符合规划|不符合规划|不正常|无异常|异常|正常`)
	uncertainCheck  = regexp.MustCompile(`是否|有没有|尚未|若|即使|假定|尚不|并非|并不|不确定|未必|不一定|无法|没核对|未核对|未能|未确认|未核实|没说|没确认|还没|不能|不代表|不能确定|假设|如果|假如|可能|(?:^|先|再)核实|请(?:先|核对|核实|检查|确认|问|验证)|[?？]`)
	captureMiss     = regexp.MustCompile(`(?:没(?:有)?|未)(?:看|抓|捕获|观察|匹配)到?|未见`)
	captureSubject  = regexp.MustCompile(`回包|应答|响应|发包|[Ee]cho [Rr]eply`)
	captureQuestion = regexp.MustCompile(`能否|能不能|能(?:证明|判定|断定|确定)|说明|代表|意味着|是否|是不是`)
	pathDiagnosis   = regexp.MustCompile(`(?:出口|出接口|路由|选路|源地址)(?:并不|不|有)(?:同|一样|一致|差异)时?[，,]?\s*(?:则|就|说明|因此)?(?:问题|故障|根因)(?:就)?(?:在|定位|确定)`)
	replyAssertion  = regexp.MustCompile(`(?:^|[。；;\n])\s*(?:后端|目标端|服务器)(?:确认)?(?:已经?收到.{0,10}?请求[，,])?(?:确认)?已经?(?:向|给)?(主机|备机)?(?:发出|发送|返回)了?(?:应答|回包|响应)(?:[。；;，,\n]|$)`)
)

// A result belongs to its own clause. Do not propagate a normal neighbor
// entry backwards to routing, or a VPN user's result to a gateway probe.
func pathChecks(part string) (items []string, status string) {
	if uncertainCheck.MatchString(part) || strings.Contains(part, "后端") || strings.Contains(part, "用户") || strings.Contains(part, "业务") {
		return nil, ""
	}
	if result := pathResult.FindStringIndex(part); result != nil {
		status = part[result[0]:result[1]]
		if status == "无异常" {
			status = "正常"
		}
		if status == "不正常" {
			status = "异常"
		}
		part = part[:result[0]]
	} else if pathChecked.MatchString(part) {
		status = checkedOnly
	} else {
		return nil, ""
	}
	scope := ""
	if strings.Contains(part, "主机") != strings.Contains(part, "备机") {
		if strings.Contains(part, "主机") {
			scope = "主机"
		} else {
			scope = "备机"
		}
	}
	for _, field := range pathItem.FindAllString(part, -1) {
		switch {
		case field == "出接口":
			field = "出口"
		case field == "选路":
			field = "路由"
		case strings.HasPrefix(field, "源"):
			field = "源地址"
		}
		items = append(items, scope+field)
	}
	return items, status
}

func (obs *probeObservations) recordChecks(part string) {
	items, status := pathChecks(part)
	for _, item := range items {
		if obs.Path == nil {
			obs.Path = make(map[string]string)
		}
		if status != checkedOnly || obs.Path[item] == "" {
			obs.Path[item] = status
		}
	}
}

func (o probeObservations) checkedWithoutResult() string {
	var keys []string
	for _, name := range []string{"出口", "源地址", "路由", "邻居"} {
		if o.Path[name] == checkedOnly {
			keys = append(keys, name)
		}
	}
	if len(keys) == 0 {
		return ""
	}
	return strings.Join(keys, "、") + "已核对，尚未说明结果。"
}

func (o probeObservations) unsupportedClaim(text string) string {
	if pathDiagnosis.MatchString(text) {
		return "probe_inference"
	}
	if o.RequestSeen && !o.ReplySent {
		for _, claim := range replyAssertion.FindAllStringSubmatch(text, -1) {
			if claim[1] == "" || claim[1] == o.Node {
				return "probe_capture"
			}
		}
	}
	for _, sentence := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。；;\n", r) }) {
		// “入口没看到响应，不能据此判定…” explains a limit, not a measurement.
		if claim := gatewayObservation(o.Node, sentence); claim != "" && claim != o.Ingress && !(claim == ingressSeen && o.Ingress == ingressHit) &&
			!(claim == ingressMiss && strings.Contains(sentence, "不能据此")) {
			return "probe_capture"
		}
	}
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("，,。；;\n", r) }) {
		if assumedReturnInterface.MatchString(part) && !uncertainCheck.MatchString(part) && !captureCaution.MatchString(part) {
			return "probe_capture"
		}
		if strings.HasSuffix(part, "时") || strings.Contains(part, "后再") {
			continue
		}
		items, status := pathChecks(part)
		if status == checkedOnly {
			continue
		}
		for _, item := range items {
			known := o.Path[item]
			if known == "" {
				known = o.Path[strings.TrimPrefix(strings.TrimPrefix(item, "主机"), "备机")]
			}
			if known == checkedOnly || known != "" && (known == "异常" || known == "不符合规划") != (status == "异常" || status == "不符合规划") {
				return "probe_inference"
			}
		}
	}
	return ""
}

func observeProbe(question string) probeObservations {
	node := probeOrigin(question)
	// An incorrect response association invalidates that response only.
	// Keep the request observed at the backend and allow later confirmation.
	obs := probeObservations{Node: node}
	var requestOwner string
	for update := range strings.SplitSeq(question, "\n") {
		if uncertainPacket.MatchString(update) {
			continue
		}
		correction := correctedReplyOwner(update)
		if correction == "" && differentProbe.MatchString(update) {
			continue
		}
		point := "未说明采集点"
		// An unqualified response refers to the last reported request,
		// which can be from the working comparison node.
		for _, clause := range strings.FieldsFunc(update, func(r rune) bool {
			return strings.ContainsRune("，,。；;", r)
		}) {
			obs.recordChecks(clause)
			if strings.Contains(clause, "后端") && (strings.Contains(clause, "抓包") || strings.Contains(clause, "采集") || captureMiss.MatchString(clause)) {
				point = "后端采集点"
			} else if strings.Contains(clause, node+"入口") {
				point = node + "入口"
			}
			if captureMiss.MatchString(clause) && captureSubject.MatchString(clause) && !uncertainCheck.MatchString(clause) {
				obs.MissedAt = point
			}
			if !strings.ContainsAny(clause, "？?") && (captureFor(node, clause, earlierCapture) || captureFor(node, clause, pendingCapture)) {
				obs.Ingress = ""
				if obs.MissedAt == node+"入口" {
					obs.MissedAt = ""
				}
			}
			if uncertainCheck.MatchString(clause) {
				continue
			}
			if observed := gatewayObservation(node, clause); observed != "" {
				obs.Ingress = observed
				if observed != ingressMiss && obs.MissedAt == node+"入口" {
					obs.MissedAt = ""
				}
			}
			if source := endpointReceived.FindStringSubmatch(clause); source != nil {
				requestOwner = source[1]
				if requestOwner == "" || requestOwner == node {
					obs.RequestSeen = true
				}
			}
			if response := endpointReplied.FindStringSubmatch(clause); response != nil {
				if response[1] == node || response[1] == "" && (requestOwner == "" || requestOwner == node) {
					obs.ReplySent, obs.MissedAt, obs.OtherReply = true, "", ""
				}
			}
		}
		if correction != "" && correction != node {
			obs.OtherReply, obs.ReplySent = correction, false
			if obs.Ingress == ingressHit || obs.Ingress == ingressSeen {
				obs.Ingress = ""
			}
		}
	}

	return obs
}
