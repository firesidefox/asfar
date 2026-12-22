package aftersales

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

var (
	otherManagementTask = regexp.MustCompile(`(?i)故障|异常|超时|不通|失败|报错|无法|打不开|连不上|配置|改动|修改|放行|开通|暴露|公网|安装|卸载|重启|切换|升级|补丁|定制|命令|源码|工单|业务|反代|代理|客户端|主备|热备|另外|另一个|其他问题|patch|docker`)
	previousComponent   = regexp.MustCompile(`(?:上一台|前一台|刚才那台)的?(?:管理网关)?组件(?:名称|名字|名)?(?:来)?(?:查|核对|看|确认|一样|相同|吗|[?？])`)
)

// The table lists components across releases. A container name in that
// table alone cannot identify the owner for an observed release.
func managementOwner(text, version string) string {
	var owner string
	for line := range strings.SplitSeq(text, "\n") {
		if !strings.Contains(line, "适用版本线") || !strings.Contains(line, "管理网关") {
			continue
		}
		for _, fact := range documentedOwner.FindAllStringSubmatch(inlineText(line), -1) {
			if !supportsListenerOwner(line, version, fact[5]) {
				continue
			}
			if owner != "" && !strings.EqualFold(owner, fact[5]) {
				return ""
			}
			owner = fact[5]
		}
	}
	return owner
}

// Keep the requested pair unordered until the two published rows give
// their roles. A partial match or a different component is insufficient.
func managementRows(page []retrieval.Evidence, ports [2]string, owner string) []retrieval.Evidence {
	rule := page[0]
	for i := 1; i+1 < len(page); i++ {
		local, entry := page[i], page[i+1]
		if local.DocumentID != rule.DocumentID || entry.DocumentID != rule.DocumentID ||
			local.ApplicableTo != rule.ApplicableTo || entry.ApplicableTo != rule.ApplicableTo ||
			entry.MatchStart != local.MatchStart+1 || !approvedNSAGDocument("nsag", &local) || !approvedNSAGDocument("nsag", &entry) {
			continue
		}
		https := managementEntryNumber(entry.Excerpt)
		for j, port := range ports {
			if https == ports[1-j] && pairedManagementListeners(local.Excerpt, entry.Excerpt, port, owner) {
				return []retrieval.Evidence{rule, local, entry}
			}
		}
	}
	return nil
}

// A new appliance has its own observation and case. Carry only the name
// used in the last delivered comparison, then reopen the new release rule.
func (tools *turnTools) managementComparison(ctx context.Context, p modelInput, previous string) (string, string, bool) {
	msg := tools.message
	if tools.service.cfg.Knowledge == nil || !tools.singleCurrentNSAG() || !strings.Contains(msg, "组件") ||
		tools.skipRecovery(p) || !p.onlyProduct("nsag", msg) || otherDiagnosticGateway.MatchString(msg) ||
		otherManagementTask.MatchString(msg) || ticketMention.MatchString(msg) || len(deploymentRelease.FindAllString(msg, 2)) != 1 {
		return "", "", false
	}
	o := tools.site[0]
	if o.Source != p.MessageRef || o.VersionStatus != "confirmed" || listenerRelease(o.Version) == nil || o.Build != "" {
		return "", "", false
	}
	ports := retrieval.ManagementPorts(msg)
	follow := previous != "" && strings.Contains(msg, "另一台") && previousComponent.MatchString(msg)
	if follow {
		if standaloneNumber.MatchString(concreteValue.ReplaceAllString(msg, "")) {
			return "", "", false
		}
	} else if ports[0] == "" || strings.Contains(msg, "另一台") || !strings.Contains(msg, "管理网关") {
		return "", "", false
	}
	q := tools.knowledgeQuery(o, "answer", "管理网关 组件")
	match := func(q retrieval.Query, h *retrieval.Evidence) bool {
		return approvedNSAGDocument(q.ProductID, h) && h.ApplicableTo == q.Version && h.DocumentID != "" &&
			managementOwner(h.Excerpt, q.Version) != ""
	}
	id := tools.preloadPage(ctx, &p, q, "diagnostic_lookup", match, func(doc retrieval.DocumentPage) []retrieval.Evidence {
		page := doc.Passages
		if follow {
			return page[:1]
		}
		return managementRows(page, ports, managementOwner(page[0].Excerpt, q.Version))
	})
	if id == "" {
		return "", "", false
	}
	owner := managementOwner(tools.evidence[id].item.Excerpt, q.Version)
	if owner == "" {
		return "", "", false
	}
	ids := []string{id}
	body := "**按 " + q.Version + " 标准部署，管理网关使用 " + owner + "。**\n\n"
	if follow {
		if strings.EqualFold(previous, owner) {
			body += "两台的标准组件名称相同。"
		} else {
			body += "不能直接沿用上一台的 " + previous + "。"
		}
		body += "请先只读核对这台网关的组件实例和实际监听，再查对应的管理接口。"
	} else {
		ids = append(ids, p.Manual[1].ID, p.Manual[2].ID)
		entry := managementEntryNumber(tools.evidence[ids[2]].item.Excerpt)
		local := ports[0]
		if entry == local {
			local = ports[1]
		}
		body += "1. " + local + " 是网关本机管理端口，用于在本机查询管理接口。\n" +
			"2. " + entry + " 是管理 Web/API HTTPS 入口，用于打开管理页面。\n\n" +
			"请只读核对现场组件和实际监听，不能仅凭端口表判断网络可达。"
	}
	answer, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: body, EvidenceIDs: ids})
	if reason != "" {
		tools.activity("diagnostic_check", reason)
		return "", "", false
	}
	tools.citations("diagnostic_check", "accepted", time.Time{}, ids)
	return answer, owner, follow
}
