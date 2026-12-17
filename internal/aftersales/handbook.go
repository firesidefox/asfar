package aftersales

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/Tencent/WeKnora/internal/types"
)

// Handbook enables synthesis from one explicitly selected, immutable manual.
// The caller owns the authorised text and its revision. A normal KB binding
// alone does not opt an agent in to full-text access or generated answers.
type Handbook struct {
	ProductID, KBID, Revision string
	Index                     *retrieval.PassageIndex
	links                     map[string]string
	directory                 *retrieval.PassageIndex
	library                   *retrieval.Library
	guide                     string
	linkTitles                []string
}

// ManualLink is an operator-selected delivery resource. The model sees
// the description and an opaque citation, never the delivery address.
type ManualLink struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Text  string `json:"text"`
}

func (b Handbook) WithLinks(links []ManualLink) (*Handbook, error) {
	if b.library != nil {
		return nil, ErrInput
	}
	b.linkTitles = nil
	b.links = map[string]string{}
	var entries []retrieval.Passage
	for i, l := range links {
		u, err := url.Parse(l.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
			strings.ContainsAny(l.URL, "@\n\r\t ") || l.Title == "" || privacy.Text(l.Title) != l.Title ||
			(u.RawQuery != "" && u.RawQuery != "utm_scene=team_space") {
			return nil, ErrInput
		}
		key := fmt.Sprintf("link:%d", i)
		b.links[key] = l.URL
		if strings.Contains(l.Title, "[[L") || strings.ContainsAny(l.Title, "\r\n〔〕@") {
			return nil, ErrInput
		}
		b.linkTitles = append(b.linkTitles, l.Title)
		entries = append(entries, retrieval.Passage{ID: key, Title: l.Title, Text: privacy.Text(l.Text)})
	}
	raw, _ := json.Marshal(links)
	b.Revision += fmt.Sprintf("/%x", sha256.Sum256(raw))
	b.directory = retrieval.NewPassageIndex(entries)
	return &b, nil
}

type manualSection struct {
	ID         string `json:"evidence_id"`
	DocumentID string `json:"document_id,omitempty"`
	Title      string `json:"title"`
	Text       string `json:"passage"`
	HasLink    bool   `json:"has_link,omitempty"`
	link       string
}

func (tools *turnTools) manualSearch(q retrieval.Query) []manualSection {
	b := tools.service.cfg.Handbook
	if b == nil || q.Purpose != "answer" || q.ProductID != b.ProductID || !slices.Contains(q.AllowedKBs, b.KBID) {
		return nil
	}
	queries := []string{q.Query}
	// An explicit lookup should be able to leave the original topic.
	// Otherwise a query rewrite returns the same preloaded hits again.
	if !tools.called {
		queries = append(queries, q.OriginalQuestion, strings.Join(tools.answers, " "))
	}
	hits := b.Index.Search(queries, 6)
	// In file mode all links go through the same read_file and directory
	// checks, even when another tool is used to search the manual.
	if !tools.libraryReady {
		hits = append(hits, b.directory.Search(queries, 2)...)
	}
	return tools.registerSections(hits)
}

func (tools *turnTools) registerSections(hits []retrieval.Passage) []manualSection {
	b := tools.service.cfg.Handbook
	if tools.manualRefs == nil {
		tools.manualRefs = map[string]manualSection{}
	}
	var out []manualSection
	for _, hit := range hits {
		ref, found := tools.manualRefs[hit.ID]
		if !found {
			link := b.links[hit.ID]
			ref = manualSection{ID: fmt.Sprintf("H%d", len(tools.manualRefs)+1), Title: hit.Title, Text: hit.Text, HasLink: link != "", link: link}
			_, before := b.Index.ReadAround(hit.ID, "previous")
			_, after := b.Index.ReadAround(hit.ID, "next")
			if !ref.HasLink && (before || after) {
				ref.DocumentID = "manual:" + ref.ID
			}
			tools.manualRefs[hit.ID] = ref
		}
		out = append(out, ref)
	}
	return out
}

func (tools *turnTools) readManual(q retrieval.Query, id, direction string) ([]manualSection, bool) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	b := tools.service.cfg.Handbook
	if b == nil || id == "" || q.ProductID != b.ProductID || !slices.Contains(q.AllowedKBs, b.KBID) {
		return nil, false
	}
	for key, ref := range tools.manualRefs {
		if ref.DocumentID == id {
			if page, ok := b.Index.ReadAround(key, direction); ok {
				return tools.registerSections([]retrieval.Passage{page}), true
			}
			break
		}
	}
	return nil, false
}

var fabricatedReceipt = regexp.MustCompile(`(?:已经|已|正在)(?:为您|帮您)?(?:通知|转交|提交|登记|转研|联系研发|安排研发)|〔|〕| · 提交 |@`)
var certificateIssuer = regexp.MustCompile(`(?i)\bCA\b|签发|颁发机构`)
var diagnosisLabel = regexp.MustCompile(`(?:排查|核查|检查|定位|分析)(?:协议|浏览器|客户端|版本)?兼容性问题|兼容性故障的排查入口`)

var diagnosticTerms = strings.NewReplacer("兼容模式", "", "网络适配器", "", "联系技术支持", "")

var manualListPrefix = regexp.MustCompile(`^(?:[-*+]|[1-9][0-9]?[.)])[ \t]+`)
var manualInline = regexp.MustCompile(`\x60([^\x60\n]+)\x60|\*\*([^*\n]+)\*\*`)

// Ignore paired inline formatting without deleting the words inside it.
// Keep conditionals, punctuation, table cells and version numbers intact.
func inlineText(text string) string {
	if !strings.ContainsAny(text, "*`") {
		return text
	}
	return manualInline.ReplaceAllString(text, "$1$2")
}

func manualSentence(text string) string {
	return inlineText(manualListPrefix.ReplaceAllString(strings.TrimSpace(text), ""))
}

func claimContent(text string) string {
	return diagnosisLabel.ReplaceAllString(diagnosticTerms.Replace(inlineText(text)), "")
}

// A browser setting is not a compatibility decision. In contrast a
// certificate issuer may not even be in the local product catalog.
func (tools *turnTools) manualNeedsFact(current, draft string) bool {
	if len(tools.facts) != 0 {
		return true
	}
	text := claimContent(tools.question + "\n" + current + "\n" + draft)
	if strings.Contains(text, "兼容") {
		return true
	}
	if !claimText.MatchString(text) {
		return false
	}
	for _, o := range tools.site {
		if o.ProductID != "" && o.ProductID != tools.service.cfg.Handbook.ProductID {
			return true
		}
	}
	// A diagnosis can mention a CA and, in a separate step, explain how
	// to contact support. Only claims about the issuer need this check.
	for _, sentence := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。！？\n", r) }) {
		if certificateIssuer.MatchString(sentence) && claimText.MatchString(sentence) {
			return true
		}
	}
	return false
}

var releaseClaim = regexp.MustCompile(`(?i)兼容|适配|(?:已|现|开始|不再|正式|首次)支持|已(?:经)?(?:修复|解决)|已知缺陷|(?:版本|升级|[0-9]+\.[0-9]+)[^，。；！？\n]*(?:支持|可用|(?:可以?|能够?|无法|允许|禁止)[^，。；！？\n]*登录)|compatib|supported\b`)

var (
	errRestrictedManual = fmt.Errorf("%w: manual response contains restricted text", ErrUnverified)
	errManualRelease    = fmt.Errorf("%w: unverified release statement", ErrUnverified)
)

// Repair only a malformed draft, using the same turn's read-only results.
// Never repeat an action, reuse the draft or let the second call use tools.
func (tools *turnTools) needsManualRepair(p *modelInput, r codex.Result, err error) bool {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if tools.otherCall || len(tools.manualRefs) > 24 || len(r.Escalations) != 0 {
		return false
	}
	repair := errors.Is(err, codex.ErrResult)
	var reason error
	if len(tools.manualRefs) == 0 && !(tools.libraryReady && repair && !tools.called) {
		return false
	}
	if err == nil {
		for _, item := range r.AnswerItems {
			if item.Kind != "guidance" {
				continue
			}
			if tools.publishedReferences(item) {
				continue
			}
			if _, e := tools.manualAnswer(item); e != nil {
				repair, reason = true, e
			} else if tools.libraryReady && !tools.manualNeedsFact(p.Message, "") && tools.manualNeedsFact(p.Message, item.Text) {
				// A diagnosis may have introduced an unsolicited compatibility
				// verdict. Keep explicit compatibility requests on the fact path.
				repair, reason = true, errManualRelease
			}
		}
	}
	if !repair {
		return false
	}
	if tools.libraryReady {
		// Only fixed server text may explain a rejection. Do not feed the
		// rejected response, credentials or arbitrary error messages back.
		switch reason {
		case errRestrictedManual:
			p.RepairHint = "去掉敏感值、账号、密钥、网址、人员提及和操作回执。只说明必要的现场核对方法，不复述示例凭据。"
		case errManualRelease:
			p.RepairHint = "版本或兼容性表述未核实。保留已查明的现象、具体操作和验证方法，省略推测的支持范围及修复承诺。"
		default:
			p.RepairHint = "检查输出格式及引用。只用本轮正文的 H 编号，链接标记单独一行，正文不超过 3000 字。"
		}
	}
	p.IssueLookup = false
	p.History = slices.Clone(tools.history)
	for _, ref := range tools.manualRefs {
		if !slices.ContainsFunc(p.Manual, func(m manualSection) bool { return m.ID == ref.ID }) {
			p.Manual = append(p.Manual, ref)
		}
	}
	slices.SortStableFunc(p.Manual, func(a, b manualSection) int {
		if len(a.ID) != len(b.ID) {
			return len(a.ID) - len(b.ID)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return true
}

func (tools *turnTools) publishedReferences(item codex.AnswerItem) bool {
	for _, id := range item.EvidenceIDs {
		if _, ok := tools.evidence[id]; !ok {
			return false
		}
	}
	return len(item.EvidenceIDs) > 0
}

// Only explicitly provisioned manual references can authorize a synthesis.
// Regular publications, source locations and compatibility facts retain
// their existing, separate rendering paths.
func (tools *turnTools) manualAnswer(item codex.AnswerItem) (string, error) {
	text := strings.TrimSpace(item.Text)
	if len(item.EvidenceIDs) == 0 || len(tools.manualRefs) == 0 || text == "" || utf8.RuneCountInString(text) > 3000 {
		return "", fmt.Errorf("%w: invalid manual response shape", ErrUnverified)
	}
	if fabricatedReceipt.MatchString(text) || privacy.ManualText(text) != text {
		return "", errRestrictedManual
	}
	var names []string
	var evidence []string
	var linkEvidence []string
	directoryOnly := tools.libraryReady
	var links []string
	for _, id := range item.EvidenceIDs {
		var title string
		for key, s := range tools.manualRefs {
			if s.ID == id {
				title = s.Title
				directoryOnly = directoryOnly && strings.HasPrefix(key, "file:"+resourceIndex+":")
				evidence = append(evidence, s.Text)
				if strings.HasPrefix(key, "file:") {
					linkEvidence = append(linkEvidence, s.Text)
				}
				if s.HasLink && !slices.Contains(links, s.link) {
					links = append(links, s.link)
				}
				break
			}
		}
		if title == "" {
			return "", fmt.Errorf("%w: unknown manual citation", ErrUnverified)
		}
		if !slices.Contains(names, title) {
			names = append(names, title)
		}
	}
	if directoryOnly {
		// A directory can substantiate a title and a link, not instructions.
		return tools.service.cfg.Handbook.directoryAnswer(text, linkEvidence)
	}
	// A paraphrase must not create a release commitment. Require the
	// complete sentence from a cited passage, including any conditions.
	for _, sentence := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。！？\n", r) }) {
		if !releaseClaim.MatchString(claimContent(sentence)) {
			continue
		}
		quote := manualSentence(sentence)
		if strings.Contains(quote, types.RedactedMemoryPlaceholder) || !slices.ContainsFunc(evidence, func(raw string) bool {
			// Keep question marks. A heading that asks about a release
			// cannot substantiate the corresponding declarative answer.
			return slices.ContainsFunc(strings.FieldsFunc(raw, func(r rune) bool { return strings.ContainsRune("。！\n", r) }), func(line string) bool {
				return manualSentence(line) == quote
			})
		}) {
			return "", errManualRelease
		}
	}
	if tools.libraryReady {
		expanded, err := tools.service.cfg.Handbook.renderResources(text, linkEvidence)
		if err != nil {
			return "", err
		}
		text = expanded
	}
	if len(links) > 0 {
		text += "\n" + strings.Join(links, "\n")
	}
	return text + "〔" + tools.service.cfg.Handbook.ProductID + " · " + strings.Join(names, "、") + "〕", nil
}
