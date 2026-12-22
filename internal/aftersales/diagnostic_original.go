package aftersales

import (
	"cmp"
	"context"
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
)

// A dedicated NSAG group may not have other gateways in its local catalog.
// An explicit mention of one must still prevent a default-product lookup.
var otherDiagnosticGateway = regexp.MustCompile(`(?i)\b(?:AISG|TBSG|SSL-?[56W]|SAG-W)\b`)

var (
	browserError   = regexp.MustCompile(`\bERR_[A-Z0-9_]+\b`)
	otherHandshake = regexp.MustCompile(`管理(?:台|面|地址)|后端|PPS|插件|(?:没|未|并非|不是|不再).{0,8}ERR_`)
)

// Match explicit deductions from the switch or aggregate counters. A
// separate, correlated observation at the receiving node is different.
var loadStatusVerdict = regexp.MustCompile(`(?:^|[，,。；;！？\n])\s*(?:页面|自负载|负载状态|备节点|备机)?的?` +
	`(?:开关(?:已经?)?(?:开启|打开|开着|是开的)|(?:累计)?(?:计数|包数|报文数|连接数)(?:增加|变化|增长|在?涨|上涨|为[零0]))了?[，,]?\s*` +
	`就?能?(?:说明|证明|意味着|表明)(?:备节点|备机)(?:已经?)?(?:收到|接到|分到|故障|异常|没有收到|未收到)`)

var (
	loadInquiry     = regexp.MustCompile(`哪|多少|几[条个]|怎么|怎样|如何|能否|验收|核对|查看|查一下|[只请想要][看查]|[?？]`)
	otherLoadIntent = regexp.MustCompile(`热备|外部负载|重置|清空|切换|(?:修改|调整|变更|设置|关闭|禁用)(?:集群)?(?:自负载|转发|连接|开关)|(?:如何|怎样|怎么|想|需要|计划)(?:配置|修改|设置|调整|填)`)
	loadDestination = regexp.MustCompile(`转发(?:地址|\s*IP)|(?:转发?|分发|分配)(?:到|给)了?哪`)
	loadConnections = regexp.MustCompile(`连接[数量]|(?:多少|几)[条个]?连接|连(?:接)?了?(?:多少|几[条个])`)
	loadPackets     = regexp.MustCompile(`(?:包|报文)[数量]|(?:多少|几)个?(?:包|报文)`)
)

// Require a read-only question about at least two distinct status columns.
// A destination alone might be a configuration target, and a single
// counter can refer to unrelated traffic or a connection limit.
func asksLoadMetrics(text string) bool {
	if !strings.Contains(text, "自负载") || !loadInquiry.MatchString(text) ||
		otherLoadIntent.MatchString(text) || wiringPlan.MatchString(text) {
		return false
	}
	connections, packets := loadConnections.MatchString(text), loadPackets.MatchString(text)
	return connections && packets || loadDestination.MatchString(text) && (connections || packets || strings.Contains(text, "计数"))
}

// Long field reports can bury the technical terms below the acceptance
// threshold. Narrow only the lookup, never the user's actual question.
type diagnosticTopic struct {
	query    string
	anchors  []string
	boundary string
	focus    string
}

const (
	spaAccess     = "SPA telnet TCP 真实业务访问 放行"
	siteHandshake = "SM2 站点证书 RSA 国密 浏览器"
	loadStatus    = "集群自负载 负载状态 转发地址 连接数 包数"
)

func diagnosticLookup(message string) diagnosticTopic {
	text := strings.ToUpper(message)
	var topics []diagnosticTopic
	// The code can also appear in an error index or on a different TLS leg.
	// Prefer the runbook's applicability section over a matching table row.
	proxy := strings.Contains(text, "反向代理") || strings.Contains(text, "反代")
	clientCert := strings.Contains(text, "个人证书") || strings.Contains(text, "UKEY")
	if proxy && clientCert && !otherHandshake.MatchString(text) {
		if codes := browserError.FindAllString(text, 2); len(codes) == 1 && codes[0] == privacy.ClientAuthError {
			topics = append(topics, diagnosticTopic{
				privacy.ClientAuthError,
				[]string{privacy.ClientAuthError, "适用场景", "反向代理", "前端 TLS", "个人证书"},
				"## 只读证据",
				"用一段 guidance 引用这两段原文。保留完整错误码，说明报错指向哪个握手阶段、还不能确定什么。针对本次连接列出只读核查，写清不同协议下接着看什么。仅凭报错不能确定硬件损坏或实际协议。不要写示例、网址、链接或原文出处，不建议改配置。",
			})
		}
	}
	if strings.Contains(text, "SPA") && absentClientProbe(message) {
		topics = append(topics, diagnosticTopic{
			spaAccess,
			[]string{"telnet", "TCP", "真实业务访问", "放行名单", "在线终端"},
			"| 网关实际看到的源地址及 NAT 前后对照 |",
			"先说明连通测试能证明什么。按同一终端和目标举一个经授权的只读业务请求。用户问具体请求时，先用条件式的 Web 场景说明请求哪个页面、对照什么内容、如何区分登录页和业务结果。意外成功时再核对网关所见源和同次授权记录。不要要求查未安装的客户端。",
		})
	}
	if strings.Contains(text, "站点证书") && strings.Contains(text, "SM2") && strings.Contains(text, "RSA") &&
		(strings.Contains(text, "浏览器") || strings.Contains(text, "握手")) {
		topics = append(topics, diagnosticTopic{
			siteHandshake,
			[]string{"SM2", "RSA", "国密模式", "前端 SSL", "签名/加密"},
			"共同上限：浏览器看到某张证书只说明这次客户端握手收到该证书",
			"先交代普通浏览器默认的协议前提。按国际 TLS 与国密模式分别核对，不用‘支持’或‘不支持’作能力判断。仅凭一次收到的证书不能断言客户端发过什么或配置是否正确。保留默认证书，对照同一域名和端口的实际握手和返回证书，再只读核对资源前端。不要把原文中的假设当作实测。",
		})
	}
	if asksLoadMetrics(text) {
		topics = append(topics, diagnosticTopic{
			loadStatus,
			[]string{"集群自负载", "负载状态", "转发地址", "计数", "同一请求"},
			"先锁定业务 VIP、业务 PORT、主机真实业务网卡和从机真实业务网卡",
			"只读说明状态区域和指标，历史示例不代表现场。按时间、业务地址和端口关联备节点业务口的同次访问。区分开关、累计统计、收到请求、发出响应和用户成功，说明还缺哪一项实证。不要给改配建议。",
		})
	}
	if len(topics) != 1 {
		return diagnosticTopic{}
	}
	return topics[0]
}

// Only a unique qualifier actually returned by this page may be added.
// An index overlap or text beyond the page is not a second citation.
func diagnosticBoundary(product string, page []retrieval.Evidence, boundary string) *retrieval.Evidence {
	if boundary == "" || len(page) < 2 || page[0].OriginalSpan == nil ||
		page[0].OriginalSpan.Source == "" || page[0].OriginalSpan.Text == "" || page[0].DocumentID == "" || !approvedNSAGDocument(product, &page[0]) {
		return nil
	}
	first := &page[0]
	var found *retrieval.Evidence
	for i := 1; i < len(page); i++ {
		e := &page[i]
		if !strings.Contains(inlineText(e.Excerpt), boundary) {
			continue
		}
		if found != nil || !approvedNSAGDocument(product, e) || e.DocumentID != first.DocumentID ||
			e.ID == first.ID ||
			e.ApplicableTo != first.ApplicableTo || e.OriginalSpan == nil ||
			e.OriginalSpan.Text != first.OriginalSpan.Text || e.OriginalSpan.Part <= first.OriginalSpan.Part ||
			e.OriginalSpan.Source != first.OriginalSpan.Source || e.OriginalSpan.Start < first.OriginalSpan.End {
			return nil
		}
		found = e
	}
	return found
}

func (topic diagnosticTopic) matches(q retrieval.Query, h *retrieval.Evidence) bool {
	if !approvedNSAGDocument(q.ProductID, h) || h.ApplicableTo != cmp.Or(q.Version, "all") || len(topic.anchors) == 0 {
		return false
	}
	if topic.query == privacy.ClientAuthError && !strings.HasPrefix(h.Title, privacy.ClientAuthError+"排查") {
		return false
	}
	for _, term := range topic.anchors {
		if !strings.Contains(h.Excerpt, term) {
			return false
		}
	}
	return true
}

func (tools *turnTools) diagnosticScope(p modelInput) bool {
	return tools.singleCurrentNSAG() || len(tools.site) == 0 && len(p.Defaults) == 1 && p.Defaults[0] == "nsag"
}

var clientLookupLimit = regexp.MustCompile(onlyLookup + "|" + declineLookup +
	`|仅用|只用|仅根据|只根据|工单|转研|研发|兼容|(?:不是|不走|未用|不用|没有|并非|改用|换成|不再|不经|排除)[^，。；,;]{0,12}(?:ONE\s*CONNECT|L3VPN|网关\s*DNS)`)
var missingClientResource = regexp.MustCompile(`客户端(?:资源)?列表[^，。；,;]{0,8}(?:没有|不见|未显示|不显示|看不到|找不到|为空)`)
var dnsTopology = regexp.MustCompile(`双机|主备|专用|/32|浮动|防火墙|入站|网卡|VIP`)

const clientDNS = "OneConnect DNS"
const clientPublication = "OneConnect 发布给客户端"

// Open the gateway side of a client workflow only when the user identified
// the path. A client name, a lead or an earlier assistant reply is not enough.
func (tools *turnTools) clientGatewayTopic(p *modelInput) diagnosticTopic {
	if !tools.singleCurrentNSAG() || tools.site[0].Version == "" ||
		singleClient(tools.clientContext()) != "oneconnect" {
		return diagnosticTopic{}
	}
	scope := tools.question + "\n" + strings.Join(tools.answers, "\n")
	if clientLookupLimit.MatchString(strings.ToUpper(scope)) || ticketMention.MatchString(scope) ||
		sourceRequest.MatchString(scope) || clientTopic.MatchString(scope) ||
		catalog.WithoutLogExamples(scope, namedClient.FindAllString(scope, -1)) != scope {
		return diagnosticTopic{}
	}
	if p.Previous != nil && (p.Previous.Original != tools.question || p.Previous.Question != nil) {
		return diagnosticTopic{}
	}
	text := strings.ToUpper(tools.question)
	if p.Previous == nil && missingClientResource.MatchString(text) && strings.Contains(text, "门户") &&
		strings.Contains(text, "反向代理") && !strings.Contains(text, "DNS") {
		return diagnosticTopic{
			query:    clientPublication,
			anchors:  []string{"## 反向代理发布给客户端", "OneConnect", "接管", "门户和客户端策略", tools.site[0].Version},
			boundary: "PPS 实际返回",
			focus:    "先核对是否需要客户端接管和目标资源的发布设置。依据原文按同一用户实际收到的策略是否含目标资源，分别说明只读排查方法。门户可见不能证明策略已下发。",
		}
	}
	if strings.Contains(text, "L3VPN") && strings.Contains(strings.ReplaceAll(text, " ", ""), "网关DNS") &&
		strings.Contains(strings.ToUpper(tools.message), "DNS") && !dnsTopology.MatchString(strings.ToUpper(scope)) {
		return diagnosticTopic{
			query:    clientDNS,
			anchors:  []string{"OneConnect", "L3VPN", "DNS", "CIDR", "终端", "策略", "实际 DNS"},
			boundary: "不等于网关自己的 CoreDNS",
			focus:    "只引用本轮已打开的网关原文。区分客户端应查询的网关服务地址和网关的上游列表。分别核对资源授权、终端策略和实际查询。用同一域名对照，勿举例或写地址、命令。先回应本次结果，再给下一项核查，控制在 220 字内。",
		}
	}
	return diagnosticTopic{}
}

func (tools *turnTools) preloadDiagnostic(ctx context.Context, p *modelInput) {
	if tools.service.cfg.Knowledge == nil || tools.probe != unspecified || len(p.Manual) != 0 ||
		tools.skipRecovery(*p) || strings.Contains(tools.message, "工单") || strings.Contains(tools.message, "源码") ||
		ticketMention.MatchString(tools.message) {
		return
	}
	if !tools.diagnosticScope(*p) {
		return
	}
	topic := p.lookupDiagnostic(tools.message)
	if len(tools.clientContext()) != 0 {
		topic = tools.clientGatewayTopic(p)
		if topic.query == "" {
			return
		}
	}
	scope := tools.question + "\n" + tools.message
	if certificateIssuer.MatchString(scope) || otherDiagnosticGateway.MatchString(scope) {
		return
	}
	if topic.query == "" {
		tools.preloadCommand(ctx, p)
		return
	}
	o, err := tools.site.Resolve(catalog.Selection{ProductID: "nsag"})
	if err != nil {
		return
	}
	q := tools.knowledgeQuery(o, "answer", topic.query)
	if tools.preloadOriginal(ctx, p, q, "diagnostic_lookup", topic.matches, topic.boundary) != "" {
		p.DiagnosticFocus = topic.focus
		if topic.query == clientDNS && len(p.Manual) == 2 {
			// The qualifier ends before a separate dual-node deployment
			// example. Keep the full source in the underlying citation.
			qualifier, _, _ := strings.Cut(p.Manual[1].Text, "\n\n")
			if strings.Contains(qualifier, topic.boundary) {
				p.Manual[1].Text = qualifier
			}
		}
		if p.Previous != nil {
			p.DiagnosticFocus += "以本轮新增问题为主，重新按原文查证，给出下一步和判断依据，勿复述上轮。"
		}
	}
}
