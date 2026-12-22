package aftersales

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const resourceIndex = "资料入口.md"

var resourceTag = regexp.MustCompile(`\[\[L([1-9][0-9]*)\]\]`)
var formattedTag = regexp.MustCompile(`\x60(\[\[L[1-9][0-9]*\]\])\x60|\*\*(\[\[L[1-9][0-9]*\]\])\*\*`)
var manualURL = regexp.MustCompile(`(?i)https?://[^\s，。；、<>"'\]\)）]+`)
var fileLineNumber = regexp.MustCompile(`(?m)^[0-9]+ `)
var documentReference = regexp.MustCompile(`(?m)(?:^|[。；，、])[ \t]*(?:[-*+] |\d+[.)] )?(?:(?:入口文档|资料入口|操作文档|对照资料|(?:可)?参考(?:资料|的图文)?|参阅|详见|请按|可对照)[ \t]*[：:]?[ \t]*)?《([^《》\r\n]+)》`)

// WithLibrary takes a verified Git snapshot from the offline replay caller.
// The model only ever sees redacted text. Only explicitly provisioned URLs
// can be restored, and only from material actually read on this turn.
func (b Handbook) WithLibrary(files map[string]string) (*Handbook, error) {
	if len(files) == 0 || b.library != nil {
		return nil, ErrInput
	}
	text := make(map[string]string, len(files)+1)
	urls := make(map[string]string)
	var index strings.Builder
	for i, title := range b.linkTitles {
		tag := fmt.Sprintf("[[L%d]]", i+1)
		urls[b.links[fmt.Sprintf("link:%d", i)]] = tag
		fmt.Fprintln(&index, title, tag)
	}
	for name, raw := range files {
		if name == resourceIndex || privacy.HasPrivateAddress(name) {
			return nil, ErrInput
		}
		// A literal marker supplied by a document is never itself a grant.
		raw = strings.ReplaceAll(raw, "[[L", "［［L")
		raw = manualURL.ReplaceAllStringFunc(raw, func(v string) string {
			if key := urls[v]; key != "" {
				return key
			}
			return v
		})
		text[name] = privacy.RepositoryText(raw)
	}
	if index.Len() > 0 {
		text[resourceIndex] = index.String()
	}
	lib, err := retrieval.NewLibrary(text)
	if err != nil {
		return nil, err
	}
	digest := sha256.New()
	if err := json.NewEncoder(digest).Encode(text); err != nil {
		return nil, err
	}
	b.library = lib
	b.guide = text["AGENTS.md"]
	b.Revision += fmt.Sprintf("/files/%x", digest.Sum(nil))
	return &b, nil
}

func (tools *turnTools) registerFiles(s *server.MCPServer, ro mcp.ToolOption) {
	s.AddTool(mcp.NewTool("list_files", ro, mcp.WithDescription("列出知识目录内的文件和子目录。省略 path 表示根目录。"), mcp.WithString("path")), tools.call)
	s.AddTool(mcp.NewTool("search_files", ro, mcp.WithDescription("搜索本产品知识库与技能文档。默认按字面匹配，用 | 分隔至多 10 个备选词。正则表达式必须加 re: 前缀，例如 re:入口.*参数。path 可限定文件或目录。命中行仅用于定位。"), mcp.WithString("query", mcp.Required()), mcp.WithString("path"), mcp.WithNumber("limit")), tools.call)
	s.AddTool(mcp.NewTool("read_file", ro, mcp.WithDescription("按相对路径逐行读产品手册、AGENTS.md、.agents/skills 下的技能文本和资料入口.md。手册引用的文件未必已收录。路径不存在时请用 list_files 或 search_files 定位已收录的正文，勿反复猜路径。start 从 1 开始，最多 200 行。正文最上方标出本轮证据编号。"), mcp.WithString("path", mcp.Required()), mcp.WithNumber("start"), mcp.WithNumber("limit")), tools.call)
}

func (tools *turnTools) fileTool(req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	fail := func() (*mcp.CallToolResult, error) {
		return mcp.NewToolResultError("仅支持本产品资料中的相对路径和有效范围，请核对参数。"), nil
	}
	if !tools.libraryReady {
		return fail()
	}
	lib := tools.service.cfg.Handbook.library
	op := req.Params.Name
	start, limit := 1, 120
	if op == "search_files" {
		limit = 30
	}
	for k, v := range req.GetArguments() {
		switch k {
		case "path", "query":
			if _, ok := v.(string); !ok || k == "query" && op != "search_files" {
				return fail()
			}
		case "start", "limit":
			n, ok := v.(float64)
			if !ok || n < 1 || n > 100000 || float64(int(n)) != n || op == "list_files" || k == "start" && op != "read_file" {
				return fail()
			}
			if k == "start" {
				start = int(n)
			} else {
				limit = int(n)
			}
		default:
			return fail()
		}
	}
	name := req.GetString("path", "")
	var text string
	var err error
	switch op {
	case "list_files":
		text, err = lib.ListFiles(name, 100000)
	case "search_files":
		text, err = lib.SearchFiles(name, req.GetString("query", ""), limit)
	case "read_file":
		text, err = lib.ReadCompleteLines(name, start, limit)
	default:
		return fail()
	}
	if err != nil {
		return fail()
	}
	if strings.TrimSpace(text) == "" {
		return mcp.NewToolResultText("未找到匹配内容。"), nil
	}
	if op == "read_file" {
		name = path.Clean(name)
		// Routing guidance and skills can direct the search but are not
		// evidence of a product behaviour or a delivered fix.
		if name == resourceIndex || strings.HasPrefix(name, "00_产品事实/") || strings.HasPrefix(name, "10_现场支持/") {
			title := strings.TrimSuffix(path.Base(name), ".md")
			if title == "README" || title == "_INDEX" || title == "_MODULE_INDEX" {
				// Keep the index label before the category. After a category
				// ending in 密码 it could be mistaken for a credential value.
				title = title + " · " + path.Base(path.Dir(name))
			}
			if title == "" || strings.ContainsAny(title, "@〔〕\r\n") {
				return fail()
			}
			if privacy.ManualText(title) != title {
				title = documentHeading(lib, name)
				if title == "" {
					return fail()
				}
			}
			hit := retrieval.Passage{ID: fmt.Sprintf("file:%s:%d:%d", name, start, limit), Title: title, Text: fileLineNumber.ReplaceAllString(text, "")}
			if strings.TrimSpace(strings.ReplaceAll(hit.Text, types.RedactedMemoryPlaceholder, "")) == "" {
				return fail()
			}
			tools.mu.Lock()
			ref := tools.registerSections([]retrieval.Passage{hit})[0]
			tools.mu.Unlock()
			text = "evidence_id=" + ref.ID + "\n" + text
		}
	}
	return mcp.NewToolResultText(text), nil
}

// A filename can look like a credential even when its document has a
// shareable title. Read only the opening heading from the same sanitized
// file. The heading is display metadata, never added to the evidence span.
func documentHeading(lib *retrieval.Library, name string) string {
	lines, err := lib.ReadCompleteLines(name, 1, 40)
	if err != nil {
		return ""
	}
	body := strings.TrimSpace(fileLineNumber.ReplaceAllString(lines, ""))
	if rest, ok := strings.CutPrefix(body, "---\n"); ok {
		_, body, ok = strings.Cut(rest, "\n---\n")
		if !ok {
			return ""
		}
	}
	first, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
	title, ok := strings.CutPrefix(first, "# ")
	title = strings.TrimSpace(title)
	if !ok || title == "" || utf8.RuneCountInString(title) > 100 || strings.ContainsAny(title, "[]<>\r\n`") ||
		strings.Contains(title, types.RedactedMemoryPlaceholder) || fabricatedReceipt.MatchString(title) ||
		privacy.HasPrivateAddress(title) || privacy.ManualText(title) != title {
		return ""
	}
	return title
}

// Recover omitted markers for explicit references and reading lists.
// A title cannot grant a URL. The cited read_file span must contain the marker
// and renderResources still validates it before expanding the destination.
func (b *Handbook) completeReference(text string, evidence []string) string {
	if len(evidence) == 0 || strings.Contains(text, "[[L") || !strings.Contains(text, "《") {
		return text
	}
	var links []string
	for _, match := range documentReference.FindAllStringSubmatch(inlineText(text), -1) {
		title := match[1]
		i := slices.Index(b.linkTitles, title)
		if i < 0 || slices.Contains(b.linkTitles[i+1:], title) {
			continue
		}
		tag := fmt.Sprintf("[[L%d]]", i+1)
		line := "《" + title + "》 " + tag
		if !slices.Contains(links, line) && slices.ContainsFunc(evidence, func(span string) bool { return strings.Contains(span, tag) }) {
			links = append(links, line)
		}
	}
	if len(links) > 0 && len(links) <= 5 {
		return text + "\n" + strings.Join(links, "\n")
	}
	return text
}

func (b *Handbook) renderResources(text string, evidence []string) (string, error) {
	// Remove paired formatting only around a single complete marker.
	// Validate the surrounding text after removal, before inserting a URL.
	text = formattedTag.ReplaceAllString(text, "$1$2")
	// Keep the entire destination under server control. Reject attempts
	// to extend a known URL using adjacent paths, fragments or query strings.
	for _, loc := range resourceTag.FindAllStringIndex(text, -1) {
		prev, _ := utf8.DecodeLastRuneInString(text[:loc[0]])
		next, _ := utf8.DecodeRuneInString(text[loc[1]:])
		if loc[0] > 0 && !unicode.IsSpace(prev) && !unicode.Is(unicode.Han, prev) && !strings.ContainsRune("：:（(，、《》【】", prev) ||
			loc[1] < len(text) && !unicode.IsSpace(next) && !strings.ContainsRune("，。；、（）)！：《》【】", next) {
			return "", fmt.Errorf("%w: unsafe resource boundary", ErrUnverified)
		}
	}
	valid := true
	out := resourceTag.ReplaceAllStringFunc(text, func(tag string) string {
		n, err := strconv.Atoi(tag[3 : len(tag)-2])
		url := b.links[fmt.Sprintf("link:%d", n-1)]
		if err != nil || n < 1 || n > len(b.linkTitles) || url == "" || !slices.ContainsFunc(evidence, func(s string) bool { return strings.Contains(s, tag) }) {
			valid = false
			return ""
		}
		return " " + url + " "
	})
	if !valid || strings.Contains(out, "[[L") {
		return "", fmt.Errorf("%w: unknown manual resource", ErrUnverified)
	}
	return out, nil
}

func (b *Handbook) directoryAnswer(text string, evidence []string) (string, error) {
	if _, err := b.renderResources(text, evidence); err != nil {
		return "", err
	}
	var lines []string
	for _, tag := range resourceTag.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(tag[1])
		line := b.linkTitles[n-1] + " " + b.links[fmt.Sprintf("link:%d", n-1)]
		if !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 || len(lines) > 5 {
		return "", ErrUnverified
	}
	return strings.Join(lines, "\n") + "\n〔" + b.ProductID + " · 资料入口〕", nil
}
