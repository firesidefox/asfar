package aftersales

import (
	"context"
	"encoding/json"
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
	hypothesis       = regexp.MustCompile(`支持(\s*(?:该|这个|这一|上述|[A-Za-z0-9_-]+\s*(?:方向)?的)假设)`)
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

// No tool server is running here. Give one fresh turn the same scoped,
// approved passages and original question, never the rejected draft. The
// correction can only replace prose; it cannot alter citations or actions.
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
	if body := tools.publishedGuidance(item); body != "" {
		return body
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
	retry, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := tools.service.cfg.Runtime.Run(retry, req)
	if err != nil || res.Validate() != nil || len(res.AnswerItems) != 1 || len(res.Escalations) != 0 || len(res.Images) != 0 {
		return ""
	}
	corrected := res.AnswerItems[0]
	if corrected.Kind != "guidance" || !slices.Equal(corrected.EvidenceIDs, item.EvidenceIDs) {
		return ""
	}
	return tools.publishedGuidance(corrected)
}

func (tools *turnTools) publishedGuidance(item codex.AnswerItem) string {
	text := strings.TrimSpace(strings.ReplaceAll(item.Text, "\r\n", "\n"))
	// Some manuals use an ASCII arrow. Normalize quoted paths only, then
	// apply the same source ordering check to both spellings.
	if strings.Contains(text, "->") {
		text = quotedMenu.ReplaceAllStringFunc(text, func(s string) string { return strings.ReplaceAll(s, "->", "→") })
	}
	if len(text) > 3000 || !guidanceOpening.MatchString(text) {
		return ""
	}
	plain := inlineText(text)
	for _, s := range []string{text, plain} {
		if privacy.Text(s) != s || privacy.HasPrivateAddress(s) || strings.Contains(s, types.RedactedMemoryPlaceholder) ||
			fabricatedReceipt.MatchString(s) || unsupportedNotice.MatchString(s) || strings.ContainsAny(s, "[]<>") {
			return ""
		}
	}
	for _, line := range strings.Split(plain, "\n") {
		if reservedGuidance.MatchString(manualSentence(line)) {
			return ""
		}
	}
	claims := diagnosticContent(claimContent(plain))
	if reviewedClaim("", claims) || releaseClaim.MatchString(claims) {
		return ""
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
			return ""
		}
		if !slices.Contains(titles, c.item.Title) {
			titles = append(titles, c.item.Title)
		}
		passages = append(passages, inlineText(c.item.Excerpt))
	}
	reviewed := strings.Join(passages, "\n")
	inputs := tools.question + "\n" + strings.Join(tools.answers, "\n")
	if !checkedBlocks(text, inputs, reviewed) {
		return ""
	}
	values := concreteValue.FindAllString(inputs+"\n"+reviewed, -1)
	for _, literal := range concreteValue.FindAllString(plain, -1) {
		if !slices.Contains(values, literal) {
			return ""
		}
	}
	// An answer may explain a menu path, but cannot add or reorder levels.
	if strings.Contains(plain, "→") {
		menus := menuSpacing.Replace(reviewed)
		for _, part := range strings.FieldsFunc(menuSpacing.Replace(plain), func(r rune) bool {
			return strings.ContainsRune("“”「」。，、：；！？\n", r)
		}) {
			if strings.Contains(part, "→") && !strings.Contains(menus, part) {
				return ""
			}
		}
	}
	for _, op := range riskyOperation.FindAllString(plain, -1) {
		if !strings.Contains(reviewed, op) {
			return ""
		}
	}
	return text + "〔" + first.product + " · " + strings.Join(titles, "、") + "〕"
}
