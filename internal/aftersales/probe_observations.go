package aftersales

import (
	"regexp"
	"strings"
)

// Rebuilt only from the current question and the user's accepted follow-ups.
// An omitted observation is unknown. Handbooks and previous answers must
// never establish that a check was performed or that a packet was seen.
type probeObservations struct {
	Node         string            `json:"probe_origin"`
	Path         map[string]string `json:"path_checks,omitempty"`
	RequestSeen  bool              `json:"backend_received_request,omitempty"`
	RequestMiss  string            `json:"backend_request_not_seen,omitempty"`
	OtherRequest string            `json:"corrected_request_owner,omitempty"`
	ReplySent    bool              `json:"backend_sent_response,omitempty"`
	OtherReply   string            `json:"corrected_response_owner,omitempty"`
	MissedAt     string            `json:"response_not_seen_at,omitempty"`
	Ingress      string            `json:"gateway_ingress_capture,omitempty"`
}

const checkedOnly = "已核对，未说明结果"

func (o probeObservations) initial() bool {
	return !o.RequestSeen && o.RequestMiss == "" && o.OtherRequest == "" && !o.ReplySent && o.Ingress == "" && o.MissedAt == "" && o.OtherReply == "" && len(o.Path) == 0
}

// A healthy VPN access test is a comparison, not the sender of the ping.
// Leave client-originated and ambiguous tests to normal clarification.
var clientEcho = regexp.MustCompile(`(?i)(?:客户端|终端|用户|电脑|PC)(?:(?:经由?|通过)[^，,。；;\n]{0,48}|[^，,。；;\n]{0,18})(?:ping|icmp)|(?:ping|icmp).{0,10}(?:由|是)(?:用户|客户端|终端)`)

func gatewayEcho(inputs string) bool {
	return pairedProbe.MatchString(inputs) && echoOnly(inputs) && probeOrigin(inputs) != "发起端" && !clientEcho.MatchString(inputs)
}

// A failed model call cannot resolve an ambiguous target or a second
// incident. Require an explicit healthy peer testing the same backend.
var sameProbeTarget = regexp.MustCompile(`(?i)(?:^|[，,。；;对向到测]|访问|ping)\s*(?:同一(?:个|台)?(?:后端|业务服务器|资源服务器)|后端同一(?:个|台)?(?:资源|地址|目标))`)
var healthyProbeNode = regexp.MustCompile(`(?i)(?:^|[，,。；;\s])(?:而|但(?:是)?)?(主机|备机)\s*(?:(?:可以?|能)\s*)?(?:(?:ping|探测|检测)\s*)?(?:通|正常|成功|可达)(?:[，,。；;！!\s]|$)`)

func comparableGatewayProbe(question string) bool {
	if !gatewayEcho(question) || !sameProbeTarget.MatchString(question) || differentProbe.MatchString(question) ||
		strings.Count(question, "主机") != 1 || strings.Count(question, "备机") != 1 ||
		clusterLink.MatchString(question) || uncertainUpgrade.MatchString(question) || uncertainPacket.MatchString(question) ||
		operationalChange.MatchString(question) || !observeProbe(question).initial() {
		return false
	}
	peer := healthyProbeNode.FindAllStringSubmatch(question, 2)
	return len(peer) == 1 && peer[0][1] != probeOrigin(question)
}

const echoSourceHint = "网关本机发起的 ping 按本次采集点实际看到的请求源与回包目的配对。不要套用客户端转发或 VPN 的地址转换规则，也不要假定两种流量的源地址一定不同。"

var (
	forwardedSource     = regexp.MustCompile(`(?i)(?:请求(?:的)?源|探测(?:的)?源|ping(?:的)?源|源地址|源\s*IP)(?:地址|\s*IP)?\s*(?:就)?(?:是|为|按|取|使用|采用)\s*(?:(?:主机|备机)?(?:经|由)网关转发|(?:VPN\s*用户|客户端).{0,6}(?:转发|SNAT))`)
	fixedSourceRelation = regexp.MustCompile(`(?i)(?:本机|网关)\s*(?:ping|探测).{0,8}转发.{0,8}源(?:地址|\s*IP)(?:一定|必然|肯定)(?:不同|相同|一致|一样)`)
	sourceComparison    = regexp.MustCompile(`(?i)(?:^|[。；;\n])[^。；;\n]{0,16}(?:VPN|客户端|转发)[^。；;\n]{0,36}(?:与|和|跟)(?:本机|网关)(?:发起的?)?\s*(?:ping|探测)\s*的?(?:来?源地址|源\s*IP)(不同|相同|一致|一样)`)
)

func conflatesProbeSource(text, inputs string) bool {
	// A successful VPN request doesn't establish how its source compares
	// with a gateway probe. Preserve a comparison the operator reported.
	for _, match := range sourceComparison.FindAllStringSubmatch(text, -1) {
		if !uncertainCheck.MatchString(match[0]) && !captureCaution.MatchString(match[0]) {
			reported := sourceComparison.FindStringSubmatch(inputs)
			if reported == nil || reported[1] != match[1] || uncertainCheck.MatchString(reported[0]) {
				return true
			}
		}
	}
	for _, part := range probeClause.FindAllString(text, -1) {
		if !forwardedSource.MatchString(part) && !fixedSourceRelation.MatchString(part) {
			continue
		}
		if !uncertainCheck.MatchString(part) && !captureCaution.MatchString(part) &&
			!strings.Contains(part, "业务请求") && !strings.Contains(part, "客户端请求") {
			return true
		}
	}
	return false
}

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
	return confirmedProbeRetest(node, text) || missingRequestReport(node, text) != "" || gatewayObservation(node, text) != "" ||
		captureFor(node, text, earlierCapture) || captureFor(node, text, pendingCapture)
}

func captureFor(node, text string, pattern *regexp.Regexp) bool {
	m := pattern.FindStringSubmatch(text)
	return m != nil && m[1] == node
}

func gatewayObservation(node, text string) string {
	m := gatewayCapture.FindStringSubmatch(text)
	if m != nil && m[1] != node {
		// The comparison node may come first. Require the immediately
		// following clause to name its own gateway, entry and outcome.
		_, next, _ := strings.Cut(text, m[0])
		m = gatewayCapture.FindStringSubmatch(next)
		if m == nil || !strings.HasPrefix(next, m[0]) {
			return ""
		}
	}
	if m != nil && m[1] == node {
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
	peerVerdict     = regexp.MustCompile(`(?i)(?:(?:与|和|跟)(?:主机|备机|对端)|(?:出接口|出口|源地址|源\s*IP|网段|路由|下一跳))(?:不同|不一致|有差异)|不同段(?:或未配置)?`)
	peerWarning     = regexp.MustCompile(`(?:不能|不要|不可|不得|无法)(?:仅|只)?(?:因为?|凭|根据)(?:两台|主备|两端)?$`)
	peerConclusion  = regexp.MustCompile(`^[，,]?\s*(?:就|即|便|则|就能|即可|足以|可以|可)(?:判定|视为|证明|解释|说明|认定)?(?:是|为)?(?:主机|备机|本机|网络|网关|配置|路由)?(?:有故障|故障|异常|有问题|不通|错误)`)
	copyPeer        = regexp.MustCompile(`(?:按|参照|照搬|套用)(?:主机|备机|对端)(?:的|同项|配置|设置|路由){0,3}(?:补齐|修改|调整|配置|设置)(?:主机|备机|本机|网卡|路由|地址|参数|设置)|(?:主机|备机|对端)的?(?:网络)?(?:配置|路由|设置|地址)(?:直接)?(?:复制|同步|照搬)到(?:主机|备机|本机)`)
	// A reported transmission must be established for the failed node.
	// Keep requirements and conditionals ("确认…后", "如果…") out of these statements.
	replyAssertion = regexp.MustCompile(`(?:^|[。；;\n])\s*(?:目前|现在|当前)?(已经?确认|已经?核实)?(?:后端|目标端|服务器)(?:确认)?(?:已经?收到.{0,10}?请求[，,])?(?:确认)?(已经?)?(?:向|给)?(主机|备机)?(?:发出|发送|返回)(了?)(?:应答|回包|响应)(?:[。；;，,\n]|$)`)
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

var repeatSendCheck = regexp.MustCompile(`(?:核实|核对|确认|检查)[^，,。；;\n]{0,15}(?:是否|有没有|有无)(?:已|已经)?(?:发出|发送|返回)(?:了)?(?:响应|回包|应答)`)

func (o probeObservations) unsupportedClaim(text string) string {
	if pathDiagnosis.MatchString(text) {
		return "probe_inference"
	}
	// Peers have independent addressing and routing. A difference alone
	// neither proves a fault nor makes the other node a configuration template.
	for _, pos := range peerVerdict.FindAllStringIndex(text, -1) {
		if peerConclusion.MatchString(text[pos[1]:]) && !peerWarning.MatchString(text[:pos[0]]) {
			return "probe_inference"
		}
	}
	for _, part := range probeClause.FindAllString(text, -1) {
		for _, pos := range copyPeer.FindAllStringIndex(part, -1) {
			prefix := strings.TrimRight(strings.TrimSpace(part[:pos[0]]), "把将")
			if !peerSourceCaution.MatchString(prefix) {
				return "probe_change"
			}
		}
	}
	if o.OtherRequest != "" || o.RequestMiss != "" {
		for _, claim := range endpointReceived.FindAllStringSubmatch(text, -1) {
			if claim[1] == "" || claim[1] == o.Node {
				return "probe_capture"
			}
		}
	}
	if (o.Node != "发起端" || o.RequestSeen || o.Ingress == ingressMiss) && !o.ReplySent {
		for _, claim := range replyAssertion.FindAllStringSubmatch(text, -1) {
			asserted := claim[1] != "" || claim[2] != "" || claim[4] != ""
			if asserted && (claim[3] == "" || claim[3] == o.Node) {
				return "probe_capture"
			}
		}
	}
	for _, sentence := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。；;\n", r) }) {
		// A new probe needs its own evidence. For the current probe, move
		// on to the return path once the server's transmission is confirmed.
		if o.ReplySent && o.Ingress == ingressMiss && strings.Contains(sentence, "后端") &&
			repeatSendCheck.MatchString(sentence) && !captureCaution.MatchString(sentence) &&
			!strings.Contains(sentence, "复测") && !strings.Contains(sentence, "重新探测") {
			return "probe_capture"
		}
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

// Require a completed probe and an observation for the failed gateway.
// Starting a new capture does not imply the backend received a request.
var retestStart = regexp.MustCompile(`(?i)^\s*我?(?:这次|本次|刚才)?(?:(?:只让|让|由|(?:重新)?在)?(主机|备机)上?)?(?:已经?)?(?:单独)?(?:(?:` +
	renewProbe.String() + `|又测|(?:又|重新)\s*ping\s*)了?|测了)(?:一次)?后?[，,。；;]`)
var endpointMissed = regexp.MustCompile(endpointPrefix + `(?:没(?:有)?|未)(?:收到|看到|抓到|见)(?:来自)?(主机|备机)的?(?:ICMP\s*)?(?:请求包?|探测包)` + endpointEnd)
var requestCorrection = regexp.MustCompile(`^\s*我?(?:(?:前面|刚才|之前)说错了?|更正(?:一下)?)[，,。；;：:]\s*`)

const (
	requestNotSeen  = "后端未见请求"
	requestRetest   = "本次复测后端未见请求"
	requestRevised  = "更正为后端未见请求"
	requestConflict = "收发记录冲突，需核对是否同一次探测"
)

// Without a retest, a contradictory report could refer to a different
// packet. Only an explicit correction supersedes the older observation.
func missingRequestReport(node, text string) string {
	if differentProbe.MatchString(text) || connectionProbe.MatchString(text) || otherTest.MatchString(text) {
		return ""
	}
	status := requestNotSeen
	if prefix := requestCorrection.FindString(text); prefix != "" {
		text, status = text[len(prefix):], requestRevised
	}
	if m := gatewayCapture.FindStringSubmatch(text); m != nil && m[1] == node && strings.HasPrefix(text, m[0]) {
		text = text[len(m[0]):]
	}
	if m := endpointMissed.FindStringSubmatch(text); m != nil && m[1] == node && strings.HasPrefix(text, m[0]) {
		return status
	}
	return ""
}

func confirmedProbeRetest(node, text string) bool {
	m := retestStart.FindStringSubmatch(text)
	if m == nil || m[1] != "" && m[1] != node || differentProbe.MatchString(text) || connectionProbe.MatchString(text) || otherTest.MatchString(text) {
		return false
	}
	report := text[len(m[0]):]
	for _, pattern := range []*regexp.Regexp{endpointReceived, endpointMissed, endpointReplied, gatewayCapture} {
		if r := pattern.FindStringSubmatch(report); r != nil && strings.HasPrefix(report, r[0]) && r[1] != "" && r[1] == node {
			return true
		}
	}
	return false
}

func observeProbe(question string) probeObservations {
	node := probeOrigin(question)
	// An incorrect response association invalidates that response only.
	// Keep the request observed at the backend and allow later confirmation.
	obs := probeObservations{Node: node}
	var requestOwner string
	var addressedReply bool
	for update := range strings.SplitSeq(question, "\n") {
		if uncertainPacket.MatchString(update) {
			continue
		}
		correction := correctedReplyOwner(update)
		if correction == "" && differentProbe.MatchString(update) {
			continue
		}
		if owner := correctedRequestOwner(update); owner != "" && owner != node && node != "发起端" {
			// Withdraw only the receipt and any response inferred from it.
			// A separately addressed reply or gateway capture is independent.
			requestOwner, obs.OtherRequest, obs.RequestSeen, obs.RequestMiss = owner, owner, false, ""
			if !addressedReply {
				obs.ReplySent = false
			}
			if obs.Ingress == "" {
				obs.MissedAt = ""
			}
			continue
		}
		retest := confirmedProbeRetest(node, update)
		if retest {
			// Keep the path checks, then process only this attempt's packet evidence.
			obs = probeObservations{Node: node, Path: obs.Path}
			requestOwner, addressedReply = "", false
		} else if miss := missingRequestReport(node, update); miss != "" {
			if miss != requestRevised && (obs.RequestSeen || obs.ReplySent || obs.RequestMiss == requestConflict) {
				miss = requestConflict
			}
			obs.RequestMiss, obs.RequestSeen, obs.ReplySent = miss, false, false
			requestOwner, addressedReply = "", false
		}
		point := "未说明采集点"
		// An unqualified response refers to the last reported request,
		// which can be from the working comparison node.
		for _, clause := range strings.FieldsFunc(update, func(r rune) bool {
			return strings.ContainsRune("，,。；;", r)
		}) {
			obs.recordChecks(clause)
			// A miss on the healthy node is not a miss on this probe.
			if m := gatewayCapture.FindStringSubmatch(clause); m != nil && m[1] != node {
				continue
			}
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
				if observed == ingressMiss {
					obs.MissedAt = node + "入口"
				} else if obs.MissedAt == node+"入口" {
					obs.MissedAt = ""
				}
			}
			if retest && !obs.RequestSeen && !obs.ReplySent && captureFor(node, clause, endpointMissed) {
				obs.RequestMiss = requestRetest
			}
			if source := endpointReceived.FindStringSubmatch(clause); source != nil {
				requestOwner = source[1]
				if requestOwner == node || requestOwner == "" && obs.OtherRequest == "" {
					obs.RequestSeen, obs.RequestMiss, obs.OtherRequest = true, "", ""
				}
			}
			if response := endpointReplied.FindStringSubmatch(clause); response != nil {
				if response[1] == node || response[1] == "" && obs.RequestMiss == "" && obs.OtherRequest == "" && (requestOwner == "" || requestOwner == node) {
					addressedReply = response[1] == node
					obs.ReplySent, obs.MissedAt, obs.OtherReply = true, "", ""
					// A confirmed transmission resolves the server-side question
					// independently of a capture at the receiving gateway.
					if obs.Ingress == ingressMiss {
						obs.MissedAt = node + "入口"
					}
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
