package aftersales

import (
	"cmp"
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
)

var (
	menuStatement = regexp.MustCompile(`^(?:(系统管理员|sys)的)?(?:标准)?(?:入口|菜单路径|路径)(?:是|为)([\p{Han}A-Za-z0-9_-]+(?:→[\p{Han}A-Za-z0-9_-]+)+)$`)
	menuLead      = regexp.MustCompile(`^(?:(系统管理员|sys)的?)?(?:进入|(?:标准)?(?:入口|菜单路径|路径)(?:是|为|[:：])?)?$`)
	menuTail      = regexp.MustCompile(`^(?:（/[A-Za-z0-9_./-]+）)?(?:(?:核对|查看)[\p{Han}A-Za-z0-9]{1,24}|及[\p{Han}]{1,24}入口)?$`)
	menuQualifier = regexp.MustCompile(`不|未|没|无|非|否|禁|勿|错误|仅|若|如果|条件|关闭|隐藏|停用|移除|取消|废弃`)
	menuSuffix    = regexp.MustCompile(`^(?:→[\p{Han}A-Za-z0-9_-]+)+$`)
	menuChild     = regexp.MustCompile(`[「“]([^「」“”\n]+→[^「」“”\n]+)[」”](?:下的?|中的?|里的?|的)[「“]([^「」“”\n]+)[」”](?:页|选项卡|菜单|子项)`)
	menuCause     = regexp.MustCompile(`唯一的?(?:根因|原因)|(?:一定|必然|肯定|只能)是[^，,。；;！？\n]{0,16}开关(?:被|已|被人)?关闭`)
	menuCaution   = regexp.MustCompile(`(?:不能|不一定|无法|尚未|并非|不是|不代表|未必|是否|不可)[^，,。；;！？\n]{0,12}$`)
	switchState   = regexp.MustCompile(`^开关(?:(?:已(?:经)?|是)?(?:开启|打开|关闭)|读取失败)$`)
	menuRoute     = regexp.MustCompile(`/[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)+`)
	vagueRoute    = regexp.MustCompile(`(?:访问|打开|进入)(?:该|此|这个)路由(?:[，,。；;！？\n]|$)`)
	missingMenu   = regexp.MustCompile(`^(?:我)?(?:用|以)?(?:系统管理员|sys)(?:登录后?)?(?:没(?:有)?看到|看不到|找不到)[「“]?([\p{Han}]{2,24})[」”]?(?:[，,]它?在(?:什么位置|哪里|哪儿))?[。？?]?$`)
	visibilityRow = regexp.MustCompile(`^\| *[0-9]+ *\| *([a-z][A-Za-z0-9]{1,40}) *\| *(启用[\p{Han}]{2,24}) *\| *(?:true|false) *\| *sys「([\p{Han}]+ *→ *([\p{Han}]+))」（/[A-Za-z0-9_/.-]+）(?:及[\p{Han}]{1,24}入口)? *\| *共有 *\|$`)
)

// A settings page and the feature that it controls can have different
// access rules. The next check must say which page to open.
func ambiguousMenuRoute(text string) bool {
	for _, loc := range vagueRoute.FindAllStringIndex(text, -1) {
		routes := menuRoute.FindAllString(text[:loc[0]], -1)
		for i := 1; i < len(routes); i++ {
			if routes[i] != routes[0] {
				return true
			}
		}
	}
	return false
}

// A visibility rule describes one reason a menu can be hidden. Even a
// confirmed switch value cannot exclude other causes on the device.
func unverifiedMenuCause(text string) bool {
	for _, m := range menuCause.FindAllStringIndex(text, -1) {
		if !strings.HasSuffix(text[:m[0]], "不") && !menuCaution.MatchString(text[:m[0]]) {
			return true
		}
	}
	return false
}

// A status report can refer to the control in the last reply, even if the
// user never mentioned it before. It does not establish a new device.
func (prev conversation) menuSwitchReply(text string) bool {
	if len(prev.Site) != 1 || !prev.LastComposed {
		return false
	}
	o := prev.Site[0]
	if o.ProductID != "nsag" || o.ObjectRef != "nsag-1" || catalog.Role(o.Role) != "current" ||
		o.Version == "" || o.VersionStatus != "confirmed" {
		return false
	}
	target := missingMenu.FindStringSubmatch(strings.ReplaceAll(prev.Original, " ", ""))
	if target == nil {
		return false
	}
	body, _, _ := strings.Cut(prev.LastGuidance, "〔")
	if !strings.Contains(inlineText(body), "启用"+target[1]) {
		return false
	}
	state, rest, more := strings.Cut(strings.ReplaceAll(strings.TrimRight(text, "。！!"), ",", "，"), "，")
	if !switchState.MatchString(state) {
		return false
	}
	feedback := menuFeedback.FindStringSubmatch(strings.TrimSpace(rest))
	return !more || feedback != nil && feedback[1] == "" && feedback[2] == target[1]
}

func (tools *turnTools) missingMenuName() string {
	target := missingMenu.FindStringSubmatch(strings.ReplaceAll(tools.question, " ", ""))
	if target == nil {
		return ""
	}
	if tools.message != tools.question {
		rest := strings.Trim(menuVersionField.ReplaceAllString(tools.message, ""), " ，,。；;！!\t\r\n")
		feedback := menuFeedback.FindStringSubmatch(rest)
		if feedback == nil || feedback[1] != "sys" || feedback[2] != target[1] {
			return ""
		}
	}
	return target[1]
}

func matchingMenuRow(line, name string) []string {
	row := visibilityRow.FindStringSubmatch(strings.TrimSpace(line))
	if row == nil || row[4] != name || !strings.Contains(row[2], name) {
		return nil
	}
	return row
}

// A role overview can outrank the switch table in the same document.
// Prefer an exact row before compaction, without granting a citation.
func (tools *turnTools) includeMenuRow(ctx context.Context, q retrieval.Query, r *retrieval.Result) {
	if q.ProductID != "nsag" || q.VersionRole != "current" || q.Purpose != "answer" || len(tools.site) > 1 ||
		tools.displayProduct != "" || tools.probe != unspecified || tools.service.cfg.Handbook != nil ||
		r.Status != "ok" || r.Verification != "clear" {
		return
	}
	name := tools.missingMenuName()
	if name == "" {
		return
	}
	for _, o := range tools.site {
		if o.ProductID != q.ProductID || o.ObjectRef != q.ObjectRef || o.Version != q.Version ||
			o.VersionStatus == "conflict" || o.Version != "" && o.VersionStatus != "confirmed" {
			return
		}
	}
	tools.includePassage(ctx, q, r, name, "menu_lookup", func(hits []retrieval.Evidence) *retrieval.Evidence {
		for i := range hits {
			h := &hits[i]
			if !h.Readable || h.SourceType != "document" || h.ReviewStatus != "approved" || h.ApplicableTo != cmp.Or(q.Version, "all") {
				continue
			}
			for _, line := range strings.Split(inlineText(h.Excerpt), "\n") {
				if matchingMenuRow(line, name) != nil && !menuQualifier.MatchString(line) {
					return h
				}
			}
		}
		return nil
	})
}

// Retain one unambiguous visibility row from the cited NSAG console
// matrix. A default is not an observation of this device. Never use the
// rejected draft, a role from a different row, or an inferred submenu.
func (tools *turnTools) menuCheck(ids []string) string {
	name := tools.missingMenuName()
	if name == "" {
		return ""
	}
	product, scope := tools.menuScope()
	if product != "nsag" {
		return ""
	}
	var check codex.AnswerItem
	var path string
	var passages []string
	for _, id := range ids {
		c := tools.evidence[id]
		if !c.item.Readable || c.item.ApplicableTo != scope {
			return ""
		}
		passages = append(passages, c.item.Excerpt)
		for _, line := range strings.Split(inlineText(c.item.Excerpt), "\n") {
			row := matchingMenuRow(line, name)
			if row == nil {
				continue
			}
			if check.Text != "" || menuQualifier.MatchString(line) {
				return ""
			}
			path = menuSpacing.Replace(row[3])
			prefix := "系统管理员（sys）的"
			if tools.message != tools.question {
				prefix = "已确认用 sys 登录，"
				if scope != "all" {
					prefix = "现场版本 " + scope + "，" + prefix
				}
			}
			check = codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{id},
				Text: "**" + prefix + "标准入口是「" + row[3] + "」。**\n\n请只读核对“" + row[2] + "”（" + row[1] +
					"）的实际状态。关闭时入口会隐藏。若已开启，请核对当前菜单权限，并反馈实际显示的菜单项。字段缺失或读取失败时请保留提示，不能据此判断开关状态。"}
		}
	}
	if check.Text == "" || !verifiedMenuPath(path, true, passages) {
		return ""
	}
	body, _ := tools.publishedGuidance(check)
	if body != "" {
		tools.citations("menu_check", "accepted", time.Time{}, check.EvidenceIDs)
	}
	return body
}

// “A → B”的“C”页 asserts a hierarchy just as “A → B → C” does.
// Finding both names in unrelated sections cannot establish that relation.
func verifiedMenuChildren(answer, source string) bool {
	for _, m := range menuChild.FindAllStringSubmatch(answer, -1) {
		if !strings.Contains(source, m[1]+"→"+m[2]) &&
			!strings.Contains(menuLabelFormat.Replace(source), menuLabelFormat.Replace(m[0])) {
			return false
		}
	}
	return true
}

// Only the introductory words may differ. Require one complete quoted
// path in a single affirmative sentence or table cell. Never splice levels
// or remove text from the draft to manufacture a match.
func verifiedMenuSentence(part string, passages []string) bool {
	match := menuStatement.FindStringSubmatch(part)
	if match == nil {
		return false
	}
	return verifiedMenuPath(match[2], match[1] != "", passages)
}

func verifiedMenuPath(path string, requireRole bool, passages []string) bool {
	quoted := []string{"「" + path + "」", "“" + path + "”"}
	found := false
	for _, passage := range passages {
		text := strings.ReplaceAll(strings.ReplaceAll(inlineText(passage), " ", ""), "->", "→")
		for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '。' || r == '\n' }) {
			if !strings.Contains(line, path) {
				continue
			}
			if menuQualifier.MatchString(line) {
				return false
			}
			// A bare breadcrumb leading further down the same path is
			// neither a contradiction nor evidence for the parent itself.
			if suffix, ok := strings.CutPrefix(line, path); ok && menuSuffix.MatchString(suffix) {
				continue
			}
			if strings.Count(line, "→") != strings.Count(path, "→") {
				return false
			}
			for _, cell := range strings.Split(line, "|") {
				for _, q := range quoted {
					before, after, ok := strings.Cut(cell, q)
					if !ok {
						continue
					}
					lead := menuLead.FindStringSubmatch(before)
					if lead == nil || requireRole && lead[1] == "" || !menuTail.MatchString(after) {
						return false
					}
					found = true
				}
			}
		}
	}
	return found
}
