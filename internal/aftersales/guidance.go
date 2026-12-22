package aftersales

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
)

const maxRepairPassages = 6

var (
	guidanceOpening  = regexp.MustCompile(`^\*\*[^*\n]+\*\*`)
	reservedGuidance = regexp.MustCompile(`(?i)来源[：:]|^(?:来源|参考资料|源码定位|关联记录|转研进度|需要研发协助)|://|www\.|SOURCES:|＠|\bev_(?:[1-6]|[0-9]{15}|[A-Z2-7]{16})\b`)
	concreteValue    = regexp.MustCompile(`(?i)\b(?:[a-z0-9_-]+\.)+[a-z0-9_-]+:\d{1,5}\b|\b\d+(?:\.\d+){2,}\b|\$[a-z_][a-z0-9_]*`)
	menuSpacing      = strings.NewReplacer(" ", "", "->", "→", "」→「", "→", "”→“", "→")
	menuLabelFormat  = strings.NewReplacer(" ", "", "->", "→", "“", "「", "”", "」")
	quotedMenu       = regexp.MustCompile(`[“「][^”」\n\x60]{1,180}[”」]`)
	riskyOperation   = regexp.MustCompile(`(?i)重启|停机|停服|删除|清空|禁用|绕过|重置|卸载|格式化|强制|降级|恢复出厂|\b(?:sudo|curl|wget|powershell|systemctl|chmod|shutdown|reboot)\b`)
	quotedTitle      = regexp.MustCompile(`《[^《》\n]+》`)
	diagnosticIssue  = regexp.MustCompile(`(?:页面|内容|其他)兼容性?问题`)
	resourceSymptom  = regexp.MustCompile(`(^|[。；\n])\s*(?:[0-9]+[.、]\s*)?(?:若|如果|当)(?:已连接但|连接后)(?:个别|部分)?资源不可用[，,]\s*(?:请)?(?:另查|核对|查看|检查|记录)`)
	policyVerdict    = regexp.MustCompile(`(?:^|[，,。；;：:\n]|门户可见|列表里?没有)(?:说明|表明|证明|可以确定|意味着)?(?:客户端)?(?:个人)?策略(?:尚未|未|没有|已)下发`)
	switchVerdict    = regexp.MustCompile(`(?:^|[，,。；;：:\n])(?:说明|表明|证明|可以确定|意味着)?[「“]?发布给客户端[」”]?的?开关(?:当前|已经|已|为|是|[：:])+(?:关闭|开启|打开)`)
	fieldCheck       = regexp.MustCompile(`(?:核对|确认|检查|验证|实测)(?:(?:用户|两端|对端|本机|业务|客户端)?能否(?:正常)?(?:访问|登录|打开|连通)|(?:业务|服务|链路)是否可用|(?:同一)?(?:终端|客户端)访问(?:该|同一|目标)资源能否(?:看到|获取)(?:业务|目标)内容)`)
	portExclusion    = regexp.MustCompile(`(?:\b[0-9]{2,5}\b|端口)[^。；;！？\n]{0,40}(?:不适用|没有对应依据|不能用于|不再使用)|` +
		`(?:不适用|不要检查|不用检查|无需检查)[^，,。；;！？\n]{0,18}\b[0-9]{2,5}\b\s*端口`)
	uncertainPort = regexp.MustCompile(`(?:不能|无法|不足以)(?:仅凭此|据此)?(?:断定|判定|推断|说明|证明|确认)\s*[0-9]{2,5}\s*(?:端口)?不适用`)
	citedLabel    = regexp.MustCompile(`《[^《》\n]*高可用[^《》\n]*》|[“「](?:[^“「”」\n]*→[ \t]*高可用性|高可用性[ \t]*→[^“「”」\n]+)[”」]|` +
		`(?:核对|检查|查看)(?:当前)?[“「]?(高可用(?:页面|配置|菜单)|允许登录方式)`)
	// Limit the check to explicit deductions from headers or status alone.
	// A separate observation from a preview or body capture is valid.
	bodyFromHeaders = regexp.MustCompile(`(?i)(?:Content-Type|响应头|状态码)\s*(?:只能|只|能|足以|直接|已经|已)?(?:说明|证明|表明|确认|断定)` +
		`(?:[^，,。；;？?！!不未无\n]{0,36}、)?(?:实际|响应)?(?:(?:正文|响应体)(?:就是|为|是[^否])|返回的?是\s*(?:HTML|JSON|图片|验证码|登录页|错误页)\s*(?:正文|内容))`)
	// A selected certificate alone proves neither the client's offer nor
	// the state of another certificate. Keep the deduction explicit.
	offerFromCert = regexp.MustCompile(`(?i)(?:^|[，,。；;！？\n]|因此)\s*(?:本次|这次)?(?:浏览器|客户端|抓包)?(?:只|仅)?(?:抓到|看到|见到|见|收到|拿到|返回)\s*RSA\s*(?:站点证书|证书)?` +
		`[，,]?\s*(?:就)?(?:证明|说明|属于|意味着|是因为)\s*` +
		`(?:(?:客户端|浏览器)(?:未|没有)发起国密握手|SM2\s*(?:站点证书|证书)?(?:配置)?(?:已经?)?(?:失效|生效|配错))`)
	browserStep    = regexp.MustCompile(`(改用|使用)支持国密模式的浏览器`)
	signatureCheck = regexp.MustCompile(`(^|[。；！？\n])\s*(?:[0-9]+[.、]\s*)?(?:请|建议)?(?:先|优先)?(?:核查|检查|排查|核对)签名算法兼容性(?:问题)?([，。；\n]|$)`)
	serviceCheck   = regexp.MustCompile(`(?:(?:请(?:检查|确认|核对)|是否[^，,。；;！？\n]{1,48}[，,]并确认)(?:其|该地址的)|(?:^|[，,。；;（(\n])\s*需要?)` +
		`\s*((?:UDP/TCP|TCP/UDP|UDP|TCP) [0-9]{1,5} 服务)(?:是否)?可用([，,。；;！？）)\n]|$)`)
	hypothesis      = regexp.MustCompile(`支持(\s*(?:该|这个|这一|上述|[A-Za-z0-9_-]+\s*(?:方向)?的)假设)`)
	commandTemplate = regexp.MustCompile(`\x60([\w./-]+(?:[ \t]+[\w./-]+)*)[ \t]+<([^<>\x60\n]+)>`)
	runCommand      = regexp.MustCompile(`(?:执行|运行|查看|看)[ \t:：]*(?:\x60[^\x60\n]+\x60[ \t、，,和]+)*$`)
	probeCommand    = regexp.MustCompile(`^(?:ip|ping6?|traceroute6?|arp|tcpdump)[ \t]+`)
	inlineCode      = regexp.MustCompile("\x60([^\x60\n]+)\x60")
)

// A diagnostic topic and evidence for a hypothesis are not release verdicts.
// Remove only these noun phrases. Keep any other claim in the same sentence.
func diagnosticContent(text string) string {
	return hypothesis.ReplaceAllString(diagnosticIssue.ReplaceAllString(text, "问题"), "$1")
}

// A complete, attributed sentence from an opened publication can explain
// documented capability. Keep every assertion outside the quotation subject
// to the ordinary claim check, and never use a search excerpt as proof.
func (tools *turnTools) maskPublishedClaims(text string, ids []string) string {
	if len(tools.site) > 1 {
		return text
	}
	return quotedMenu.ReplaceAllStringFunc(text, func(quote string) string {
		claim := strings.TrimRight(strings.Trim(quote, "“”「」"), "。！？")
		if !reviewedClaim("", claim) && !releaseClaim.MatchString(claim) {
			return quote
		}
		for _, id := range ids {
			c := tools.evidence[id]
			if !c.original || !approvedNSAGDocument(c.product, &c.item) || c.role != "current" {
				continue
			}
			for _, sentence := range strings.FieldsFunc(inlineText(c.item.Excerpt), func(r rune) bool {
				return r == '。' || r == '！' || r == '？' || r == '\n'
			}) {
				if manualSentence(sentence) == claim {
					return "已引原文"
				}
			}
		}
		return quote
	})
}

// Only mask the noun that looks like a claim, never the whole sentence.
// Titles and menu paths must be cited verbatim. Field names also need a
// read-only action. The original reply still goes through all other checks.
func (tools *turnTools) maskCitedLabels(text string, ids []string) string {
	// A request to verify a particular listener is not a report of its
	// status. Keep any other assertions, including ones in the same clause.
	text = serviceCheck.ReplaceAllStringFunc(text, func(check string) string {
		m := serviceCheck.FindStringSubmatch(check)
		for _, id := range ids {
			c := tools.evidence[id]
			if c.original && approvedNSAGDocument(c.product, &c.item) &&
				strings.Contains(c.item.Excerpt, "确认该地址的 "+m[1]+"可用") {
				return strings.TrimSuffix(check, "可用"+m[2]) + "响应" + m[2]
			}
		}
		return check
	})
	// A conditional check after connecting describes the observed symptom,
	// not a claim about a release or the result of the business request.
	if resourceSymptom.MatchString(text) {
		for _, id := range ids {
			c := tools.evidence[id]
			if c.original && c.item.SourceType == "client" && c.item.ReviewStatus == "client_guidance" &&
				strings.Contains(c.item.Excerpt, "资源不可用") {
				text = resourceSymptom.ReplaceAllString(text, "${1}检查")
				break
			}
		}
	}
	// Some document names contain the noun “支持边界”. Only the exact
	// quoted name of an opened, cited original can identify such a label.
	text = supportTitle.ReplaceAllStringFunc(text, func(label string) string {
		name := strings.TrimSuffix(strings.TrimPrefix(label, "《"), "》")
		before, after, _ := strings.Cut(name, "支持")
		suffix := strings.TrimSuffix(after, ".md")
		if strings.Contains(after, "支持") || supportNegative.MatchString(before) || supportAsk.MatchString(before) ||
			!(suffix == "边界" || strings.HasPrefix(suffix, "边界与") || strings.HasSuffix(before, "技术") && suffix == "答复口径") {
			return label
		}
		for _, id := range ids {
			c := tools.evidence[id]
			if c.original && approvedNSAGDocument(c.product, &c.item) &&
				(name == c.item.Title || name == strings.TrimSuffix(c.item.Title, ".md")) {
				return strings.Replace(label, "支持", "", 1)
			}
		}
		return label
	})
	// A browser qualification in a cited diagnostic step is not a verdict
	// about a product. Keep every other claim in the sentence intact.
	if browserStep.MatchString(text) {
		for _, id := range ids {
			c := tools.evidence[id]
			if c.original && approvedNSAGDocument(c.product, &c.item) && browserStep.MatchString(c.item.Excerpt) {
				text = browserStep.ReplaceAllString(text, "${1}国密浏览器")
				break
			}
		}
	}
	// A request to inspect the signature algorithms is not a verdict.
	// Only mask the complete check clause and only for a cited original.
	if signatureCheck.MatchString(text) {
		for _, id := range ids {
			c := tools.evidence[id]
			if c.original && approvedNSAGDocument(c.product, &c.item) && strings.Contains(c.item.Excerpt, "签名算法") {
				text = signatureCheck.ReplaceAllString(text, "${1}核对签名算法${2}")
				break
			}
		}
	}
	return citedLabel.ReplaceAllStringFunc(text, func(part string) string {
		label := citedLabel.FindStringSubmatch(part)[1]
		if label == "" {
			label = part
		}
		for _, id := range ids {
			passage := inlineText(tools.evidence[id].item.Excerpt)
			if strings.Contains(label, "→") {
				if strings.Contains(menuLabelFormat.Replace(passage), menuLabelFormat.Replace(label)) {
					return strings.Replace(part, "高可用性", "HA", 1)
				}
				continue
			}
			if strings.Contains(passage, label) {
				if label == "允许登录方式" {
					return strings.TrimSuffix(part, label) + "登录方式字段"
				}
				return strings.Replace(part, "高可用", "HA", 1)
			}
		}
		return part
	})
}

// A match is a relevance check, not proof of a capability or a release.
// Require an actual term or phrase from each passage, not just its title.
func mentionsExcerpt(body, excerpt string) bool {
	words := []rune(strings.TrimSpace(inlineText(excerpt)))
	size := min(4, len(words))
	for i := 0; size > 0 && i+size <= len(words); i++ {
		phrase := words[i : i+size]
		if (unicode.IsLetter(phrase[0]) || unicode.IsDigit(phrase[0])) && strings.Contains(body, string(phrase)) {
			return true
		}
	}
	return false
}

// ReplyCodeFence identifies the supported non-executable Markdown fence labels.
func ReplyCodeFence(line string) bool {
	switch line {
	case "```", "```text", "```plaintext", "```shell", "```sh", "```bash", "```powershell", "```cmd":
		return true
	default:
		return false
	}
}

// Code blocks are copyable. Only reproduce literal data from the sanitized
// question or reviewed text. Commands must come from the latter.
func checkedBlocks(text, inputs, reviewed string) bool {
	inside, hasText := false, false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "```") {
			if inside {
				if line != "```" || !hasText {
					return false
				}
			} else if !ReplyCodeFence(line) {
				return false
			}
			inside, hasText = !inside, false
		} else if inside && line != "" {
			if !strings.Contains(reviewed, line) && (!strings.Contains(inputs, line) || strings.ContainsAny(line, " \t|;&$><`\\")) {
				return false
			}
			hasText = true
		}
	}
	return !inside
}

// A prefix of a documented command can pass the substring check above.
// Only flag explicit mandatory arguments in runnable examples, not field
// names, optional arguments, or a separately documented standalone form.
func missingCommandArgument(text, markdown string) bool {
	for _, match := range commandTemplate.FindAllStringSubmatch(markdown, -1) {
		command := "`" + match[1] + "`"
		standalone := strings.Contains(markdown, command)
		// Dropping the angle brackets still leaves an unusable template.
		bare := strings.Join(strings.Fields(match[1]+" "+match[2]), " ")
		for _, line := range strings.Split(text, "\n") {
			for _, code := range inlineCode.FindAllStringSubmatch(line, -1) {
				if strings.EqualFold(strings.Join(strings.Fields(code[1]), " "), bare) {
					return true
				}
			}
			before, after, found := strings.Cut(line, command)
			example := found && runCommand.MatchString(before) && !strings.HasPrefix(strings.TrimSpace(after), "字段")
			if !standalone && (strings.TrimSpace(line) == match[1] || example) {
				return true
			}
		}
	}
	return false
}

// A port, table number or destination seen elsewhere in the turn cannot
// supply an argument. Only reproduce the whole reviewed probe command.
func verifiedProbeCommands(text, markdown string) bool {
	verified := func(cmd string) bool {
		if !probeCommand.MatchString(cmd) || strings.Contains(markdown, "`"+cmd+"`") {
			return true
		}
		return slices.ContainsFunc(strings.Split(markdown, "\n"), func(line string) bool {
			return strings.TrimSpace(line) == cmd
		})
	}
	inside := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inside = !inside
			continue
		}
		if inside && !verified(strings.TrimSpace(line)) {
			return false
		}
		for _, code := range inlineCode.FindAllStringSubmatch(line, -1) {
			if !verified(strings.TrimSpace(code[1])) {
				return false
			}
		}
	}
	return true
}

// A repair can drop unused citations. Keep the order and reject new or
// repeated IDs, even if the original draft listed a passage twice.
func repairCitationError(ids, original []string) string {
	if len(ids) == 0 {
		return "missing"
	}
	remaining := original
	for i, id := range ids {
		if slices.Contains(ids[:i], id) {
			return "duplicate"
		}
		at := slices.Index(remaining, id)
		if at < 0 {
			if slices.Contains(original, id) {
				return "out_of_order"
			}
			return "outside_selection"
		}
		remaining = remaining[at+1:]
	}
	return ""
}

// No tool server is running here. Give one fresh turn the same scoped,
// approved passages and original question, never the rejected draft.
// Only an accepted draft can carry its selected illustrations. A service
// checklist or follow-up must not inherit images from the rejected draft.
func (tools *turnTools) composePublished(ctx context.Context, p modelInput, req codex.Input, items []codex.AnswerItem) (string, int, []string) {
	if tools.clientLookup && comparisonTopic(tools.message) != "" && !tools.skipRecovery(p) {
		if clients := tools.clientContext(); len(clients) > 1 && slices.ContainsFunc(items, func(i codex.AnswerItem) bool {
			return len(i.EvidenceIDs) > 0 && tools.evidence[i.EvidenceIDs[0]].item.SourceType == "client"
		}) {
			// Preserve a clarification or a separate fact already selected
			// for delivery. A checklist must not silently replace either.
			for _, item := range items {
				if item.Kind != "guidance" || slices.ContainsFunc(item.EvidenceIDs, func(id string) bool {
					return tools.evidence[id].item.SourceType != "client"
				}) {
					return "", 0, nil
				}
			}
			if body := tools.clientComparison(items, clients, "guidance"); body != "" {
				return body, 0, nil
			}
			return tools.clientChecklist(p, clients), 0, nil
		}
	}
	draft := tools.draftGuidance
	if tools.needsProductSplit(p) {
		return "", 0, nil
	}
	if len(p.ProductQuestions) == 2 {
		if len(tools.sources)+len(tools.issueNotices) != 0 || tools.clientLookup {
			return "", 0, nil
		}
		failed := tools.failedProducts()
		if len(failed) == 0 {
			return tools.productGuidance(p, items), 0, nil
		}
		// With one failed lookup the remaining section may still be
		// repaired, but only from the successful product's own inputs.
		if len(failed) != 1 || len(items) != 1 {
			return "", 0, nil
		}
		q := p.ProductQuestions[0]
		if q.ID == failed[0] {
			q = p.ProductQuestions[1]
		}
		tools = tools.productScope(q, items[0])
		if tools == nil {
			return "", 0, nil
		}
		p.Message, p.Site, p.ProductQuestions = q.Text, tools.site, nil
		draft = tools.productDraft
	}
	// Split guidance has no single validated draft. Recompose once using
	// only the original scoped citations. Never fold in questions or facts.
	item := items[0]
	if len(items) > 1 {
		item = codex.AnswerItem{Kind: "guidance"}
		for _, part := range items {
			if part.Kind != "guidance" {
				return "", 0, nil
			}
			for _, id := range part.EvidenceIDs {
				if !slices.Contains(item.EvidenceIDs, id) {
					item.EvidenceIDs = append(item.EvidenceIDs, id)
					if len(item.EvidenceIDs) > maxRepairPassages {
						return "", 0, nil
					}
				}
			}
		}
	}
	if item.Kind != "guidance" || len(item.EvidenceIDs) == 0 {
		return "", 0, nil
	}
	// Normalize only the ordinary published workflow's current citation
	// handles before the common scope and supporting-material checks.
	if len(items) == 1 && tools.fieldDirectEligible(p) {
		item = tools.directFieldOriginals(ctx, item)
	}
	if !tools.materialsAnchored(item.EvidenceIDs) {
		return "", 0, nil
	}
	first := tools.evidence[item.EvidenceIDs[0]]
	for _, id := range item.EvidenceIDs {
		c, ok := tools.evidence[id]
		if !ok || c.product != first.product || c.role != first.role || c.object != first.object ||
			!composableScope(c.item, first.item) || (c.item.ReviewStatus != "approved" && c.item.ReviewStatus != "client_guidance" && c.item.ReviewStatus != "source_verified" && c.item.ReviewStatus != "history_verified" && c.item.ReviewStatus != "reference_verified") || !c.item.Readable && reviewedClaim(c.item.Title, c.item.Excerpt) {
			return "", 0, nil
		}
	}
	if first.product == "nsag" && first.role == "current" && first.item.ApplicableTo == "all" {
		if checked := tools.accessIntake(p, item.EvidenceIDs); checked != "" {
			return checked, 0, nil
		}
	}
	if p.Guide != "" && len(items) == 1 {
		// Markdown emitted by the field workflow need not already have a
		// bold opening. Apply presentation locally before semantic validation.
		item.Text = normalizeFieldOpening(completedFieldReply(tools.message, item.Text))
		if tools.fieldDirectEligible(p) {
			if body := tools.directFieldGuidance(p, item); body != "" {
				tools.citations("guidance", "accepted", time.Time{}, item.EvidenceIDs)
				return body, tools.replyLink(item.EvidenceIDs, item.Text), item.EvidenceIDs
			}
		}
	}
	body, reason := draft(item)
	if body != "" && !p.coversNetworkRows(item.Text) {
		body, reason = "", "proxy_screen_incomplete"
	}
	if len(items) == 1 && p.DiagnosticFocus != "" {
		if checked, handled := tools.diagnosticCheck(p, item, reason, "guidance"); handled {
			return checked, 0, nil
		}
	}
	// A model can cite the interface table yet leave out the mode-specific
	// roles or the chapter. Independently verify a complete plan from the
	// current original before asking for a rewrite with the same omissions.
	if checked, index := tools.deploymentCheck(item, reason); checked != "" {
		return checked, index, nil
	}
	// A display label after a menu lookup calls for one field, even if
	// the model's otherwise valid answer requests the full installation chain.
	if body == "" {
		tools.citations("guidance", reason, time.Time{}, item.EvidenceIDs)
		// When the model ignored the table, checking the rows against the
		// opened originals supplies the comparison without a second model
		// request. Direct images and ambiguous OCR still need review.
		if p.allowScreenCheck && !tools.called && !req.Repair && len(req.Images) == 0 &&
			(reason == "proxy_screen_incomplete" || reason == "unverified_claim" || reason == "format") && ctx.Err() == nil &&
			tools.service.current(ctx, tools.turn) == nil && tools.service.publicationCurrent(ctx) {
			if checked := tools.checkedNetworkRows(p); checked != "" {
				return checked, 0, nil
			}
		}
		if !req.Repair && (reason == "deployment_stage" || reason == "unverified_claim") {
			if checked := tools.resourceReview(item.EvidenceIDs); checked != "" {
				return checked, 0, nil
			}
		}
	}
	if body == "" || tools.simpleMenuDisplay() {
		if checked := tools.versionCheck(item.EvidenceIDs); checked != "" {
			return checked, 0, nil
		}
	}
	if checked := tools.menuFollowup(p, item.EvidenceIDs); checked != "" {
		return checked, 0, nil
	}
	if body := tools.menuDenialCheck(p, item.EvidenceIDs); body != "" {
		return body, 0, nil
	}
	if body != "" {
		tools.citations("guidance", "accepted", time.Time{}, item.EvidenceIDs)
		return body, tools.replyLink(item.EvidenceIDs, item.Text), item.EvidenceIDs
	}
	if body := tools.menuCheck(item.EvidenceIDs); body != "" {
		return body, 0, nil
	}
	if req.Repair {
		if p.Guide != "" && len(tools.reviewOriginals(ctx, p, item, reason)) != 0 {
			if reviewed := tools.reviewedFieldGuidance(item, reason); reviewed != "" {
				tools.activity("semantic_review", "accepted")
				return reviewed, tools.replyLink(item.EvidenceIDs, item.Text), item.EvidenceIDs
			}
		}
		return tools.checkedAfterRepair(p, item, reason), 0, nil
	}
	if (reason == "login_scope" || reason == "unverified_claim") && loginInput(cmp.Or(tools.message, tools.question)) != "" {
		if checked := tools.clientLoginCheck(p, item, reason); checked != "" {
			return checked, 0, nil
		}
	}
	switch reason {
	case "product_mismatch":
		p.RepairHint = "只回答引用原文所属的产品，不将其操作用于查询失败的产品。服务会另行提示查询失败。"
	case "policy_inference":
		p.RepairHint = "门户可见和客户端列表缺项不能确认发布开关状态、个人策略是否包含目标资源或客户端是否已接管。先说明核对哪个设置，再按策略有无该资源分别说明下一步。不写示例值，不建议直接重装。"
	case "resolver_inference":
		p.RepairHint = "按原文核对终端实际使用的网关 DNS 服务地址，区分网关对外提供服务的地址与它查询的上游列表。"
	case "menu_route":
		p.RepairHint = "菜单入口和开关设置页是两个页面。若要打开页面，写明具体页面名，保留协议、主机和端口，替换路径和查询参数。不要用“该路由”指代多个页面，也不要把通用的路由检查说成某一页必然执行的步骤。"
	case "menu_inference", "menu_change":
		if reason == "menu_inference" && !consoleContext.MatchString(tools.question) && !missingMenu.MatchString(strings.ReplaceAll(tools.question, " ", "")) {
			p.RepairHint = "只按文字和截图中能核实的现象逐个请求排查，区分页面跳转和请求响应。对照同一次请求在网关与上游的访问记录，不能单凭状态码推断拒绝来源或权限。"
			break
		}
		p.RepairHint = "按同一条原文保留角色、完整菜单路径和开关。沿用已反馈的状态，不从菜单缺失推断开关状态。只读核对当前菜单权限和实际显示，说明应回传的差异。不能单凭 403 或页面能打开就推断拦截原因或渲染故障。"
	case "build_inference":
		p.RepairHint = "选段含相邻版本反例或源码分支的交付限制。省略自动校验和报错预测，只写进场前要逐台核对的字段和停止条件。"
	case "management_access":
		p.RepairHint = "先说明访问范围与受控运维路径，不先承诺能发布。已有条件沿用，不要求公开管理面。VPN 连通后仍须独立验证管理员登录。区分登录页签名和握手选证书，不从 UKey 推断双向 TLS，不承诺 HTTPS 反代自动透传客户端证书，不限定唯一代理方案。"
	case "mode_mismatch":
		p.RepairHint = "只回答用户指定的热备模式。剔除通用接口表中属于自负载的职责。分别核对承载端和待命端的角色，不能把版本一致写成主备角色一致。逐项说明管理、业务和心跳接口的准备与验收。按原文用途区分浮动地址，不合并名称相近的字段。"
	case "port_inference":
		p.RepairHint = "只有端口表时不推断当前版本使用的组件。另有版本原文时据此说明标准部署的组件分界，省略无关的组件版本号。仅核对所问端口和管理入口，省略其他表行，独立核对现场监听进程。"
	case "listener_inference":
		p.RepairHint = "本机监听不证明端口对外开放，也不能判定服务健康。只解释版本、端口用途和只读核对方法，另核对管理请求结果。"
	case "command_inference":
		p.RepairHint = "找不到指定容器不足以判断安装状态。即使容器和监听正常也不能排除安装问题。打开页面或登录成功只验证本次请求，不能推断整个管理面或其他路由正常。请核对实际组件和受影响的请求。"
	case "unsupported_value":
		p.RepairHint = "删去无依据的具体数值、版本号和示例。保留用户已确认的条件和有依据的查法，不补猜参数。"
	case "restricted_markup":
		p.RepairHint = "去掉半角尖括号、方括号和命令占位符。用中文准确表达原文的版本边界，区分“早于”和“该版本及以前”、“晚于”和“从该版本起”。先核对现场版本与检查对象是否对应，不推测安装状态。"
	case "private_or_invalid":
		p.RepairHint = "不要复写链接、脱敏占位符、来源标记、人员提及或操作回执。涉及认证只说明需核实的管理权限，不给出或索取凭据。保留已核实的准备项、判据和只读核对方法。"
	case "target_mismatch":
		p.RepairHint = p.ProbeTarget
	case "probe_pair":
		p.RepairHint = "在正文分开写两条链路的核查方法，引用各自的原文。" + p.ProbeTarget
	case "probe_protocol":
		p.RepairHint = echoHint
	case "probe_neighbor":
		p.RepairHint = "按选路结果区分邻居对象，直连时核对目标本身，只有经路由转发时才核对下一跳。"
	case "probe_origin", "probe_basis":
		p.RepairHint = "引用本机网络或采集方法的依据。只有现场明确对比业务时再单独说明客户端流量。" + p.ProbeTarget
	case "probe_inference":
		p.RepairHint = "只陈述现场结果。探测差异不能证明路径不同或回程异常，单次探测也不能判断链路或心跳是否正常。" + p.ProbeTarget
		if tools.probeBrief && (tools.probe == peerLink || tools.probe == bothLinks) {
			p.RepairHint += "只记录双方的实际收发，不规定心跳协议行为或网段。"
		}
	case "probe_capture":
		p.RepairHint = "区分后端与网关。后端由服务器管理员核对收发，不能套用网关菜单。先采集再复现，采集范围内未见响应不能证明后端未发包。" + p.ProbeTarget
	case "response_body_inference":
		p.RepairHint = "只列可见的请求路径、状态码和响应头声明的类型。无法据此确定实际正文，请说明怎样查看正文并核对来源。"
	case "handshake_inference":
		p.RepairHint = "区分客户端提出的协议和实际协商结果。不要凭返回的证书认定客户端未发起某种握手。按原文说明浏览器默认行为、同一入口对照方法及保留现有配置的条件。"
	case "unsafe_operation", "probe_change":
		p.RepairHint = "只写本次现象需要的只读核对，保留运行状态，不列变更类动作。不要扩展到其他故障或版本。"
		if tools.probe == unspecified {
			p.RepairHint = "不新增试改。仅当用户确认单项临时改动已生效、故障未改善、其他业务正常、原值已记录且资料明确恢复方法时，说明如何在原范围恢复原值并复测。否则只做只读核对。"
			if riskyOperation.MatchString(tools.message) {
				p.RepairHint = "用户明确咨询对应操作时，若已选原文明确记载该操作，逐字保留完整操作句、作用对象、前提和限制，交代影响及复验。不要新增其他变更或把告警、历史文件和当前运行文件混为一谈。无对应原文则提供可核实的只读检查。"
			}
		}
	case "missing_argument":
		p.RepairHint = "命令缺少原文要求的参数。省略命令，说明应核对的实际参数、结果和判断依据，不猜参数值。"
	case "menu_order", "unsupported_block":
		p.RepairHint = "省略未经核对的代码块。所引原文有明确完整的菜单路径时，用一对中文引号逐字引用整条路径，角色和操作说明写在引号外。不得拼接、增删或重排层级。隐藏页和常规菜单分开说明，不从其他菜单推导页签归属。缺少完整依据时才省略路径，改用已核实的字段说明位置和下一步。"
		if reason == "unsupported_block" && tools.probe != unspecified {
			p.RepairHint = "省略未核实的探测命令。用文字说明逐台核对的字段、从哪里读取实际值、如何比较结果和下一步，不把参数名当作实参。"
		}
	case "unverified_claim":
		p.RepairHint = "若当前版本的正式原文直接说明产品能力，用中文引号逐字引用包含适用范围与条件的完整原文句，引用该段。不要把文档能力等同于现场结果，不推断跨产品兼容。其他内容保留有依据的入口、操作、核查及验收。部署前保留准备清单、实施顺序和验收方法。排障时区分报错和待确认的原因。"
		if wiringPlan.MatchString(tools.message) {
			p.RepairHint += "将原文中“可用于”等用途说明改写为进场前的核对项。按所选模式和原文列出两端接口、地址与创建前提，交代同步方向、接管验证和回退安排。缺依据的项目明确待确认。"
		}
	case "format":
		p.RepairHint = "用加粗的简短结论开头，正文精炼至3000字节以内。保留问题所需的关键数值、完整配置入口、步骤、适用条件和验证方法，优先删除重复背景与无关字段。"
	}
	if first.item.SourceType == "client" && (reason == "client_scope" || reason == "unsupported_block" || reason == "reserved" || reason == "unverified_claim") {
		p.RepairHint = "只回答用户指定的客户端，保留其产品身份。底层实现不能替换产品名称，不能推断发行方。网关版本不能推导客户端版本。根据原文解释术语，列出需要分别核对的字段。省略其他客户端名称。如确需提及，须逐字引用原文中同时包含两者和限定条件的完整句子。省略版本数值、兼容性结论、命令和反引号。正文不写来源和编号，编号只填入 evidence_ids。"
	}
	if tools.beforeStandbyJoin() {
		// The follow-up needs a scope check, not a second installation plan.
		if reason == "unverified_claim" {
			p.RepairHint = "仅按所选原文描述核对项，架构简称 HA，不作能力承诺。"
		}
		p.RepairHint += "集群尚未组建。先暂停组建，分别备份并保留现网。按全量同步原文列明与本次缺口相关的资源或配置类别，分开说明节点独立项和未核实的范围。请实施分别只读比对两端业务资源、绑定、策略和依赖，确认同步方向、回退条件及原业务复验办法。不要引用建成后的页面、配置对比结果或研发查库步骤。"
	}
	if tools.simpleMenuDisplay() {
		p.RepairHint += "本轮只解释右上角展示值的局限，给一个核实实际版本的最短查法。不重复确认登录身份，不要求补丁清单。"
	}
	if len(clientsIn(tools.question)) > 0 && strings.Contains(tools.question, "登录") {
		p.RepairHint += "有关认证方式的提问，说明本次要用哪种输入。在同一客户端已读原文有明确说明时，逐字保留含主要认证、二次认证的完整句和适用范围。标明对应客户端和新旧版范围，具体界面及起始版本按目标平台发布包核实。不推断具体发行版能力。缺少对应资料时，只问目标客户端的平台与版本。"
	}
	if absentClientProbe(tools.message) {
		p.RepairHint += "测试机没有安装客户端。只回答端口连通能证明什么，再给同一终端向同一目标发起真实业务请求的做法和判据。核对是否拿到预期的受保护内容。登录页或表单不能作为成功示例。拒绝、复位或超时不能证明是谁拦截。省略菜单、发包、容器和内核检查。"
	}
	if tools.commandOnlyFailure() {
		p.RepairHint += commandImpactHint
	} else if commandFailure.MatchString(tools.question) && commandImpact.MatchString(strings.TrimSpace(tools.message)) {
		p.RepairHint += "这是命令报错后的现场反馈。只回答新增结果，沿用本轮原文能验证的组件判断。成功只说明本次请求正常，不能推断其他路由。若只有命令报错，保留服务现状，只读核对对应组件和目标路由。若实际访问也失败，核对该次失败请求。不要复述端口表、命令或已知条件，不评价整体可用性。"
	} else if commandFailure.MatchString(tools.message) {
		p.RepairHint += commandReleaseHint
		if strings.Contains(tools.message, "端口") {
			p.RepairHint += "分别保留组件的版本分界与端口用途。仅列与提问相关且有原文依据的端口号和引用。只有组件依据时明确端口用途待核实，建议只读核对实际监听进程。"
		}
	}
	start := time.Now()
	ids := tools.withPairedListener(item.EvidenceIDs)
	if p.ScreenFocus != "" {
		p.RepairHint = p.ScreenFocus
		// The model may keep the browser observation but omit the
		// adjacent original for matching the upstream URI.
		if len(ids) == 1 && slices.ContainsFunc(p.Manual, func(m manualSection) bool { return m.ID == ids[0] }) {
			ids = nil
			for _, m := range p.Manual {
				ids = append(ids, m.ID)
			}
		}
	}
	if reason == "probe_pair" && len(ids) == 1 && slices.Contains(tools.probePair[:], ids[0]) {
		// Give the rewrite both originals. The returned citations must
		// still pass the same checks as the first draft.
		ids = tools.probePair[:]
	}
	if basis := tools.missingProbeBasis(ids); basis != "" && len(ids) < maxRepairPassages {
		ids = append(slices.Clip(ids), basis)
	}
	// Ordinary field guidance from a published product workflow receives a
	// source-grounded semantic review when a lexical rule rejects its draft.
	// The repair request remains tool-free and may only cite opened originals.
	reviewIDs := tools.reviewOriginals(ctx, p, item, reason)
	if len(reviewIDs) > 0 {
		ids = reviewIDs
		p.ReviewDraft = item.Text
		if reason == "format" {
			p.RepairHint = "直接给结论并保留完整关键步骤、命令、适用条件和验证方法。复杂现场问题正文可至3500字节，优先删除重复背景。"
		}
	}
	res, failure := tools.repairPublished(ctx, p, req, ids)
	if failure != "" {
		if failure != "skipped" {
			tools.activity("guidance", "repair_failed")
			tools.service.observe(tools.turn, start, Diagnostic{Stage: "repair", Outcome: failure})
		}
		// The isolated rewrite has its own deadline. Do not reuse a canceled
		// turn or broaden an invalid set of citations.
		if failure == "timeout" && tools.selectedProbeOriginal(item.EvidenceIDs) &&
			ctx.Err() == nil && tools.service.current(ctx, tools.turn) == nil && tools.service.publicationCurrent(ctx) {
			return tools.checkedGatewayComparison(p), 0, nil
		}
		return "", 0, nil
	}
	item = res.AnswerItems[0]
	if tools.fieldDirectEligible(p) {
		item.EvidenceIDs = tools.withFieldParents(item.EvidenceIDs)
	}
	if !tools.materialsAnchored(item.EvidenceIDs) {
		return "", 0, nil
	}
	if checked := tools.menuFollowup(p, item.EvidenceIDs); checked != "" {
		return checked, 0, nil
	}
	body, reason = draft(item)
	if body == "" && p.ReviewDraft != "" {
		if reviewed := tools.reviewedFieldGuidance(item, reason); reviewed != "" {
			body, reason = reviewed, "accepted"
			tools.activity("semantic_review", "accepted")
		}
	}
	if body != "" && !p.coversNetworkRows(item.Text) {
		body, reason = "", "proxy_screen_incomplete"
	}
	if len(items) == 1 && p.DiagnosticFocus != "" {
		if checked, handled := tools.diagnosticCheck(p, item, reason, "repair"); handled {
			return checked, 0, nil
		}
	}
	if body != "" {
		reason = "accepted"
	}
	tools.citations("repair", reason, start, item.EvidenceIDs)
	if body == "" {
		return tools.checkedAfterRepair(p, item, reason), 0, nil
	}
	return body, tools.replyLink(item.EvidenceIDs, item.Text), item.EvidenceIDs
}

const peerPlanHint = "主备网卡、路由独立配置，分别对照各自的网络规划。地址、网段或下一跳不同本身不说明故障，不以对端为配置模板。网关核对选路，后端核对是否收到该源地址的请求及是否发出响应。不能把路由说成被丢弃的报文。只写只读核查与判断依据，不列调整动作。"

func (tools *turnTools) selectedProbeOriginal(ids []string) bool {
	if tools.probeNetwork == "" {
		return false
	}
	for _, id := range ids {
		if original, _ := tools.openedOriginal(id); original == tools.probeNetwork {
			if id != original {
				tools.activity("probe_source", "opened_overlap")
			}
			return true
		}
	}
	return false
}

func (tools *turnTools) checkedProbeReport(ctx context.Context, p modelInput, inputs string, next conversation) string {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if tools.called || tools.skipRecovery(p) || sourceRequest.MatchString(inputs) || ticketMention.MatchString(inputs) ||
		strings.Contains(inputs, "工单") || !p.onlyProduct("nsag", inputs) || !comparableGatewayProbe(next.Original) ||
		tools.service.current(ctx, tools.turn) != nil || !tools.service.publicationCurrent(ctx) {
		return ""
	}
	if p.Previous != nil {
		return next.packetFollowup()
	}
	return tools.checkedGatewayComparison(p)
}

// Only the host's initial, version-checked original can support this
// explanation. Discard the rejected text and do not expand the citation set.
func (tools *turnTools) checkedGatewayComparison(p modelInput) string {
	id := tools.probeNetwork
	if id == "" || tools.probe != applicationEndpoint || p.Previous != nil || len(tools.answers) > 0 ||
		len(p.Manual) != 1 || p.Manual[0].ID != id || tools.preloadQuery != networkKeywords ||
		!gatewayEcho(tools.question) || tools.skipRecovery(p) || tools.otherCall || tools.clientLookup ||
		len(p.Images)+len(tools.sources)+len(tools.issueNotices)+len(tools.history)+len(tools.facts) != 0 {
		return ""
	}
	o, ok := probeDevice(tools.site)
	c := tools.evidence[id]
	if !ok || !c.original || c.role != "current" || c.object != o.ObjectRef || !approvedNSAGDocument(c.product, &c.item) ||
		c.item.ApplicableTo != o.Version || !independentNetworkRow(c.item.Excerpt, o.Version) {
		return ""
	}
	if !observeProbe(tools.question).initial() {
		return ""
	}
	check := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{id},
		Text: "**主备机的网卡、IP 和路由各自独立配置。先核对各自的网络规划，不要照搬另一台的设置。** 两端取值不同还不能说明故障原因。\n\n" +
			"1. 保留当前配置和运行状态。两台网关在同一时段对同一后端 IP 做相同检测，按主备角色回传时间和完整结果，包括报错或丢包。\n" +
			"2. 逐台核对命中路由、出接口、实际源 IP 和下一跳。直连查目标 IP 的邻居解析，经路由查下一跳的邻居解析。先标出与各自规划不符的项。\n" +
			"3. 若选路符合规划，核实故障端出口是否发出请求、后端是否收到请求和是否发出响应，再对照故障端入口。按时间、地址、ICMP 标识和序号匹配同一次探测。请只回传脱敏结果。"}
	body, _ := tools.publishedGuidance(check)
	if body != "" {
		tools.citations("probe_check", "accepted", time.Time{}, check.EvidenceIDs)
	}
	return body
}

func (tools *turnTools) checkedAfterRepair(p modelInput, item codex.AnswerItem, reason string) string {
	if tools.selectedProbeOriginal(item.EvidenceIDs) {
		if body := tools.checkedGatewayComparison(p); body != "" {
			return body
		}
	}
	// A failed revision can omit the display-label procedure even when
	// this turn returned it. Use only one unambiguous, same-object grant
	// for the host's version question. Never extend a model's citations.
	if tools.simpleMenuDisplay() && p.Previous != nil && !tools.skipRecovery(p) && len(item.EvidenceIDs) != 0 {
		first := tools.evidence[item.EvidenceIDs[0]]
		method := ""
		for id, c := range tools.evidence {
			if c.role != "current" || c.object != first.object || !approvedNSAGDocument(c.product, &c.item) ||
				c.item.ApplicableTo != "all" || !displayVersionMethod(inlineText(c.item.Excerpt)) {
				continue
			}
			if method != "" {
				method = ""
				break
			}
			method = id
		}
		if method != "" {
			if body := tools.versionCheck([]string{method}); body != "" {
				return body
			}
		}
	}
	if body := tools.menuDenialCheck(p, item.EvidenceIDs); body != "" {
		return body
	}
	if reason == "deployment_stage" || reason == "unverified_claim" {
		if checked := tools.resourceReview(item.EvidenceIDs); checked != "" {
			return checked
		}
	}
	if reason == "login_scope" || reason == "unverified_claim" {
		if checked := tools.clientLoginCheck(p, item, reason); checked != "" {
			return checked
		}
	}
	return tools.checkedAccessAfterRepair(p, item, reason)
}

const menuBaseCheck = "请在这台设备的升级历史里找到最近一次成功的产品升级记录，只回传「升级后的版本」。"

func (tools *turnTools) simpleMenuDisplay() bool {
	return tools.displayProduct == "nsag" && missingMenu.MatchString(strings.ReplaceAll(tools.question, " ", ""))
}

func displayVersionMethod(passage string) bool {
	return strings.Contains(passage, "右上角") && strings.Contains(passage, "展示值可修改，不是版本证据") &&
		strings.Contains(passage, "升级历史") && strings.Contains(passage, "成功记录") && strings.Contains(passage, "升级后的版本")
}

// A screen label is not an installed release. Menu location does not
// require patch history.
func (tools *turnTools) versionCheck(ids []string) string {
	if tools.displayProduct == "" || tools.menuProduct() != tools.displayProduct || !displayReply.MatchString(strings.TrimSpace(tools.message)) {
		return ""
	}
	for _, id := range ids {
		e := tools.evidence[id].item
		if !e.Readable || e.ApplicableTo != "all" {
			continue
		}
		passage := inlineText(e.Excerpt)
		if !displayVersionMethod(passage) {
			continue
		}
		request := menuBaseCheck
		if !tools.simpleMenuDisplay() {
			if !strings.Contains(passage, "升级包完整名称") {
				continue
			}
			request = "请在这台设备的升级历史里找到最近一次成功记录，回传「升级后的版本」和升级包完整名称，先用来核对菜单所属的版本范围。"
		}
		check := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{id},
			Text: "**右上角是展示值，单凭它不能确认完整安装版本。**\n\n" + request}
		if body, _ := tools.publishedGuidance(check); body != "" {
			tools.citations("version_check", "accepted", time.Time{}, check.EvidenceIDs)
			return body
		}
	}
	return ""
}

// The caller holds tools.mu. The correction receives only reviewed excerpts
// from this turn, never the rejected draft, SDK session or a live tool server.
// A draft may cite more passages than the repair prompt can hold. Retain
// the strongest already-cited originals, in the draft's original order.
func (tools *turnTools) boundedRepairIDs(ids []string) []string {
	var unique []string
	for _, id := range ids {
		if !slices.Contains(unique, id) {
			unique = append(unique, id)
		}
	}
	if len(unique) <= maxRepairPassages {
		return unique
	}
	var selected []string
	for _, prefer := range []func(citation) bool{
		func(c citation) bool { return c.original && c.openedHit },
		func(c citation) bool { return c.original },
		func(c citation) bool { return true },
	} {
		for _, id := range unique {
			if len(selected) < maxRepairPassages && prefer(tools.evidence[id]) && !slices.Contains(selected, id) {
				selected = append(selected, id)
			}
		}
	}
	return slices.DeleteFunc(unique, func(id string) bool { return !slices.Contains(selected, id) })
}

func (tools *turnTools) repairPublished(ctx context.Context, p modelInput, req codex.Input, ids []string) (codex.Result, string) {
	if req.Repair || len(ids) == 0 || ctx.Err() != nil {
		return codex.Result{}, "skipped"
	}
	budget := 30 * time.Second
	if p.ReviewDraft != "" {
		budget = 45 * time.Second
	}
	canRetry := false
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining < 20*time.Second {
			return codex.Result{}, "skipped"
		}
		budget = min(budget, remaining-5*time.Second)
		canRetry = remaining >= 2*budget+5*time.Second && len(req.Images) == 0
	}
	if tools.service.current(ctx, tools.turn) != nil || !tools.service.publicationCurrent(ctx) {
		return codex.Result{}, "skipped"
	}
	ids = tools.boundedRepairIDs(ids)
	// Only this isolated correction sees positional labels. Never accept
	// them on the MCP path, or infer a passage from a misspelled ID.
	if p.DiagnosticFocus != "" && (len(p.Manual) == 0 || !slices.Contains(ids, p.Manual[0].ID)) {
		p.DiagnosticFocus = ""
	}
	var probePages []manualSection
	if p.ProbeBrief {
		p.ProbeBrief = len(p.Manual) == len(ids)
		for i, id := range ids {
			if !p.ProbeBrief || id != p.Manual[i].ID {
				p.ProbeBrief = false
				break
			}
		}
		if p.ProbeBrief {
			probePages = p.Manual
		}
	}
	p.Manual = nil
	labels := make([]string, 0, maxRepairPassages)
	byLabel := make(map[string]string, maxRepairPassages)
	var listenerLabel string
	seen := make(map[string]bool, maxRepairPassages)
	for _, id := range ids {
		if seen[id] {
			continue
		}
		if len(labels) == maxRepairPassages {
			return codex.Result{}, "skipped"
		}
		seen[id] = true
		label := "ev_" + strconv.Itoa(len(labels)+1)
		labels = append(labels, label)
		byLabel[label] = id
		if id == tools.probeNetwork {
			p.RepairHint += "请按 " + label + " 中当前版本的主备机网卡与路由说明，解释为何要各自独立核对，并引用该段。仅凭客户端转发资料不能指导本机探测。" + peerPlanHint
		}
		if id == tools.listenerPair[1] {
			listenerLabel = label
		}
		c := tools.evidence[id]
		// Match the MCP excerpt without replacing the retained link marker.
		passage := c.item.Excerpt
		if len(probePages) > 0 {
			passage = probePages[len(labels)-1].Text
		} else if approvedNSAGDocument(c.product, &c.item) {
			passage = publishedGitExcerpt(passage)
		}
		p.Manual = append(p.Manual, manualSection{ID: label, Title: c.item.Title, Text: passage})
	}
	if tools.evidence[ids[0]].product == "nsag" {
		p.RepairHint += accessRepairHint(tools.question+"\n"+strings.Join(tools.answers, "\n"), p.Manual)
		if port := tools.recoveryPort(tools.evidence[ids[0]]); port != "" {
			for _, label := range labels {
				if hasPortRow(tools.evidence[byLabel[label]].item, port) {
					p.RepairHint += "按 " + label + " 中的端口 " + port + " 表行说明作用和所属组件，与命令的版本分界分别引用。"
					if listenerLabel != "" && byLabel[label] == tools.listenerPair[0] {
						p.RepairHint += "另列 " + listenerLabel + " 中的管理 Web/API HTTPS 入口，分别写明两个端口的号码与用途并各引其原文。用户未问及数据面时省略相邻的数据面端口。" +
							"若原文明确表中组件分属不同版本，说明这是跨版本汇总，优先核对当前版本标准部署对应组件的监听和目标路由。仅凭端口表无法确定现场组件，不能推断多个组件同时运行。"
					} else {
						p.RepairHint += "另有管理页面入口依据时区分两者。"
					}
					p.RepairHint += "只读核对实际监听，不能凭文档认定现场已开放。"
					break
				}
			}
		}
	}
	p.RepairHint += "本次引用只从 " + strings.Join(labels, "、") + " 中按原顺序选择实际引用的段落。"
	p.Guide, p.Skills, p.GuideDocuments, p.GuideReferences, p.IssueLookup = "", nil, nil, nil, false
	prompt, err := json.Marshal(p)
	if err != nil {
		return codex.Result{}, "skipped"
	}
	req.Prompt, req.ThreadID, req.MCP, req.Repair = string(prompt), "", nil, true
	tools.citations("repair_passages", "selected", time.Time{}, ids)
	var res codex.Result
	for attempt := 0; ; attempt++ {
		retry, cancel := context.WithTimeout(ctx, budget)
		start := time.Now()
		res, err = tools.service.runModel(retry, req)
		tools.service.observeModel(tools.turn, "repair_runtime", start, res.Usage, err)
		// Some SDK errors mask the child context's deadline. Check before
		// canceling. Each attempt is a new, tool-free SDK session.
		timedOut := err != nil && (errors.Is(err, context.DeadlineExceeded) || retry.Err() == context.DeadlineExceeded)
		canceled := err != nil && (errors.Is(err, context.Canceled) || retry.Err() == context.Canceled)
		cancel()
		if !timedOut {
			if canceled {
				return codex.Result{}, "canceled"
			}
			break
		}
		// A normal repair may still have substantial time left after a
		// stalled response. Retry once with identical reviewed evidence,
		// leaving five seconds for validation and respecting the deadline.
		deadline, ok := ctx.Deadline()
		if !canRetry || attempt != 0 || !ok || ctx.Err() != nil || time.Until(deadline) < 35*time.Second ||
			tools.service.current(ctx, tools.turn) != nil || !tools.service.publicationCurrent(ctx) {
			return codex.Result{}, "timeout"
		}
		budget = min(30*time.Second, time.Until(deadline)-5*time.Second)
		tools.activity("repair_retry", "timeout")
	}
	if err != nil && !errors.Is(err, codex.ErrResult) {
		return codex.Result{}, "runtime_error"
	}
	if err == nil {
		err = res.Validate()
	}
	if reason := codex.ResultFailureReason(err); reason != "" {
		tools.activity("repair_result", reason)
		return codex.Result{}, "invalid_result"
	}
	if len(res.AnswerItems) != 1 || len(res.Escalations) != 0 ||
		len(res.Images) != 0 || res.AnswerItems[0].Kind != "guidance" {
		tools.activity("repair_result", "unexpected_shape")
		return codex.Result{}, "invalid_result"
	}
	selected := res.AnswerItems[0].EvidenceIDs
	if reason := repairCitationError(selected, labels); reason != "" {
		tools.activity("repair_citations", reason)
		if reason == "outside_selection" {
			for _, id := range selected {
				if !slices.Contains(labels, id) {
					tools.activity("repair_id_form", repairIDForm(id))
					break
				}
			}
		}
		return codex.Result{}, "invalid_citations"
	}
	for i, label := range selected {
		selected[i] = byLabel[label]
	}
	return res, ""
}

// Record the rule only. A URL, identifier, or excerpt from the draft must
// not enter diagnostics even when the same validation fails on repair.
func privacyCategory(s string) string {
	switch {
	case strings.Contains(s, types.RedactedMemoryPlaceholder):
		return "placeholder"
	case privacy.HasPrivateAddress(s):
		return "address"
	case privacy.Text(s) != s:
		if strings.Contains(s, "://") {
			return "url"
		}
		return "redaction"
	case strings.ContainsAny(s, "〔〕"):
		return "citation"
	case fabricatedReceipt.MatchString(s) || unsupportedNotice.MatchString(s):
		return "receipt"
	}
	return ""
}

var switchAction = regexp.MustCompile(`(?:切换|倒换)主备|(?:执行|进行|触发|手动|发起|先|建议|请|做)主备(?:切换|倒换)|主备切换后(?:再)?(?:复测|重试)`)

// A failover can disrupt traffic. Preserve the entire cited instruction,
// including any prerequisites. A title or a warning is insufficient.
func (tools *turnTools) verifiedSwitchover(answer string, ids []string) bool {
	var sources []string
	for _, span := range tools.operationSources(ids) {
		sources = append(sources, operationSentences(span)...)
	}
	for _, sentence := range operationSentences(retrieval.OriginalSpan{Text: answer, End: len(answer)}) {
		step := manualSentence(sentence)
		if switchAction.MatchString(withoutChangeWarnings(step)) && !slices.ContainsFunc(sources, func(line string) bool {
			return manualSentence(line) == step
		}) {
			return false
		}
	}
	return true
}

// A generic overlap like “收到请求” with a VPN forwarding document cannot
// support a comparison of local routes. Only require the network row when
// it was actually returned, and only offer that same grant for repair.
func (tools *turnTools) missingProbeBasis(ids []string) string {
	basis, ok := tools.evidence[tools.probeNetwork]
	if !ok || tools.probeNetwork == "" || len(ids) == 0 || !approvedNSAGDocument(basis.product, &basis.item) {
		return ""
	}
	for _, id := range ids {
		c := tools.evidence[id]
		if c.product != basis.product || c.role != basis.role || c.object != basis.object || c.item.ApplicableTo != basis.item.ApplicableTo {
			return ""
		}
		if id == tools.probeNetwork || c.passageID == basis.passageID && strings.Contains(c.item.Excerpt, "独立配置") {
			return ""
		}
	}
	return tools.probeNetwork
}

var clientTraffic = regexp.MustCompile(`(?i)VPN|客户端|用户访问`)
var resolverVerdict = regexp.MustCompile(`(?i)(?:需|必须|应该|应当|请|^|[。；，,\n])\s*绑定上游\s*DNS|(?:仅在|只在|必须使用|只能使用)[^，,。；;\n]{0,15}专用\s*/32`)
var resolverCause = regexp.MustCompile(`(?:^|[，,。；;：:\n])\s*(?:说明|表明|证明|可以确定|意味着)(?:终端策略|客户端|DNS 策略)(?:没有|未|没)(?:生效|应用|收到|下发)`)

// A forwarding example may explain a comparison the operator reported.
// It cannot be the only basis for a gateway-originated packet check.
func (tools *turnTools) unrelatedForwarding(ids []string, inputs, prose string) bool {
	if tools.probe != applicationEndpoint || !gatewayEcho(inputs) {
		return false
	}
	clients := 0
	for _, id := range ids {
		c := tools.evidence[id]
		if c.product == "nsag" && clientTraffic.MatchString(c.item.Title) &&
			strings.Contains(strings.ToUpper(c.item.Title), "SNAT") && !echoProbe.MatchString(c.item.Excerpt) {
			clients++
		}
	}
	return clients > 0 && (clients == len(ids) || !clientTraffic.MatchString(inputs) || !clientTraffic.MatchString(prose))
}

// Naming both faults in a headline is not a check of either link.
func (tools *turnTools) coversProbePair(ids []string, text string) bool {
	peer, network := tools.probePair[0], tools.probePair[1]
	if tools.probe != bothLinks || peer == "" || network == "" {
		return true
	}
	steps := strings.TrimPrefix(text, guidanceOpening.FindString(text))
	return slices.Contains(ids, peer) && slices.Contains(ids, network) &&
		clusterLink.MatchString(steps) && backendEndpoint.MatchString(steps)
}

func (tools *turnTools) publishedGuidance(item codex.AnswerItem) (string, string) {
	if !tools.qualifiedReference(item) {
		return "", "unverified_claim"
	}
	text := strings.TrimSpace(strings.ReplaceAll(item.Text, "\r\n", "\n"))
	if !tools.coversProbePair(item.EvidenceIDs, text) {
		return "", "probe_pair"
	}
	// Some manuals use an ASCII arrow. Normalize quoted paths only, then
	// apply the same source ordering check to both spellings.
	if strings.Contains(text, "->") {
		text = quotedMenu.ReplaceAllStringFunc(text, func(s string) string { return strings.ReplaceAll(s, "->", "→") })
	}
	maxBytes := 3000
	if tools.fieldWorkflow {
		maxBytes = maxFieldGuidanceBytes
	}
	if len(text) > maxBytes || !guidanceOpening.MatchString(text) {
		return "", "format"
	}
	plain := inlineText(text)
	for _, s := range []string{text, plain} {
		if tools.fieldWorkflow {
			s = tools.fieldValidationText(s)
		}
		if category := privacyCategory(tools.citedPrivacyText(s, item.EvidenceIDs)); category != "" {
			if tools.service != nil {
				tools.activity("privacy_check", category)
			}
			return "", "private_or_invalid"
		}
		// Rewriting version operators in a draft could silently change
		// a command or redirection. Rephrase from the original passages.
		if category := markupCategory(s); category != "" {
			if tools.service != nil {
				tools.activity("markup_check", category)
			}
			return "", "restricted_markup"
		}
	}
	reserved := reservedGuidance
	validation := plain
	if tools.fieldWorkflow {
		reserved = fieldReservedMarkup
		validation = tools.fieldValidationText(plain)
	}
	for _, line := range strings.Split(validation, "\n") {
		if reserved.MatchString(manualSentence(line)) {
			return "", "reserved"
		}
	}
	inputs := tools.question + "\n" + strings.Join(tools.answers, "\n")
	if tools.fieldWorkflow {
		inputs += "\n" + tools.message + "\n" + strings.Join(tools.fieldReports, "\n")
	}
	if hasDiagnosticTerms(inputs, "L3VPN", "网关 DNS") && !dnsTopology.MatchString(inputs) &&
		(resolverVerdict.MatchString(plain) || hasDiagnosticTerms(inputs, "指定", "默认", "失败") && resolverCause.MatchString(plain)) {
		return "", "resolver_inference"
	}
	if tools.beforeStandbyJoin() && (prematureComparison(plain) ||
		resourceGap.MatchString(tools.message) && (!stopJoin.MatchString(plain) || assumedOverwrite.MatchString(plain))) {
		return "", "deployment_stage"
	}
	if tools.probeBrief && (tools.probe == peerLink || tools.probe == bothLinks) && heartbeatRequirement.MatchString(plain) {
		return "", "probe_inference"
	}
	if reason := tools.probe.rejection(plain, inputs); reason != "" {
		return "", reason
	}
	if bodyFromHeaders.MatchString(plain) {
		return "", "response_body_inference"
	}
	if offerFromCert.MatchString(plain) || (len(item.EvidenceIDs) > 0 &&
		tools.evidence[item.EvidenceIDs[0]].product == "nsag" && unsupportedBrowserHandshake(inputs, plain)) {
		return "", "handshake_inference"
	}
	if strings.Contains(inputs, "自负载") && loadStatusVerdict.MatchString(plain) {
		return "", "reachability_inference"
	}
	// Visibility alone cannot establish a server setting or prove receipt.
	// Keep conditional troubleshooting branches and attributed reports.
	if missingClientResource.MatchString(inputs) && strings.Contains(inputs, "反向代理") &&
		(policyVerdict.MatchString(plain) || switchVerdict.MatchString(plain)) {
		return "", "policy_inference"
	}
	if absentClientProbe(tools.message) {
		if probeVerdict.MatchString(plain) || loginAsBusiness.MatchString(plain) {
			return "", "reachability_inference"
		}
		for _, part := range probeClause.FindAllString(plain, -1) {
			if clientInvestigation.MatchString(part) && !notRequired.MatchString(part) {
				return "", "absent_client"
			}
		}
	}
	// Match exact titles before stripping diagnostic terms from the text.
	claims := diagnosticContent(claimContent(tools.maskCitedLabels(tools.maskPublishedClaims(plain, item.EvidenceIDs), item.EvidenceIDs)))
	claims = fieldCheck.ReplaceAllString(claims, "")
	if tools.probe != unspecified {
		// A request to check availability is not a product verdict. Keep
		// any separate version or capability assertion in the same reply.
		claims = probeCheck.ReplaceAllString(claims, "")
	}
	if match := reviewedClaimMatch("", claims); match != "" || releaseClaim.MatchString(claims) {
		if tools.service != nil {
			tools.activity("claim_check", claimCategory(match, claims))
		}
		return "", "unverified_claim"
	}

	first := tools.evidence[item.EvidenceIDs[0]]
	// A matching excerpt from the healthy product does not support
	// assigning those instructions to a failed product, even by alias.
	if failed := tools.failedProducts(); len(failed) > 0 {
		for _, mention := range catalog.Observe(tools.service.cfg.Products, plain, tools.turn.ID, 0) {
			if mention.ProductID != first.product && slices.Contains(failed, mention.ProductID) {
				return "", "product_mismatch"
			}
		}
	}
	if !tools.loginScope(plain, item.EvidenceIDs) {
		return "", "login_scope"
	}
	if !tools.clientAnswerScope(plain, item.EvidenceIDs) {
		return "", "client_scope"
	}
	if first.product == "nsag" && tools.menuLocationOnly() && proposesMenuChange(plain) {
		return "", "menu_change"
	}
	// A clarification may supply only the version or time of the earlier 403.
	if first.product == "nsag" && unsupportedDenialCause(inputs+"\n"+tools.message, plain) {
		return "", "menu_inference"
	}
	if first.product == "nsag" && missingMenu.MatchString(strings.ReplaceAll(tools.question, " ", "")) {
		for _, route := range oemRoute.FindAllString(plain, -1) {
			if route != customFunctionsRoute || tools.menuTab(item.EvidenceIDs) == "" {
				return "", "menu_route"
			}
		}
		if unverifiedMenuCause(plain) {
			return "", "menu_inference"
		}
		if ambiguousMenuRoute(plain) {
			return "", "menu_route"
		}
	}
	if first.product == "nsag" {
		if category := managementRejection(inputs, plain); category != "" {
			if tools.service != nil {
				tools.activity("management_check", category)
			}
			return "", "management_access"
		}
	}
	if first.product == "nsag" && strings.Contains(tools.question, "热备") &&
		!strings.Contains(tools.question, "自负载") && (standbyLVS.MatchString(plain) ||
		(wiringPlan.MatchString(tools.question) || strings.Contains(tools.question, "首次组建")) &&
			(identicalRoles.MatchString(plain) || clusterAsHeartbeat.MatchString(plain))) {
		return "", "mode_mismatch"
	}
	var titles, passages []string
	prose := quotedTitle.ReplaceAllString(plain, " ")
	seen := map[string]bool{}
	for _, id := range item.EvidenceIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		c := tools.evidence[id]
		if !mentionsExcerpt(prose, c.item.Excerpt) {
			return "", "passage_not_used"
		}
		if !slices.Contains(titles, c.item.Title) {
			titles = append(titles, c.item.Title)
		}
		passages = append(passages, c.item.Excerpt)
	}
	markdown := strings.Join(passages, "\n")
	if tools.missingProbeBasis(item.EvidenceIDs) != "" || tools.unrelatedForwarding(item.EvidenceIDs, inputs, prose) {
		return "", "probe_basis"
	}
	if missingCommandArgument(text, markdown) {
		return "", "missing_argument"
	}
	reviewed := inlineText(markdown)
	// Generic overlap such as “远程运维” is insufficient to recommend a
	// specific management tunnel. Require it in the cited texts themselves.
	if first.product == "nsag" && managementAccess.MatchString(inputs) && remoteMaintenance.MatchString(inputs) &&
		strings.Contains(strings.ToUpper(plain), "L3VPN") && !strings.Contains(strings.ToUpper(reviewed), "L3VPN") {
		return "", "passage_not_used"
	}
	if first.product == "nsag" && deploymentMode(tools.question) != "" && buildCaveat.MatchString(reviewed) && predictsBuildBehavior(plain) {
		return "", "build_inference"
	}
	commandError := commandFailure.MatchString(inputs)
	if commandError && (routeVerdict.MatchString(plain) || strings.Contains(inputs, "容器") && installVerdict.MatchString(plain)) {
		return "", "command_inference"
	}
	if commandError && tools.failedContainer() != "" && tools.unsupportedVersionOwner(plain, item.EvidenceIDs, tools.site[0].Version) {
		return "", "command_inference"
	}
	if tools.commandOnlyFailure() {
		if allRoutesHealthy.MatchString(plain) {
			return "", "command_inference"
		}
		if !scopedSuccess.MatchString(plain) || strings.Contains(tools.question, "路由") && !routeCheck.MatchString(plain) {
			return "", "command_scope"
		}
	}
	// A version boundary for a component does not rule out a shared port.
	// Require a cited exclusion even if the number was in the question.
	if commandError && strings.Contains(inputs, "端口") {
		// A dotted version ending in two digits is not a port.
		portText := concreteValue.ReplaceAllString(plain, "…")
		if local := tools.listenerPair[0]; local != "" {
			if tools.unsupportedListenerDetail(plain, item.EvidenceIDs) {
				return "", "port_inference"
			}
			if port := tools.recoveryPort(first); port != "" && slices.Contains(standaloneNumber.FindAllString(portText, -1), port) &&
				(!slices.Contains(item.EvidenceIDs, local) || sharedListenerInference(portText, port, tools.evidence[local].item.Excerpt)) {
				return "", "port_inference"
			}
		}
		if listenerInference(portText, reviewed) {
			return "", "listener_inference"
		}
		for _, exclusion := range portExclusion.FindAllString(uncertainPort.ReplaceAllString(portText, ""), -1) {
			if !strings.Contains(reviewed, exclusion) {
				return "", "port_inference"
			}
		}
	}
	if !checkedBlocks(text, inputs, reviewed) || (tools.probe != unspecified || first.item.SourceType == "client") && !verifiedProbeCommands(text, markdown) {
		return "", "unsupported_block"
	}
	values := concreteValue.FindAllString(inputs+"\n"+reviewed, -1)
	for _, literal := range concreteValue.FindAllString(plain, -1) {
		if !slices.Contains(values, literal) {
			return "", "unsupported_value"
		}
	}
	// An answer may explain a menu path, but cannot add or reorder levels.
	if strings.Contains(plain, "→") {
		menus := menuSpacing.Replace(reviewed)
		normalized := menuSpacing.Replace(plain)
		if !verifiedMenuChildren(normalized, menus) {
			return "", "menu_order"
		}
		opening, _, _ := strings.Cut(normalized, "\n")
		for i, part := range strings.FieldsFunc(normalized, func(r rune) bool {
			return strings.ContainsRune("“”「」。，、：；！？\n", r)
		}) {
			if strings.Contains(part, "→") && !strings.Contains(menus, part) {
				// An unquoted opening can include the role and introductory
				// words. Only admit the complete affirmative line as written.
				if i == 0 && part == strings.TrimSuffix(opening, "。") && verifiedMenuSentence(part, passages) {
					continue
				}
				return "", "menu_order"
			}
		}
	}
	actions := withoutChangeWarnings(plain)
	// A denial of what a test proves is not advice to bypass authentication.
	actions = unsupportedBypass.ReplaceAllString(actions, "")
	if removeProtection.MatchString(actions) {
		if tools.service != nil {
			tools.activity("operation_check", "destructive")
		}
		return "", "unsafe_operation"
	}
	if switchAction.MatchString(actions) && (tools.probe != unspecified || !tools.verifiedSwitchover(plain, item.EvidenceIDs)) {
		if tools.service != nil {
			tools.activity("operation_check", "service_state")
		}
		return "", "unsafe_operation"
	}
	if op := tools.unsupportedOperation(actions, item.EvidenceIDs); op != "" {
		if tools.service != nil {
			tools.activity("operation_check", operationCategory(op))
		}
		return "", "unsafe_operation"
	}
	text = tools.probe.afterChange(inputs, text)
	text = tools.includeAccessReturnCheck(text, item.EvidenceIDs)
	if first.product == "nsag" && first.role == "current" && first.item.ApplicableTo == "all" {
		text = tools.requestAccessFacts(text, inputs, reviewed)
	}
	return text + "〔" + first.product + " · " + strings.Join(titles, "、") + "〕", ""
}

// A standard implementation or historical record is scoped by the actual
// observed device already checked above. It can complement all-version docs.
func composableScope(a, b retrieval.Evidence) bool {
	if a.ApplicableTo == b.ApplicableTo {
		return true
	}
	supplement := func(e retrieval.Evidence) bool {
		return e.ReviewStatus == "source_verified" || e.ReviewStatus == "history_verified"
	}
	applicable := func(implementation, document retrieval.Evidence) bool {
		if !supplement(implementation) {
			return false
		}
		if document.ApplicableTo == "all" {
			return true
		}
		// Exact release source can supplement a published series document
		// that explicitly covers the release. Two different release pins
		// or unrelated product series still cannot be combined.
		prefix, series := strings.CutSuffix(document.ApplicableTo, ".x")
		return implementation.ReviewStatus == "source_verified" && series && strings.HasPrefix(implementation.ApplicableTo, prefix+".")
	}
	return applicable(a, b) || applicable(b, a)
}
