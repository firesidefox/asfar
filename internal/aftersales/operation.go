package aftersales

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
)

// Keep questions and conditional clauses attached to the instruction.
func operationBoundary(r rune) bool { return strings.ContainsRune("。！!\n", r) }

var (
	operationCaution = regexp.MustCompile(`^(?:请|也)?(?:暂时|暂|先)?(?:不要|不得|不应|无需|不用|不需要|不必|避免|禁止|严禁|不建议|切勿|勿)(?:先|直接|主动|随意|盲目|为此)?`)
	operationCheck   = regexp.MustCompile(`^(?:请)?(?:先)?(?:核对|检查|查看|记录|确认)(?:(?:上次|最近|此前)?(?:重启|停机|停服)(?:的)?(?:日志|时间|记录|原因|次数)|[\p{Han}]{1,12}是否已禁用)$`)
	operationWrap    = regexp.MustCompile(`([，,：:；;])[ \t]*\r?\n[ \t]*`)
	operationComma   = regexp.MustCompile(`[ \t]*[,，][ \t]*请?`)
	operationList    = regexp.MustCompile(`(?:以下|下列|如下)(?:操作|步骤)`)
	operationLimit   = regexp.MustCompile(`仅限|仅在|只能|禁止|严禁|不得|不可|切勿|请勿|不要|不允许`)
	operationItem    = regexp.MustCompile(manualListPrefix.String() + `|^(?:[1-9][0-9]?|[一二三四五六七八九十]{1,3})、[ \t]*`)
)

func disruptiveOperation(op string) bool {
	switch op {
	case "重启", "停机", "停服", "删除", "清空", "禁用", "重置", "卸载", "格式化", "降级", "恢复出厂":
		return true
	}
	return false
}

// A warning may enumerate actions. A second instruction or a shell command
// in the same clause must not inherit the exemption.
func onlyOperationWarnings(clause string) bool {
	prefix := operationCaution.FindString(clause)
	if prefix == "" {
		return false
	}
	for _, part := range strings.FieldsFunc(clause[len(prefix):], func(r rune) bool { return strings.ContainsRune("、或和", r) }) {
		ops := riskyOperation.FindAllString(part, 2)
		if len(ops) != 1 || !disruptiveOperation(ops[0]) || !strings.HasPrefix(part, ops[0]) {
			return false
		}
	}
	return true
}

func operationInstruction(step string) string {
	return operationComma.ReplaceAllString(strings.TrimPrefix(manualSentence(step), "请"), "，")
}

// Collect only complete sentences inside the cited byte range. Parse from
// the beginning so a list can inherit a restriction from an earlier page.
// A hidden restriction can disqualify a step, never authorize one.
func operationSentences(span retrieval.OriginalSpan) []string {
	var lines []string
	var limit string
	var first, visibleLimit bool
	body := span.Text
	start := 0
	emit := func(stop int) {
		raw := body[start:stop]
		line := strings.TrimSpace(raw)
		if line == "" {
			return
		}
		offset := start + strings.Index(raw, line)
		visible := offset >= span.Start && offset+len(line) <= span.End
		line = inlineText(operationWrap.ReplaceAllString(line, "$1"))
		lead, rest, colon := strings.Cut(strings.Replace(line, ":", "：", 1), "：")
		rest = strings.TrimSpace(rest)
		// A short restriction ending in a colon can introduce a list
		// without naming it. Line wrapping may have joined the first item.
		listLead := operationList.MatchString(lead) || colon && (rest == "" || operationItem.MatchString(rest))
		if listLead && operationLimit.MatchString(lead) {
			limit, first, visibleLimit = manualSentence(lead), true, visible
			line = rest
			if line == "" {
				if visible {
					lines = append(lines, lead)
				}
				return
			}
		}
		if limit != "" {
			listed := operationItem.MatchString(line)
			if listed || first && !strings.HasPrefix(line, "#") {
				line = limit + "：" + operationInstruction(operationItem.ReplaceAllString(line, ""))
				visible = visible && visibleLimit
			}
			if !listed {
				limit = ""
			}
			first = false
		}
		if visible {
			lines = append(lines, line)
		}
	}
	for i, r := range body {
		if i > span.End {
			break
		}
		if !operationBoundary(r) {
			continue
		}
		if r == '\n' {
			prefix := strings.TrimRight(body[start:i], " \t\r")
			if last, _ := utf8.DecodeLastRuneInString(prefix); strings.ContainsRune("，,：:；;", last) {
				continue
			}
		}
		emit(i)
		start = i + utf8.RuneLen(r)
	}
	if start < span.End && span.End == len(body) {
		emit(span.End)
	}
	return lines
}

// Only contiguous, cited parts of the same published source can jointly
// support an operation. Never infer adjacency from model-provided order.
func (tools *turnTools) operationSources(ids []string) []retrieval.OriginalSpan {
	type scope struct{ product, role, object, version, kind, source, doc string }
	groups := map[scope][]retrieval.OriginalSpan{}
	var out []retrieval.OriginalSpan
	for _, id := range ids {
		c := tools.evidence[id]
		e := c.item
		span := e.OriginalSpan
		if span == nil {
			if !e.Readable || e.SourceType != "document" && e.SourceType != "client" {
				out = append(out, retrieval.OriginalSpan{Text: e.Excerpt, End: len(e.Excerpt)})
			}
			continue
		}
		if e.SourceType == "document" && span.Part != e.MatchStart {
			continue
		}
		if !c.original || span.Source == "" || span.Part < 1 || span.Start < 0 || span.Start >= span.End || span.End > len(span.Text) || span.Text[span.Start:span.End] != e.Excerpt {
			continue
		}
		k := scope{c.product, c.role, c.object, e.ApplicableTo, e.SourceType, span.Source, e.DocumentID}
		groups[k] = append(groups[k], *span)
	}
	for _, parts := range groups {
		slices.SortFunc(parts, func(a, b retrieval.OriginalSpan) int { return cmp.Compare(a.Part, b.Part) })
		current := parts[0]
		for _, next := range parts[1:] {
			if current.Part+1 == next.Part && current.End == next.Start && current.Text == next.Text {
				current.End, current.Part = next.End, next.Part
			} else if next.Part != current.Part {
				out = append(out, current)
				current = next
			}
		}
		out = append(out, current)
	}
	return out
}

// A verb in a prohibition or a maintenance note for a different device
// cannot authorize an action. Preserve the object and prerequisite clauses.
// Unrelated prose and list formatting need not reproduce the source.
func (tools *turnTools) unsupportedOperation(actions string, ids []string) string {
	if !riskyOperation.MatchString(actions) {
		return ""
	}
	sources := make(map[string]bool)
	mentioned := make(map[string]bool)
	for _, id := range ids {
		reviewed := inlineText(tools.evidence[id].item.Excerpt)
		for _, op := range riskyOperation.FindAllString(reviewed, -1) {
			mentioned[op] = true
		}
	}
	for _, span := range tools.operationSources(ids) {
		for _, op := range riskyOperation.FindAllString(span.Text[span.Start:span.End], -1) {
			mentioned[op] = true
		}
		for _, line := range operationSentences(span) {
			sources[operationInstruction(line)] = true
		}
	}
	for _, sentence := range operationSentences(retrieval.OriginalSpan{Text: actions, End: len(actions)}) {
		step := manualSentence(sentence)
		for _, part := range probeClause.FindAllString(step, -1) {
			clause := strings.TrimSpace(part)
			ops := riskyOperation.FindAllString(clause, -1)
			if len(ops) == 0 || onlyOperationWarnings(clause) {
				continue
			}
			for _, op := range ops {
				if !mentioned[op] {
					return op
				}
				if disruptiveOperation(op) && !(len(ops) == 1 && operationCheck.MatchString(clause)) && !sources[operationInstruction(sentence)] {
					return op
				}
			}
		}
	}
	return ""
}
