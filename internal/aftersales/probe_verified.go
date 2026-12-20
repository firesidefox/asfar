package aftersales

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
)

// A simple report ends in the two gateway results. Requests for another
// investigation, an operation or a diagnosis still need an agent turn.
var extraProbeIntent = regexp.MustCompile(`(?i)请|如何|怎么|为什么|命令|脚本|日志|告警|补丁|回退|重启|切换|缺陷|怀疑|猜|可能|不确定|另外|还有|VPN|客户端|用户|证书|工单|源码|[?？]`)

func plainGatewayReport(text string) bool {
	if extraProbeIntent.MatchString(text) {
		return false
	}
	parts := probeClause.FindAllString(text, -1)
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts[len(parts)-2:] {
		part = strings.TrimSpace(part)
		if part == "" {
			return false
		}
		if healthyProbeNode.FindString(part) == part {
			continue
		}
		failure := failedProbeNode.FindString(part)
		if failure == "" || part != failure && part != failure+"通" {
			return false
		}
	}
	return true
}

// Only consume an entire packet report. An old observation or an
// unrelated request attached to a valid observation cannot trigger this.
var noProbeResponse = regexp.MustCompile(`^(?:但(?:是)?)?(?:没(?:有)?看到|未见|没抓到)(?:匹配的?)?(?:响应|回包|应答)$`)

func explicitPacketReport(node, text string) bool {
	if owner := correctedRequestOwner(text); owner != "" {
		return owner != node
	}
	if owner := correctedReplyOwner(text); owner != "" {
		// The observation parser accepts corrections in a longer message.
		// Only answer directly when the correction is the whole request.
		return owner != node && (correctionWithNextStep.MatchString(text) ||
			reassignedReply.FindString(text) == text || reassignedOwner.FindString(text) == text)
	}
	if strings.ContainsAny(text, "?？\n") {
		return false
	}
	retest := confirmedProbeRetest(node, text)
	miss := missingRequestReport(node, text)
	if retest {
		text = text[len(retestStart.FindString(text)):]
	} else if miss == requestRevised {
		text = text[len(requestCorrection.FindString(text)):]
	}
	reported := false
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("，,。；;", r) }) {
		part = strings.TrimSpace(part)
		if (retest || miss != "") && captureFor(node, part, endpointMissed) {
			reported = true
		} else if m := endpointReceived.FindStringSubmatch(part); m != nil && m[1] == node {
			reported = true
		} else if m := endpointReplied.FindStringSubmatch(part); m != nil && m[1] == node {
			reported = true
		} else if gatewayObservation(node, part) != "" {
			reported = true
		} else if !reported || !noProbeResponse.MatchString(part) {
			return false
		}
	}
	return reported
}

func (tools *turnTools) directGatewayReport(ctx context.Context, p modelInput, inputs string, next conversation) string {
	if len(p.Defaults) != 1 || p.Defaults[0] != "nsag" || len(p.Manual) != 1 || tools.preloadQuery == "" ||
		!plainGatewayReport(next.Original) {
		return ""
	}
	if p.Previous == nil {
		return tools.checkedProbeReport(ctx, p, inputs, next)
	}
	node := probeOrigin(next.Original)
	if tools.preloadQuery != captureKeywords || !explicitPacketReport(node, tools.message) {
		return ""
	}
	id := p.Manual[0].ID
	c := tools.evidence[id]
	o, ok := probeDevice(tools.site)
	if !ok || !c.original || c.role != "current" || c.object != o.ObjectRef ||
		!captureSettings(tools.knowledgeQuery(o, "answer", captureKeywords), &c.item) {
		return ""
	}
	check := tools.checkedProbeReport(ctx, p, inputs, next)
	if check == "" {
		return ""
	}
	// Site observations come from the operator, not from the capture manual.
	first, rest, _ := strings.Cut(check, "。")
	text := "**按你的反馈，" + first + "。** " + strings.TrimSpace(rest) + "\n\n网关侧使用数据包捕获时，核对网络接口、抓取时间和过滤表达式。只回传脱敏结果。"
	ids := []string{id}
	body, why := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: ids})
	if why != "" {
		tools.activity("probe_check", why)
		return ""
	}
	tools.citations("probe_check", "accepted", time.Time{}, ids)
	return body
}
