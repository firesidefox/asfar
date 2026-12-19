package aftersales

import (
	"cmp"
	"context"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
)

// A dedicated NSAG group may not have other gateways in its local catalog.
// An explicit mention of one must still prevent a default-product lookup.
var otherDiagnosticGateway = regexp.MustCompile(`(?i)\b(?:AISG|TBSG|SSL-?[56W]|SAG-W)\b`)

// Match explicit deductions from the switch or aggregate counters. A
// separate, correlated observation at the receiving node is different.
var loadStatusVerdict = regexp.MustCompile(`(?:^|[，,。；;！？\n])\s*(?:页面|自负载|负载状态)?(?:开关(?:已经?)?(?:开启|打开)|(?:计数|包数|连接数)(?:增加|变化|增长|为[零0]))了?[，,]?\s*(?:就)?(?:说明|证明|意味着|表明)(?:备节点|备机)(?:已经?)?(?:收到|接到|故障|异常|没有收到|未收到)`)

// Long field reports can bury the technical terms below the acceptance
// threshold. Narrow only the lookup, never the user's actual question.
type diagnosticTopic struct {
	query   string
	anchors []string
	focus   string
}

func diagnosticLookup(message string) diagnosticTopic {
	text := strings.ToUpper(message)
	var topics []diagnosticTopic
	if strings.Contains(text, "SPA") && absentClientProbe(message) {
		topics = append(topics, diagnosticTopic{
			"SPA telnet TCP 真实业务访问 放行",
			[]string{"telnet", "TCP", "真实业务访问", "放行名单", "在线终端"},
			"先说明连通测试能证明什么。按同一终端和目标举一个经授权的只读业务请求。用户问具体请求时，先用条件式的 Web 场景说明请求哪个页面、对照什么内容、如何区分登录页和业务结果。意外成功时再核对网关所见源和同次授权记录。不要要求查未安装的客户端。",
		})
	}
	if strings.Contains(text, "站点证书") && strings.Contains(text, "SM2") && strings.Contains(text, "RSA") &&
		(strings.Contains(text, "浏览器") || strings.Contains(text, "握手")) {
		topics = append(topics, diagnosticTopic{
			"SM2 站点证书 RSA 国密 浏览器",
			[]string{"SM2", "RSA", "国密模式", "前端 SSL", "签名/加密"},
			"先交代普通浏览器默认的协议前提。按国际 TLS 与国密模式分别核对，不用‘支持’或‘不支持’作能力判断。仅凭一次收到的证书不能断言客户端发过什么或配置是否正确。保留默认证书，对照同一域名和端口的实际握手和返回证书，再只读核对资源前端。不要把原文中的假设当作实测。",
		})
	}
	if strings.Contains(text, "自负载") && strings.Contains(text, "转发地址") &&
		(strings.Contains(text, "连接数") || strings.Contains(text, "包数") || strings.Contains(text, "计数")) {
		topics = append(topics, diagnosticTopic{
			"集群自负载 负载状态 转发地址 连接数 包数",
			[]string{"集群自负载", "负载状态", "转发地址", "计数", "同一请求"},
			"只读说明状态区域和指标，历史示例不代表现场。按时间、业务地址和端口关联备节点业务口的同次访问。区分开关、累计统计、收到请求、发出响应和用户成功，说明还缺哪一项实证。不要给改配建议。",
		})
	}
	if len(topics) != 1 {
		return diagnosticTopic{}
	}
	return topics[0]
}

func (topic diagnosticTopic) matches(q retrieval.Query, h *retrieval.Evidence) bool {
	if !approvedNSAGDocument(q.ProductID, h) || h.ApplicableTo != cmp.Or(q.Version, "all") || len(topic.anchors) == 0 {
		return false
	}
	for _, term := range topic.anchors {
		if !strings.Contains(h.Excerpt, term) {
			return false
		}
	}
	return true
}

func (tools *turnTools) preloadDiagnostic(ctx context.Context, p *modelInput) {
	if tools.service.cfg.Knowledge == nil || tools.probe != unspecified || len(p.Manual) != 0 ||
		tools.skipRecovery(*p) || strings.Contains(tools.message, "工单") || strings.Contains(tools.message, "源码") ||
		ticketMention.MatchString(tools.message) || len(tools.clientContext()) != 0 {
		return
	}
	defaultNSAG := len(tools.site) == 0 && len(p.Defaults) == 1 && p.Defaults[0] == "nsag"
	if !tools.singleCurrentNSAG() && !defaultNSAG {
		return
	}
	topic := diagnosticLookup(tools.message)
	scope := tools.question + "\n" + tools.message
	if topic.query == "" || certificateIssuer.MatchString(scope) || otherDiagnosticGateway.MatchString(scope) {
		return
	}
	o, err := tools.site.Resolve(catalog.Selection{ProductID: "nsag"})
	if err != nil {
		return
	}
	q := tools.knowledgeQuery(o, "answer", topic.query)
	if tools.preloadOriginal(ctx, p, q, "diagnostic_lookup", topic.matches) != "" {
		p.DiagnosticFocus = topic.focus
		if p.Previous != nil && p.LastReply != "" {
			p.DiagnosticFocus += "上轮已答内容仅作背景。先回答本轮新增的具体问题，给出下一步和判据，勿复述上一条回复。"
		}
	}
}
