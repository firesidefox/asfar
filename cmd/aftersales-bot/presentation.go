package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales"
)

// Only the Session Webhook adapter adds real mentions from the verified
// roster. Labels, case notices and the footer are always plain text.
var plainText = strings.NewReplacer(
	"@", "＠", "&", "&amp;", "<", "&lt;", ">", "&gt;",
	"\\", "\\\\", "*", "\\*", "[", "\\[", "]", "\\]", "\x60", "\\\x60",
)

var (
	citation         = regexp.MustCompile("^([^〔〕]+)〔([a-z0-9][a-z0-9_-]{0,47}) · ([^〔〕\\n]+)〕$")
	verificationDate = regexp.MustCompile("^[0-9]{4}-[0-9]{2}-[0-9]{2}$")
	documentExt      = regexp.MustCompile("(?i)\\.(md|markdown|txt)$")
	inlineCode       = regexp.MustCompile("\x60([^\x60\\n]+)\x60")
	menuPath         = regexp.MustCompile("^在([^，。！？]+)中，进入([^，。！？]+)的“([^“”]+ → [^“”]+)”[。]?$")
	operation        = regexp.MustCompile("(?:^|[，。；\\n])\\s*(?:请)?(?:首先|先|然后|再|接着|最后|随后)?(?:(?:在|从|通过|使用|以)[^，。；\\n]{0,80}?)?(?:点击|单击|打开|登录|进入|选择|勾选|导入|导出|查看|检查|核对|核实|下载|上传|填写|输入|保存|重启|执行|切换|修改|设置)")
	location         = regexp.MustCompile("^([A-Z0-9_-]+ [0-9.]+ · [A-Za-z0-9_.:-]+) · 提交 ([a-fA-F0-9]{12}) · ([A-Za-z0-9_.-]+ 第 [1-9][0-9]* 行)$")
	// Older receipts include an internal object ID. Only the service's
	// role and matter labels should be visible alongside the product.
	progressLine = regexp.MustCompile("^([A-Z0-9_-]+)(?:( 主机| 备机| 事项 [1-9][0-9]*)| [^ ]+)? · ([^〔〕]+)〔([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})〕$")
)

var (
	productOpening = regexp.MustCompile(`^\*\*([A-Za-z0-9_-]+)[ ：][^*\n]+\*\*`)
	productGap     = regexp.MustCompile(`^([A-Z0-9][A-Z0-9_-]{0,47}) (?:资料暂不可用，尚未核实对应问题。请稍后单独重试。|(的问题本轮尚未核实，请单独追问。))$`)
	// Adjacent Chinese text can leave the closing emphasis markers literal
	// when a bold conclusion ends in punctuation.
	joinedConclusion = regexp.MustCompile(`^(\*\*[^*\n]+[。！？]\*\*)([\p{L}\p{N}])`)
	composedLink     = regexp.MustCompile(`!?\[([^\[\]\n]*)\]\([^()\n]*\)`)
	composedURL      = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://|www\.|mailto:|javascript:|data:(?:text|image)/)[^\s*\x60<>\[\]()，。！？；]*`)
	composedSpan     = regexp.MustCompile("\\*\\*[^*\\n]+\\*\\*|__[^_\\n](?:[^\\n]*?[^_\\n])?__|`[^`\\n]+`")
	codeText         = strings.NewReplacer("@", "＠", "<", "&lt;", ">", "&gt;")
	extraMarkup      = strings.NewReplacer("_", "\\_", "~", "\\~", "|", "\\|", "#", "\\#")
	tableAlignment   = regexp.MustCompile(`^:?-+:?$`)
	atxHeading       = regexp.MustCompile(`^ {0,3}(#{1,6})[ \t]+(.+)$`)
	atxClosing       = regexp.MustCompile(`[ \t]+#+[ \t]*$`)
	listItem         = regexp.MustCompile(`^( *)([-+*]|[0-9]{1,9}[.)])([ \t]+)(\S.*)$`)
)

func withoutLinks(s string) string {
	return composedURL.ReplaceAllString(composedLink.ReplaceAllString(s, "$1"), "链接已省略")
}

func composedPlain(s string) string {
	return extraMarkup.Replace(plainText.Replace(s))
}

// The service marks only checked guidance as composed. Preserve
// balanced emphasis and inline terms, escaping the rest as literal Markdown.
func composedLine(line string) string {
	line = strings.TrimSpace(line)
	if strings.Contains(line, "```") {
		return composedPlain(line)
	}
	if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "+ ") || strings.HasPrefix(line, "* ") {
		return "- " + composedInline(line[2:], composedSpan)
	}
	if strings.HasPrefix(line, "---") || strings.HasPrefix(line, "===") {
		return "\\" + composedInline(line, composedSpan)
	}
	return composedInline(line, composedSpan)
}

func headingParts(line string) (string, string, bool) {
	parts := atxHeading.FindStringSubmatch(line)
	if parts == nil {
		return "", "", false
	}
	body := strings.TrimSpace(atxClosing.ReplaceAllString(parts[2], ""))
	if body == "" || strings.Trim(body, "#") == "" {
		return "", "", false
	}
	return parts[1], body, true
}

func underscoreBold(line string, start, end int) bool {
	// GFM disallows intraword underscore emphasis. Technical identifiers
	// such as proxy__set_header__value must remain literal text.
	body := line[start+2 : end-2]
	if strings.TrimSpace(body) != body {
		return false
	}
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(line[:start])
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == '\\' {
			return false
		}
	}
	if end < len(line) {
		r, _ := utf8.DecodeRuneInString(line[end:])
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' {
			return false
		}
	}
	return true
}

func composedInline(line string, allowed *regexp.Regexp) string {
	var out strings.Builder
	start := 0
	for _, span := range allowed.FindAllStringIndex(line, -1) {
		out.WriteString(composedPlain(line[start:span[0]]))
		token := line[span[0]:span[1]]
		if token[0] == '`' {
			out.WriteString(codeText.Replace(token))
		} else if strings.HasPrefix(token, "__") && !underscoreBold(line, span[0], span[1]) {
			out.WriteString(composedPlain(token))
		} else {
			// A bold conclusion may include a status code. No further nesting.
			out.WriteString("**" + composedInline(token[2:len(token)-2], inlineCode) + "**")
		}
		start = span[1]
	}
	out.WriteString(composedPlain(line[start:]))
	return out.String()
}

func composedListItem(raw string) (string, bool) {
	parts := listItem.FindStringSubmatch(raw)
	if parts == nil {
		return "", false
	}
	marker := parts[2]
	if len(marker) == 1 {
		marker = "-"
	}
	return parts[1] + marker + parts[3] + composedLine(parts[4]), true
}

func startMarkdownBlock(lines []string, i int, text string) string {
	if i > 0 && strings.TrimSpace(lines[i-1]) != "" && !strings.HasSuffix(lines[i-1], "\n") {
		return "\n" + text
	}
	return text
}

func pipeEscapeCount(line string, at int) int {
	count := 0
	for i := at - 1; i >= 0 && line[i] == '\\'; i-- {
		count++
	}
	return count
}

// A table only receives formatting privileges when its delimiters are
// structurally valid. Literal pipes inside cells remain escaped.
func tableCells(line string) ([]string, bool) {
	if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
		return nil, false
	}
	line = strings.TrimSpace(line)
	var cells []string
	start := 0
	for i := 0; i < len(line); i++ {
		if line[i] != '|' {
			continue
		}
		switch pipeEscapeCount(line, i) {
		case 0:
			if i != 0 {
				cells = append(cells, strings.TrimSpace(strings.ReplaceAll(line[start:i], `\|`, "|")))
			}
			start = i + 1
		case 1:
			// A single escaped pipe is literal cell content, including in
			// inline code. Ambiguous multiple backslashes stay plain text.
		default:
			return nil, false
		}
	}
	if start == 0 {
		return nil, false
	}
	if start < len(line) {
		cells = append(cells, strings.TrimSpace(strings.ReplaceAll(line[start:], `\|`, "|")))
	}
	for _, cell := range cells {
		if strings.Count(cell, "`")%2 != 0 {
			// An inline term split by an unescaped delimiter is ambiguous.
			return nil, false
		}
	}
	return cells, len(cells) >= 2
}

func renderTableRow(cells []string, alignment bool) string {
	if alignment {
		return "| " + strings.Join(cells, " | ") + " |"
	}
	var safe []string
	for _, cell := range cells {
		cell = composedInline(cell, composedSpan)
		var escaped strings.Builder
		for i := 0; i < len(cell); i++ {
			if cell[i] == '|' && pipeEscapeCount(cell, i)%2 == 0 {
				// composedInline already escapes pipes in prose, but an
				// inline code span must escape them in a GFM table as well.
				escaped.WriteByte('\\')
			}
			escaped.WriteByte(cell[i])
		}
		safe = append(safe, escaped.String())
	}
	return "| " + strings.Join(safe, " | ") + " |"
}

func composedTable(lines []string) []string {
	if len(lines) < 3 {
		return nil
	}
	header, valid := tableCells(lines[0])
	divider, aligned := tableCells(lines[1])
	if !valid || !aligned || len(divider) != len(header) {
		return nil
	}
	for _, cell := range divider {
		if !tableAlignment.MatchString(cell) {
			return nil
		}
	}
	rows := []string{renderTableRow(header, false), renderTableRow(divider, true)}
	for _, line := range lines[2:] {
		if !strings.Contains(line, "|") {
			break
		}
		cells, valid := tableCells(line)
		if !valid || len(cells) != len(header) {
			return nil
		}
		rows = append(rows, renderTableRow(cells, false))
	}
	if len(rows) == 2 {
		return nil
	}
	return rows
}

func markdownFence(line string) string {
	if !strings.HasPrefix(line, "```") && !strings.HasPrefix(line, "~~~") {
		return ""
	}
	end := 3
	for end < len(line) && line[end] == line[0] {
		end++
	}
	return line[:end]
}

// A revision may come back as one long paragraph. Preserve an existing
// layout and never insert a break into a quoted message or inline markup.
func separateProse(body string) string {
	if strings.Contains(body, "\n") || !strings.HasPrefix(body, "**") || utf8.RuneCountInString(body) < 220 {
		return body
	}
	lead, rest, ok := strings.Cut(body[2:], "**")
	if !ok || strings.ContainsAny(rest, "*`\"") || strings.TrimSpace(rest) == "" {
		return body
	}
	lines := []string{"**" + lead + "**"}
	start, width, depth := 0, 0, 0
	for i, r := range rest {
		width++
		switch r {
		case '“', '「', '（', '《':
			depth++
		case '”', '」', '）', '》':
			depth--
		case '。':
			if depth == 0 && width >= 90 {
				end := i + len("。")
				lines = append(lines, rest[start:end])
				start, width = end, 0
			}
		}
	}
	if start < len(rest) {
		lines = append(lines, rest[start:])
	}
	return strings.Join(lines, "\n\n")
}

const composedRetry = "有一条回复的投递状态未知，以下是上次确认已送达的步骤。"

func matchesProductOpening(body, product string) bool {
	m := productOpening.FindStringSubmatch(body)
	return m != nil && strings.EqualFold(m[1], product) && !strings.Contains(body, "**来源**")
}

// Keep the service's failure notice and optional clarification outside the
// healthy product's source. No Markdown or additional citations are allowed.
func unansweredProduct(tail, answered, body string) string {
	notice, question, ask := strings.Cut(tail, "\n\n")
	gap := productGap.FindStringSubmatch(notice)
	if gap == nil || strings.EqualFold(gap[1], answered) {
		return ""
	}
	if gap[2] != "" && (ask || !matchesProductOpening(strings.TrimPrefix(body, composedRetry+"\n"), answered)) {
		return ""
	}
	if !ask {
		return composedPlain(notice)
	}
	if strings.ContainsAny(question, "〔〕\r\n") || productGap.MatchString(question) {
		return ""
	}
	return composedPlain(notice) + "\n\n" + composedPlain(withoutLinks(question))
}

func composedMarkdown(d aftersales.Delivery, compact bool) string {
	text := strings.TrimSpace(strings.ReplaceAll(d.Text, "\r\n", "\n"))
	// A paragraph break inside a diagnosis (or code block) is not a
	// product boundary. Only the service may write citation brackets.
	first, tail, split := strings.Cut(text, "〕\n\n")
	if split {
		first += "〕"
	}
	match := citation.FindStringSubmatch(first)
	if match == nil || verificationDate.MatchString(match[3]) {
		return ""
	}
	blocks := []string{composedSection(match, d, compact)}
	if split {
		if d.ProductID != "" || len(d.AtUserIDs)+len(d.Images)+len(d.MediaIDs) != 0 {
			return ""
		}
		if other := citation.FindStringSubmatch(tail); other != nil {
			if d.Link != nil || other[2] == match[2] || verificationDate.MatchString(other[3]) ||
				!matchesProductOpening(strings.TrimPrefix(match[1], composedRetry+"\n"), match[2]) ||
				!matchesProductOpening(other[1], other[2]) {
				return ""
			}
			blocks = append(blocks, composedSection(other, d, compact))
		} else if gap := unansweredProduct(tail, match[2], match[1]); gap != "" {
			blocks = append(blocks, gap)
		} else {
			return ""
		}
	}
	if d.Footer != "" {
		blocks = append(blocks, "**提示** "+composedPlain(withoutLinks(d.Footer)))
	}
	return strings.Join(blocks, "\n\n")
}

func composedSection(match []string, d aftersales.Delivery, compact bool) string {
	body := withoutLinks(strings.TrimSpace(match[1]))
	if !compact {
		body = separateProse(body)
	}
	lines := strings.Split(body, "\n")
	literalFence := ""
	listActive := false
	listBaseIndent := 0
	for i := 0; i < len(lines); i++ {
		open := strings.TrimSpace(lines[i])
		if i == 0 && open == composedRetry && len(lines) > 1 && lines[1] != "" {
			lines[i] = composedRetry + "\n"
			continue
		}
		if literalFence == "" && aftersales.ReplyCodeFence(open) {
			end := i + 1
			for end < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[end]), "```") {
				end++
			}
			if end < len(lines) && strings.TrimSpace(lines[end]) == "```" {
				lines[i], lines[end] = open, "```"
				for j := i + 1; j < end; j++ {
					lines[j] = codeText.Replace(lines[j])
				}
				listActive = false
				i = end
				continue
			}
		}
		fence := markdownFence(open)
		if literalFence == "" && fence == "" {
			if table := composedTable(lines[i:]); len(table) != 0 {
				end := i + len(table)
				table[0] = startMarkdownBlock(lines, i, table[0])
				if end < len(lines) && strings.TrimSpace(lines[end]) != "" {
					table[len(table)-1] += "\n"
				}
				copy(lines[i:end], table)
				listActive = false
				i = end - 1
				continue
			}
			indent := lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " "))]
			if marker, title, ok := headingParts(lines[i]); ok && (!listActive || indent == "") {
				rendered := startMarkdownBlock(lines, i, marker+" "+composedLine(title))
				if i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
					rendered += "\n"
				}
				lines[i] = rendered
				listActive = false
				continue
			}
			if rendered, ok := composedListItem(lines[i]); ok {
				if !listActive {
					listBaseIndent = 0
					if len(indent) >= 4 {
						// A standalone indented marker would be a code block.
						// Remove its base indent, preserving any relative nesting.
						listBaseIndent = len(indent)
					}
				}
				rendered = rendered[min(len(indent), listBaseIndent):]
				if !listActive {
					rendered = startMarkdownBlock(lines, i, rendered)
				}
				lines[i] = rendered
				listActive = true
				continue
			}
			if listActive && open != "" {
				if len(indent) > listBaseIndent {
					lines[i] = indent[listBaseIndent:] + composedLine(open)
					continue
				}
				// A non-indented line after a list starts ordinary prose.
				lines[i] = startMarkdownBlock(lines, i, composedLine(open))
				listActive = false
				continue
			}
		} else if literalFence == "" {
			listActive = false
			literalFence = fence
		} else if strings.HasPrefix(fence, literalFence) && strings.TrimSpace(strings.TrimPrefix(open, fence)) == "" {
			literalFence = ""
		}
		lines[i] = composedLine(lines[i])
		if !compact {
			lines[i] = joinedConclusion.ReplaceAllString(lines[i], "$1\n\n$2")
		}
	}
	titles := strings.Split(match[3], "、")
	for i, title := range titles {
		titles[i] = documentExt.ReplaceAllString(strings.TrimSpace(title), "")
	}
	source := strings.ToUpper(match[2]) + " · " + composedPlain(withoutLinks(strings.Join(titles, "、")))
	blocks := []string{strings.Join(lines, "\n")}
	// Only the server-selected entry can add a destination to a reply.
	if link := d.Link; link != nil && d.ProductID == "" && len(d.AtUserIDs) == 0 && link.ProductID == match[2] && link.Valid() {
		blocks = append(blocks, "["+composedPlain(link.Title)+"]("+link.URL+")")
	}
	blocks = append(blocks, "**来源** "+source)
	return strings.Join(blocks, "\n\n")
}

// DingTalk uses the opening line as the Markdown message title for previews.
func groupTitle(body string) string {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if _, heading, ok := headingParts(line); ok {
			line = heading
		}
		// A checked conclusion is a stable preview even when optional
		// paragraph separation has to be compacted for delivery.
		if lead, _, ok := strings.Cut(strings.TrimPrefix(line, "**"), "**"); strings.HasPrefix(line, "**") && ok && strings.HasSuffix(lead, "。") {
			line = lead
		}
		line = strings.TrimSpace(strings.NewReplacer("*", "", "_", "", "`", "", "~", "", "\\", "").Replace(line))
		if line == "" {
			continue
		}
		title := []rune(line)
		if len(title) > 80 {
			return string(title[:77]) + "..."
		}
		return line
	}
	return "售后支持"
}

// Render only the server's verified excerpt. The model's proposed guidance
// and any inferred menu actions are deliberately absent from this interface.
func knowledgeMarkdown(excerpt, product, title string) string {
	excerpt = inlineCode.ReplaceAllString(excerpt, "$1")
	title = documentExt.ReplaceAllString(title, "")
	source := "**来源** " + strings.ToUpper(product) + " · " + plainText.Replace(title)
	if parts := menuPath.FindStringSubmatch(excerpt); parts != nil {
		path := parts[3]
		field := path[strings.LastIndex(path, " → ")+len(" → "):]
		return fmt.Sprintf("**结论** “%s”位于%s中。\n\n**操作步骤**\n\n1. 进入%s。\n\n2. 依次选择“%s”。\n\n%s",
			plainText.Replace(field), plainText.Replace(parts[1]), plainText.Replace(parts[2]), plainText.Replace(path), source)
	}
	// Split only at punctuation followed by an operation. Keep conditions
	// attached to their instruction. A list of actions has no extra conclusion.
	ops := operation.FindAllStringIndex(excerpt, -1)
	if len(ops) == 0 {
		return "**结论** " + plainText.Replace(excerpt) + "\n\n" + source
	}
	var blocks []string
	start := 0
	if i := ops[0][0]; i > 0 && strings.HasPrefix(excerpt[i:], "。") {
		start = i + len("。")
		blocks = append(blocks, "**结论** "+plainText.Replace(excerpt[:start]))
	}
	blocks = append(blocks, "**操作步骤**")
	for i := range ops {
		end := len(excerpt)
		if i+1 < len(ops) {
			end = ops[i+1][0]
		}
		step := strings.TrimSpace(excerpt[start:end])
		if end < len(excerpt) && excerpt[end] != '\n' {
			step += "。"
		}
		blocks = append(blocks, fmt.Sprintf("%d. %s", i+1, plainText.Replace(step)))
		if end < len(excerpt) {
			_, size := utf8.DecodeRuneInString(excerpt[end:])
			start = end + size
		}
	}
	return strings.Join(append(blocks, source), "\n\n")
}

// DingTalk collapses single newlines inside Markdown paragraphs. Format at
// the transport boundary so byte-limit validation sees the same final body.
func groupMarkdown(d aftersales.Delivery) string {
	if !utf8.ValidString(d.Text) {
		return d.Text // The payload validator must still reject invalid UTF-8.
	}
	if d.Composed {
		return composedMarkdown(d, false)
	}
	var blocks []string
	text := strings.ReplaceAll(d.Text, "\r\n", "\n")
	if d.ComposedBody != "" {
		if tail, ok := strings.CutPrefix(text, d.ComposedBody+"\n\n"); ok {
			if lead := composedMarkdown(aftersales.Delivery{Text: d.ComposedBody, Composed: true}, false); lead != "" {
				blocks = append(blocks, lead)
				text = tail
			}
		}
	}
	for _, block := range strings.Split(text, "\n\n") {
		if c := citation.FindStringSubmatch(block); c != nil && !verificationDate.MatchString(c[3]) {
			blocks = append(blocks, knowledgeMarkdown(c[1], c[2], c[3]))
			continue
		}
		notice := false
		for _, line := range strings.Split(block, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if d.ProductID != "" && line == d.ProductID+" 需要研发协助" {
				blocks = append(blocks, "**"+plainText.Replace(strings.ToUpper(d.ProductID))+" · 需要研发协助**")
				notice = true
				continue
			}
			if notice {
				key, value, _ := strings.Cut(line, "　")
				switch key {
				case "现象", "已查", "请协助":
					blocks = append(blocks, "**"+key+"** "+plainText.Replace(value))
					continue
				case "关联记录":
					blocks = append(blocks, "**关联记录**", plainText.Replace(value))
					notice = false
					continue
				}
			}
			switch {
			case line == "以上仅为关键词命中的源码位置，无法据此确认功能或故障原因。":
				blocks = append(blocks, "**说明** "+line)
			case location.MatchString(line):
				m := location.FindStringSubmatch(line)
				blocks = append(blocks, "**源码定位** "+m[1], "**位置** "+m[3], "**提交** "+m[2])
			case progressLine.MatchString(line):
				m := progressLine.FindStringSubmatch(line)
				blocks = append(blocks, "**"+m[1]+m[2]+" · 转研进度**", "**状态** "+plainText.Replace(m[3]), "**关联记录**", m[4])
			default:
				blocks = append(blocks, plainText.Replace(line))
			}
		}
	}
	if len(blocks) != 0 && d.Footer != "" {
		// The DingTalk history API can omit blockquotes from card text.
		blocks = append(blocks, "**提示** "+plainText.Replace(d.Footer))
	}
	return strings.Join(blocks, "\n\n")
}
