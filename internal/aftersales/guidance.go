package aftersales

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/Tencent/WeKnora/internal/types"
)

var (
	guidanceOpening  = regexp.MustCompile(`^\*\*[^*\n]+\*\*`)
	reservedGuidance = regexp.MustCompile(`(?i)来源[：:]|^(?:来源|参考资料|源码定位|关联记录|转研进度|需要研发协助)|://|www\.|SOURCES:|＠`)
	concreteValue    = regexp.MustCompile(`(?i)\b(?:[a-z0-9_-]+\.)+[a-z0-9_-]+:\d{1,5}\b|\b\d+(?:\.\d+){2,}\b|\$[a-z_][a-z0-9_]*`)
	menuSpacing      = strings.NewReplacer(" ", "", "->", "→", "」→「", "→", "”→“", "→")
	quotedMenu       = regexp.MustCompile(`[“「][^”」\n\x60]{1,180}[”」]`)
	riskyOperation   = regexp.MustCompile(`(?i)重启|停机|停服|删除|清空|禁用|绕过|重置|卸载|格式化|强制|降级|恢复出厂|\b(?:sudo|curl|wget|powershell|systemctl|chmod|shutdown|reboot)\b`)
	diagnosticIssue  = regexp.MustCompile(`(?:页面|内容|其他)兼容性?问题`)
	// Limit the check to explicit deductions from headers or status alone.
	// A separate observation from a preview or body capture is valid.
	bodyFromHeaders = regexp.MustCompile(`(?i)(?:Content-Type|响应头|状态码)\s*(?:只能|只|能|足以|直接|已经|已)?(?:说明|证明|表明|确认|断定)` +
		`(?:[^，,。；;？?！!不未无\n]{0,36}、)?(?:实际|响应)?(?:(?:正文|响应体)(?:就是|为|是[^否])|返回的?是\s*(?:HTML|JSON|图片|验证码|登录页|错误页)\s*(?:正文|内容))`)
	hypothesis      = regexp.MustCompile(`支持(\s*(?:该|这个|这一|上述|[A-Za-z0-9_-]+\s*(?:方向)?的)假设)`)
	commandTemplate = regexp.MustCompile(`\x60([\w./-]+(?:[ \t]+[\w./-]+)*)[ \t]+<[^<>\x60\n]+>`)
	runCommand      = regexp.MustCompile(`(?:执行|运行)[ \t:：]*(?:\x60[^\x60\n]+\x60[ \t、，,和]+)*$`)
)

// A diagnostic topic and evidence for a hypothesis are not release verdicts.
// Remove only these noun phrases. Keep any other claim in the same sentence.
func diagnosticContent(text string) string {
	return hypothesis.ReplaceAllString(diagnosticIssue.ReplaceAllString(text, "问题"), "$1")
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
			} else if line != "```" && line != "```text" && line != "```plaintext" {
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
		if strings.Contains(markdown, command) {
			continue
		}
		for _, line := range strings.Split(text, "\n") {
			before, _, found := strings.Cut(line, command)
			if strings.TrimSpace(line) == match[1] || found && runCommand.MatchString(before) {
				return true
			}
		}
	}
	return false
}

// A repair can drop unused citations. Keep the order and reject new or
// repeated IDs, even if the original draft listed a passage twice.
func keptCitations(ids, original []string) bool {
	for i, id := range ids {
		at := slices.Index(original, id)
		if at < 0 || slices.Contains(ids[:i], id) {
			return false
		}
		original = original[at+1:]
	}
	return len(ids) > 0
}

// No tool server is running here. Give one fresh turn the same scoped,
// approved passages and original question, never the rejected draft.
func (tools *turnTools) composePublished(ctx context.Context, p modelInput, req codex.Input, items []codex.AnswerItem) string {
	// Split guidance has no single validated draft. Recompose once using
	// only the original scoped citations. Never fold in questions or facts.
	item := items[0]
	if len(items) > 1 {
		item = codex.AnswerItem{Kind: "guidance"}
		for _, part := range items {
			if part.Kind != "guidance" {
				return ""
			}
			for _, id := range part.EvidenceIDs {
				if !slices.Contains(item.EvidenceIDs, id) {
					item.EvidenceIDs = append(item.EvidenceIDs, id)
					if len(item.EvidenceIDs) > 6 {
						return ""
					}
				}
			}
		}
	}
	if item.Kind != "guidance" || len(item.EvidenceIDs) == 0 {
		return ""
	}
	first := tools.evidence[item.EvidenceIDs[0]]
	for _, id := range item.EvidenceIDs {
		c, ok := tools.evidence[id]
		if !ok || c.product != first.product || c.role != first.role || c.object != first.object ||
			c.item.ApplicableTo != first.item.ApplicableTo || (c.item.ReviewStatus != "approved" && c.item.ReviewStatus != "client_guidance") || !c.item.Readable && reviewedClaim(c.item.Title, c.item.Excerpt) {
			return ""
		}
	}
	body, reason := tools.publishedGuidance(item)
	if body != "" {
		tools.activity("guidance", "accepted")
		return body
	}
	tools.activity("guidance", reason)
	switch reason {
	case "restricted_markup":
		p.RepairHint = "去掉半角尖括号、方括号和命令占位符。用中文准确表达原文的版本边界，区分“早于”和“该版本及以前”、“晚于”和“从该版本起”。先核对现场版本与检查对象是否对应，不推测安装状态。"
	case "private_or_invalid":
		p.RepairHint = "省略敏感值、网址、来源标记、人员提及和操作回执。按角色区分设备，只保留已核实的判据和只读核对方法。"
	case "target_mismatch":
		p.RepairHint = p.ProbeTarget
	case "probe_protocol":
		p.RepairHint = echoHint
	case "probe_neighbor":
		p.RepairHint = "按选路结果区分邻居对象，直连时核对目标本身，只有经路由转发时才核对下一跳。"
	case "probe_inference":
		p.RepairHint = "探测结果不同不能证明路径不同或回程异常。只说现场已观察到的现象。" + p.ProbeTarget
	case "response_body_inference":
		p.RepairHint = "只列可见的请求路径、状态码和响应头声明的类型。无法据此确定实际正文，请说明怎样查看正文并核对来源。"
	case "unsafe_operation", "probe_change":
		p.RepairHint = "只写本次现象需要的只读核对，保留运行状态，不列变更类动作。不要扩展到其他故障或版本。"
		if tools.probe == unspecified {
			p.RepairHint = "不新增试改。仅当用户确认单项临时改动已生效、故障未改善、其他业务正常、原值已记录且资料明确恢复方法时，说明如何在原范围恢复原值并复测。否则只做只读核对。"
		}
	case "missing_argument":
		p.RepairHint = "命令缺少原文要求的参数。省略命令，说明应核对的实际参数、结果和判断依据，不猜参数值。"
	case "menu_order":
		p.RepairHint = "所引原文有明确完整的菜单路径时，用一对中文引号逐字引用整条路径，角色和操作说明写在引号外。不得拼接、增删或重排层级。缺少完整依据时才省略路径，改用已核实的字段说明位置和下一步。"
	case "unverified_claim":
		p.RepairHint = "删去没有原文依据的版本、兼容性和能力结论。只描述本次可核实的现象及只读核对方法，区分截图中的报错和待确认的原因。"
	}
	if len(item.EvidenceIDs) > 6 || ctx.Err() != nil {
		return ""
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 20*time.Second {
		return ""
	}
	if tools.service.current(ctx, tools.turn) != nil {
		return ""
	}
	for _, id := range item.EvidenceIDs {
		e := tools.evidence[id].item
		p.Manual = append(p.Manual, manualSection{ID: id, Title: e.Title, Text: e.Excerpt})
	}
	p.Guide, p.Skills = "", nil
	prompt, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	req.Prompt, req.ThreadID, req.MCP, req.Repair = string(prompt), "", nil, true
	start := time.Now()
	retry, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := tools.service.cfg.Runtime.Run(retry, req)
	failed := func(outcome string) string {
		tools.activity("guidance", "repair_failed")
		tools.service.observe(tools.turn, start, Diagnostic{Stage: "repair", Outcome: outcome})
		return ""
	}
	if err != nil && !errors.Is(err, codex.ErrResult) {
		return failed("runtime_error")
	}
	if err != nil || res.Validate() != nil || len(res.AnswerItems) != 1 || len(res.Escalations) != 0 ||
		len(res.Images) != 0 || res.AnswerItems[0].Kind != "guidance" {
		return failed("invalid_result")
	}
	corrected := res.AnswerItems[0]
	if !keptCitations(corrected.EvidenceIDs, item.EvidenceIDs) {
		return failed("invalid_citations")
	}
	body, reason = tools.publishedGuidance(corrected)
	if body != "" {
		reason = "accepted"
	}
	tools.service.observe(tools.turn, start, Diagnostic{Stage: "repair", Outcome: reason})
	return body
}

func (tools *turnTools) publishedGuidance(item codex.AnswerItem) (string, string) {
	text := strings.TrimSpace(strings.ReplaceAll(item.Text, "\r\n", "\n"))
	// Some manuals use an ASCII arrow. Normalize quoted paths only, then
	// apply the same source ordering check to both spellings.
	if strings.Contains(text, "->") {
		text = quotedMenu.ReplaceAllStringFunc(text, func(s string) string { return strings.ReplaceAll(s, "->", "→") })
	}
	if len(text) > 3000 || !guidanceOpening.MatchString(text) {
		return "", "format"
	}
	plain := inlineText(text)
	for _, s := range []string{text, plain} {
		if privacy.Text(s) != s || privacy.HasPrivateAddress(s) || strings.Contains(s, types.RedactedMemoryPlaceholder) ||
			fabricatedReceipt.MatchString(s) || unsupportedNotice.MatchString(s) {
			return "", "private_or_invalid"
		}
		// Rewriting version operators in a draft could silently change
		// a command or redirection. Rephrase from the original passages.
		if strings.ContainsAny(s, "[]<>") {
			return "", "restricted_markup"
		}
	}
	for _, line := range strings.Split(plain, "\n") {
		if reservedGuidance.MatchString(manualSentence(line)) {
			return "", "reserved"
		}
	}
	inputs := tools.question + "\n" + strings.Join(tools.answers, "\n")
	if reason := tools.probe.rejection(plain, inputs); reason != "" {
		return "", reason
	}
	if bodyFromHeaders.MatchString(plain) {
		return "", "response_body_inference"
	}
	claims := diagnosticContent(claimContent(plain))
	if tools.probe != unspecified {
		// A request to check availability is not a product verdict. Keep
		// any separate version or capability assertion in the same reply.
		claims = probeCheck.ReplaceAllString(claims, "")
	}
	if reviewedClaim("", claims) || releaseClaim.MatchString(claims) {
		return "", "unverified_claim"
	}

	first := tools.evidence[item.EvidenceIDs[0]]
	var titles, passages []string
	seen := map[string]bool{}
	for _, id := range item.EvidenceIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		c := tools.evidence[id]
		if !mentionsExcerpt(plain, c.item.Excerpt) {
			return "", "passage_not_used"
		}
		if !slices.Contains(titles, c.item.Title) {
			titles = append(titles, c.item.Title)
		}
		passages = append(passages, c.item.Excerpt)
	}
	markdown := strings.Join(passages, "\n")
	if missingCommandArgument(text, markdown) {
		return "", "missing_argument"
	}
	reviewed := inlineText(markdown)
	if !checkedBlocks(text, inputs, reviewed) {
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
		for _, part := range strings.FieldsFunc(menuSpacing.Replace(plain), func(r rune) bool {
			return strings.ContainsRune("“”「」。，、：；！？\n", r)
		}) {
			if strings.Contains(part, "→") && !strings.Contains(menus, part) {
				return "", "menu_order"
			}
		}
	}
	for _, op := range riskyOperation.FindAllString(tools.probe.actions(plain), -1) {
		if !strings.Contains(reviewed, op) {
			return "", "unsafe_operation"
		}
	}
	text = tools.probe.afterChange(inputs, text)
	return text + "〔" + first.product + " · " + strings.Join(titles, "、") + "〕", ""
}
