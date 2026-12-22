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

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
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
var diagnosisLabel = regexp.MustCompile(`(?:排查|核查|检查|定位|分析|调查|核对)(?:协议|浏览器|客户端|版本|签名|算法)?兼容性(?:问题|原理|([，。；、\n])|$)|兼容性故障的排查入口|\bcompatible_with_[a-z0-9_]+\b`)

// Only a reported suspicion or a verification step in the user's words
// can be set aside. Never apply this expression to the assistant's answer.
var reportedCheck = regexp.MustCompile(`(?:怀疑|疑似|猜测|担心)[^，。；！？\n]{0,24}不兼容|(?:定制|升级|版本)兼容性?(?:确认|评估|检查|测试)`)
var diagnosticStep = regexp.MustCompile(`^(?:请|建议)?(?:先|优先)?(?:在[^，。；！？\n]{1,20}中)?(?:检查|排查|核对|查看|对比|确认|收集|记录|保留)`)

var diagnosticTerms = strings.NewReplacer("兼容模式", "", "网络适配器", "", "联系技术支持", "", "售后支持团队", "", "技术支持团队", "", "高可用部署", "", "高可用集群", "")

// A lone ">" can be a version bound. Only strip it before a list marker.
var manualListPrefix = regexp.MustCompile(`^(?:>[ \t]+)?(?:[-*+]|[1-9][0-9]?[.)])[ \t]+`)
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
	return manualListPrefix.ReplaceAllString(strings.TrimSpace(text), "")
}

func claimContent(text string) string {
	return diagnosisLabel.ReplaceAllString(diagnosticTerms.Replace(inlineText(text)), "$1")
}

// A browser setting is not a compatibility decision. In contrast a
// certificate issuer may not even be in the local product catalog.
func (tools *turnTools) manualNeedsFact(current, draft string) bool {
	if len(tools.facts) != 0 {
		return true
	}
	question := claimContent(tools.question + "\n" + current)
	answer := claimContent(draft)
	crossProduct := false
	for _, o := range tools.site {
		if o.ProductID != "" && o.ProductID != tools.service.cfg.Handbook.ProductID {
			crossProduct = true
			break
		}
	}
	// Keep the full context for issuer questions, product pairs, verdicts
	// and short replies such as "可以". Only independent checks qualify.
	if tools.libraryReady && !crossProduct && !certificateIssuer.MatchString(question) &&
		(answer == "" || diagnosticStep.MatchString(manualSentence(answer)) && !claimText.MatchString(answer)) {
		question = reportedCheck.ReplaceAllString(question, "")
	}
	text := question + "\n" + answer
	if strings.Contains(text, "兼容") {
		return true
	}
	if !claimText.MatchString(text) {
		return false
	}
	if crossProduct {
		return true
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

func restrictedManualHint(text string) string {
	// There is one retry. Report all applicable categories in that call,
	// using only fixed text, even when the first match is a receipt.
	var hints []string
	if fabricatedReceipt.MatchString(text) {
		hints = append(hints, "去掉人员提及、@、自写的来源标记和操作回执。只给交接建议，不声称已执行。")
	}
	if manualURL.MatchString(text) {
		hints = append(hints, "示例、命令和日志也不能写完整网址。保留完整域名、端口与必要路径，协议名称分开写，去掉查询串。资料链接只用已读原文中的标记。")
	}
	if len(hints) == 0 || privacy.ManualText(text) != text {
		hints = append(hints, "省略所有敏感值和赋值示例。不要写账号值、IP 地址、Cookie 等。节点用角色指代。")
		if strings.Contains(text, "密码") || strings.Contains(text, "口令") || strings.Contains(text, "密钥") || strings.Contains(text, "秘钥") {
			hints = append(hints, "凭据名紧接文字也会被隐去。按语义改用“登录凭据”“解密凭据”“私钥文件”等称呼。保留实际菜单、设备名、错误码和只读核对方法。")
		}
	}
	return strings.Join(hints, "")
}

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
	var restrictedHint string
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
				if e == errRestrictedManual {
					restrictedHint = restrictedManualHint(item.Text)
				}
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
			p.RepairHint = restrictedHint
		case errManualRelease:
			p.RepairHint = "版本或兼容性结论未核实。若有充分依据，将对应完整原句逐字摘录并单独成行，保留所有条件，不加前缀。否则只写已查明的机制、限制、配置步骤和验证方法。用户提出猜测时，从检查步骤开始，不重复猜测。历史工单只写编号、当时做法和观察结果。"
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
				evidence = append(evidence, inlineText(s.Text))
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
	if tools.libraryReady {
		text = tools.service.cfg.Handbook.completeReference(text, linkEvidence)
	}
	if directoryOnly {
		// A directory can substantiate a title and a link, not instructions.
		return tools.service.cfg.Handbook.directoryAnswer(text, linkEvidence)
	}
	// A paraphrase must not create a release commitment. Require the
	// complete sentence from a cited passage, including any conditions.
	// Normalize emphasis before splitting. In **claim。** the closing
	// delimiter belongs to the same span as the opening one.
	for _, sentence := range strings.FieldsFunc(inlineText(text), func(r rune) bool { return strings.ContainsRune("。！？\n", r) }) {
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
