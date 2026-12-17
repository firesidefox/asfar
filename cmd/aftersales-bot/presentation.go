package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/aftersales"
)

// Only the Session Webhook adapter adds real mentions from the verified
// roster. Treat all case text, including labels and the footer, as plain text.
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
	progressLine     = regexp.MustCompile("^([A-Z0-9_-]+) [^ ]+ · ([^〔〕]+)〔([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})〕$")
)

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
	var blocks []string
	for _, block := range strings.Split(strings.ReplaceAll(d.Text, "\r\n", "\n"), "\n\n") {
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
				blocks = append(blocks, "**"+m[1]+" · 转研进度**", "**状态** "+plainText.Replace(m[2]), "**关联记录**", m[3])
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
