package aftersales

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

var (
	menuStatement = regexp.MustCompile(`^(?:(系统管理员|sys)的)?(?:标准)?(?:入口|菜单路径|路径)(?:是|为)([\p{Han}A-Za-z0-9_-]+(?:→[\p{Han}A-Za-z0-9_-]+)+)$`)
	menuLead      = regexp.MustCompile(`^(?:(系统管理员|sys)的?)?(?:进入|(?:标准)?(?:入口|菜单路径|路径)(?:是|为|[:：])?)?$`)
	menuTail      = regexp.MustCompile(`^(?:（/[A-Za-z0-9_./-]+）)?(?:(?:核对|查看)[\p{Han}A-Za-z0-9]{1,24}|及[\p{Han}]{1,24}入口)?$`)
	menuQualifier = regexp.MustCompile(`不|未|没|无|非|否|禁|勿|错误|仅|若|如果|条件|关闭|隐藏|停用|移除|取消|废弃`)
	menuSuffix    = regexp.MustCompile(`^(?:→[\p{Han}A-Za-z0-9_-]+)+$`)
	menuChild     = regexp.MustCompile(`[「“]([^「」“”\n]+→[^「」“”\n]+)[」”](?:下的?|中的?|里的?|的)[「“]([^「」“”\n]+)[」”](?:页|选项卡|菜单|子项)`)
	menuCause     = regexp.MustCompile(`唯一的?(?:根因|原因)|(?:一定|必然|肯定|只能)是[^，,。；;！？\n]{0,16}开关(?:被|已|被人)?关闭|` +
		`(?:说明|表明|证明|就是)(?:被路由守卫拦截|菜单在渲染层被隐藏)|(?:^|[，,。；;])\s*(?:就)?是(?:前端)?路由(?:前置)?守卫(?:拒绝|拦截)`)
	menuCaution   = regexp.MustCompile(`(?:不能|不一定|无法|尚未|并非|不是|不代表|未必|是否|不可)[^，,。；;！？\n]{0,12}$`)
	menuLocation  = regexp.MustCompile(`(?:入口|菜单)(?:在)?(?:哪[里儿]?|什么位置|怎么找)[？?。]?$|(?:找不到|看不到|没看到).{1,24}(?:菜单|入口)[。？?]?$`)
	askMenuChange = regexp.MustCompile(`(?:如何|怎样|怎么|请(?:帮我)?|需要)(?:将其|把它)?(?:开启|关闭|启用|停用|修改|保存|发布|设置)`)
	menuChange    = regexp.MustCompile(`保存(?:并|后|再)?发布|保存|发布配置|勾选|修改(?:配置|权限|开关)|改(?:为|成)|设为|置为|切换到(?:开启|关闭)|` +
		`开启(?:该|此|这个)?开关|打开(?:(?:该|此|这个)开关|[「“]启用)|把[^，,。；;！？\n]{0,12}开关打开|(?:请|建议|直接|尝试|点击|先|再)(?:将其)?[「“]?(?:开启|关闭|启用|停用|发布)`)
	menuWarning    = regexp.MustCompile(`(?:不要|无需|不用|不需要|不建议|不应|不能|禁止|切勿|勿|不必|不)(?:保存|改动|修改|开启|关闭)?(?:或|和|、)?(?:直接|点击|按下)?[「“]?$`)
	menuAttachment = regexp.MustCompile(`^(?:一张|一份)?(?:脱敏(?:后|的)?)?(?:截图|提示|输出|日志|证据|记录)`)
	oemRoute       = regexp.MustCompile(`/system/oem[a-zA-Z0-9/_?&=#%.-]*`)
	switchState    = regexp.MustCompile(`^开关(?:(?:已(?:经)?|是)?(?:开启|打开|关闭)了?|是?[开关]着的?|读取失败)$`)
	switchEnabled  = regexp.MustCompile(`(?:(?:开启|打开)了?|开着的?|=\s*true)$`)
	switchValue    = regexp.MustCompile(`^([a-z][A-Za-z0-9]{1,40})\s*=\s*(?:true|false)$`)
	switchLabel    = regexp.MustCompile(`启用([\p{Han}]{2,24})[”」]?（([a-z][A-Za-z0-9]{1,40})）`)
	switchKeyFirst = regexp.MustCompile(`\b([a-z][A-Za-z0-9]{1,40})\s*[「“]启用([\p{Han}]{2,24})[」”]`)
	menuRoute      = regexp.MustCompile(`/[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)+`)
	appendToPage   = regexp.MustCompile(`在?(?:当前|现有)?(?:管理台|页面)地址后(?:直接)?拼接\s*/`)
	vagueRoute     = regexp.MustCompile(`(?:访问|打开|进入)(?:该|此|这个)路由(?:[，,。；;！？\n]|$)`)
	missingMenu    = regexp.MustCompile(`^(?:我)?(?:用|以)?(?:系统管理员|sys)(?:登录后?)?(?:没(?:有)?看到|看不到|找不到)[「“]?([\p{Han}]{2,24})(?:[」”](?:入口|菜单)?)?(?:[，,]它?在(?:什么位置|哪[里儿]?))?[。？?]?$`)
	visibilityRow  = regexp.MustCompile(`^\| *[0-9]+ *\| *([a-z][A-Za-z0-9]{1,40}) *\| *(启用[\p{Han}]{2,24}) *\| *(?:true|false) *\| *sys「([\p{Han}]+ *→ *([\p{Han}]+))」（/[A-Za-z0-9_/.-]+）(?:及[\p{Han}]{1,24}入口)? *\| *共有 *\|$`)
)

// Looking for a menu does not request a configuration change. Check each
// action separately so a warning cannot mask a later instruction.
func proposesMenuChange(text string) bool {
	text = strings.ReplaceAll(text, " ", "")
	for _, m := range menuChange.FindAllStringIndex(text, -1) {
		if menuWarning.MatchString(text[:m[0]]) {
			continue
		}
		action := text[m[0]:m[1]]
		if action == "保存" && menuAttachment.MatchString(text[m[1]:]) ||
			action == "勾选" && strings.HasSuffix(text[:m[0]], "是否") {
			continue
		}
		return true
	}
	return false
}

func (tools *turnTools) menuLocationOnly() bool {
	original := strings.ReplaceAll(tools.question, " ", "")
	return (missingMenu.MatchString(original) || menuLocation.MatchString(original)) &&
		!askMenuChange.MatchString(original) && !askMenuChange.MatchString(tools.message)
}

// A settings page and the feature that it controls can have different
// access rules. The next check must say which page to open.
func ambiguousMenuRoute(text string) bool {
	// Appending to the current page retains its old path or query.
	for _, loc := range appendToPage.FindAllStringIndex(text, -1) {
		if !menuWarning.MatchString(text[:loc[0]]) {
			return true
		}
	}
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
	if body, _, _ := strings.Cut(prev.LastGuidance, "〔"); strings.TrimSpace(body) == menuDenialPrompt {
		return denialNetworkReport(text)
	}
	_, state := menuSwitchReport(prev.Original, prev.LastGuidance, text)
	return state != "" || reportedMenuDenial(prev.Original, prev.LastGuidance, prev.Facts, text)
}

// The same field and label may be displayed in either order. Keep the
// uniqueness check across both forms, excluding source titles.
func switchLabels(body string) [][]string {
	// A bold sentence can contain a code-formatted field name. The
	// caller's first pass removed only the enclosing emphasis.
	body = inlineText(body)
	return switchLabel.FindAllStringSubmatch(switchKeyFirst.ReplaceAllString(body, "启用${2}（${1}）"), 2)
}

var menuSwitchSeparator = strings.NewReplacer(",", "，", "。", "，")

func menuSwitchReport(original, lastReply, text string) (string, string) {
	target := missingMenu.FindStringSubmatch(strings.ReplaceAll(original, " ", ""))
	if target == nil {
		return "", ""
	}
	body, _, _ := strings.Cut(lastReply, "〔")
	body = inlineText(body)
	if !strings.Contains(body, "启用"+target[1]) {
		return "", ""
	}
	state, rest, more := strings.Cut(menuSwitchSeparator.Replace(strings.TrimRight(text, "。！!")), "，")
	if !switchState.MatchString(state) {
		// Only the exact label or field paired with this menu in the
		// delivered reply can identify a named switch.
		labels := switchLabels(body)
		if len(labels) != 1 || !strings.HasPrefix(labels[0][1], target[1]) {
			return "", ""
		}
		if value := switchValue.FindStringSubmatch(state); value != nil {
			if value[1] != labels[0][2] {
				return "", ""
			}
		} else {
			label := "启用" + labels[0][1]
			for _, prefix := range []string{"“" + label + "”", "「" + label + "」", label} {
				suffix, ok := strings.CutPrefix(state, prefix)
				if !ok {
					continue
				}
				suffix = strings.TrimPrefix(suffix, "开关")
				// An unquoted label begins with an imperative (启用).
				// Require an explicit observation, not an instruction.
				if prefix == label && !strings.HasPrefix(suffix, "已") {
					return "", ""
				}
				state = "开关" + suffix
				break
			}
			if !switchState.MatchString(state) {
				return "", ""
			}
		}
	}
	feedback := menuFeedback.FindStringSubmatch(strings.TrimSpace(rest))
	if more && (feedback == nil || feedback[1] != "" || feedback[2] != target[1]) {
		return "", ""
	}
	return target[1], state
}

func (tools *turnTools) missingMenuName() string {
	target := missingMenu.FindStringSubmatch(strings.ReplaceAll(tools.question, " ", ""))
	if target == nil {
		return ""
	}
	if tools.message != tools.question && !sysMenuReport(tools.message, target[1]) {
		return ""
	}
	return target[1]
}

func sysMenuReport(message, name string) bool {
	rest := strings.Trim(menuVersionField.ReplaceAllString(message, ""), " ，,。；;！!\t\r\n")
	feedback := menuFeedback.FindStringSubmatch(rest)
	return feedback != nil && feedback[1] == "sys" && feedback[2] == name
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

const customFunctionsRoute = "/system/oem?tab=customFunctions"

// The switch and the page used to inspect it have separate role rules.
// Require the tab and a matching visibility row in the same cited matrix.
func (tools *turnTools) menuTab(ids []string) string {
	name := tools.missingMenuName()
	product, scope := tools.menuScope()
	if name == "" || product != "nsag" {
		return ""
	}
	var doc, tab string
	for _, id := range ids {
		e := tools.evidence[id].item
		if !e.Readable || e.ApplicableTo != scope || e.DocumentID == "" {
			continue
		}
		for _, line := range strings.Split(inlineText(e.Excerpt), "\n") {
			if matchingMenuRow(line, name) != nil && !menuQualifier.MatchString(line) {
				if doc != "" && doc != e.DocumentID {
					return ""
				}
				doc = e.DocumentID
			}
			if strings.HasPrefix(line, "| /system/oem | 高级配置 | requiresAuth: true；[admin, sys] | 支持 ?tab=<TabName> |") &&
				strings.Contains(line, "customFunctions（自定义功能开关）") && strings.Contains(line, "须拼到当前实例管理协议+主机+端口") {
				if tab != "" && tools.evidence[tab].item.DocumentID != e.DocumentID {
					return ""
				}
				tab = id
			}
		}
	}
	if tab != "" && doc != "" && doc == tools.evidence[tab].item.DocumentID {
		return tab
	}
	return ""
}

func (tools *turnTools) menuCheck(ids []string) string {
	return tools.menuVisibilityCheck(ids, tools.missingMenuName(), nil)
}

// Keep the same switch label and key for an accepted draft and a repair.
// A short answer to either must resolve to the same menu on the same device.
func (tools *turnTools) menuFollowup(p modelInput, ids []string) string {
	if p.Previous == nil || len(p.Images) != 0 || tools.message == tools.question ||
		!tools.singleCurrentNSAG() || tools.site[0].VersionStatus != "confirmed" || tools.site[0].Version == "" {
		return ""
	}
	if strings.Contains(tools.message, "回传") {
		return tools.menuDenialCheck(p, ids)
	}
	if checked := tools.enabledMenuCheck(p, ids); checked != "" {
		return checked
	}
	name := tools.missingMenuName()
	if name == "" || tools.skipRecovery(p) {
		return ""
	}
	// The draft may cite a subpage and omit the visibility row opened in
	// this turn. Check that row independently for the same object. Keep
	// the selected passages in scope so conflicting paths still fail.
	o := tools.site[0]
	checkIDs := slices.Clip(ids)
	for id, c := range tools.evidence {
		if !c.original || c.object != o.ObjectRef || c.role != "current" || c.item.ApplicableTo != o.Version ||
			!approvedNSAGDocument(c.product, &c.item) || slices.Contains(ids, id) {
			continue
		}
		for _, line := range strings.Split(inlineText(c.item.Excerpt), "\n") {
			if matchingMenuRow(line, name) != nil {
				checkIDs = append(checkIDs, id)
				break
			}
		}
	}
	return tools.menuVisibilityCheck(checkIDs, name, nil)
}

// Use the user's observation only for the one switch named in the
// delivered reply. A default in the matrix is never an observed state.
func (tools *turnTools) enabledMenuReport(p modelInput) (string, []string) {
	if p.Previous == nil || len(p.Previous.Facts) == 0 || p.LastReply == "" || len(p.Images) != 0 || !tools.singleCurrentNSAG() ||
		tools.site[0].VersionStatus != "confirmed" || tools.site[0].Version == "" {
		return "", nil
	}
	name, state := menuSwitchReport(tools.question, p.LastReply, strings.TrimSpace(tools.message))
	body, _, _ := strings.Cut(p.LastReply, "〔")
	labels := switchLabels(inlineText(body))
	if !switchEnabled.MatchString(state) || len(labels) != 1 || !sysMenuReport(p.Previous.Facts[len(p.Previous.Facts)-1], name) {
		return "", nil
	}
	return name, labels[0]
}

func (tools *turnTools) enabledMenuCheck(p modelInput, ids []string) string {
	name, label := tools.enabledMenuReport(p)
	return tools.menuVisibilityCheck(ids, name, label)
}

var observedForbidden = regexp.MustCompile(`(?:看到|显示|出现|报错?|提示|页面返回)(?:了|的是|为)?\s*[:：]?\s*403\b`)
var otherMenuScenario = regexp.MustCompile(`如果|假如|假设|要是|是否|另一台|其他设备|没|并非|未|不再`)
var denialDetails = regexp.MustCompile(`(?i)XHR|fetch|\bNetwork\b|HTTP|F12|网络面板|开发者工具|请求|响应|接口|状态码|日志|地址栏|/403|跳转|改权限|修改|切换`)

// A short follow-up may mention only the menu and its visible status.
// Neither an HTTP status alone nor a hypothetical opens a previous case.
func reportedMenuDenial(original, reply string, facts []string, text string) bool {
	if len(facts) == 0 || deviceLabel.MatchString(text) || !observedForbidden.MatchString(text) {
		return false
	}
	before, _, _ := strings.Cut(text, "403")
	name, state := menuSwitchReport(original, reply, facts[len(facts)-1])
	return name != "" && switchEnabled.MatchString(state) && strings.Contains(before, name) && !otherMenuScenario.MatchString(before)
}

// A visible error page and an HTTP response are different observations.
// Once the operator supplies network details, let the agent interpret them.
func (tools *turnTools) pageDenialOnly(p modelInput) bool {
	if tools.consoleDenial {
		return true
	}
	return p.Previous != nil && len(p.Images) == 0 && !tools.skipRecovery(p) && tools.singleCurrentNSAG() &&
		tools.site[0].VersionStatus == "confirmed" && tools.site[0].Version != "" &&
		!denialDetails.MatchString(tools.message) && reportedMenuDenial(tools.question, p.LastReply, p.Previous.Facts, tools.message)
}

func hasDenialRoute(text string) bool {
	for line := range strings.SplitSeq(inlineText(text), "\n") {
		if strings.Contains(line, "no-permission") && strings.Contains(line, "（/403）") {
			return true
		}
	}
	return false
}

const menuDenialPrompt = "**仅凭看到 403，还不能确定是账号权限问题。**\n\n" +
	"请在同一登录会话打开浏览器开发者工具的「网络」面板，保留记录，再打开一次原入口。先不改权限或开关。\n\n" +
	"1. 若只是页面跳转到无权限页（/403），请记录跳转前后的脱敏路径。\n" +
	"2. 若有具体请求返回 403，请记录该请求的脱敏路径、请求方法、类型和响应状态码。没有对应记录时，只说明页面现象。\n\n" +
	"请一并回传发生时间。去掉查询参数，不要发送凭据或完整请求头。"

// The route must be in the selected original itself.
func (tools *turnTools) menuDenialCheck(p modelInput, ids []string) string {
	if !tools.pageDenialOnly(p) {
		return ""
	}
	o := tools.site[0]
	for _, id := range ids {
		c := tools.evidence[id]
		if !c.original || !approvedNSAGDocument(c.product, &c.item) || c.role != "current" ||
			c.object != o.ObjectRef || c.item.ApplicableTo != o.Version {
			continue
		}
		if hasDenialRoute(c.item.Excerpt) {
			check := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{id}, Text: menuDenialPrompt}
			if body, _ := tools.publishedGuidance(check); body != "" {
				tools.citations("menu_check", "accepted", time.Time{}, check.EvidenceIDs)
				return body
			}
		}
	}
	return ""
}

// A configured group's sole product can scope the standard menu location,
// never a device, release or switch value. A version report must refer to
// that same menu and role before a version-specific lookup is allowed.
func (tools *turnTools) groupMenu(p modelInput) (name string, display bool) {
	if !tools.service.cfg.ConfiguredGroupsOnly || len(p.Defaults) != 1 || p.Defaults[0] != "nsag" ||
		tools.skipRecovery(p) || tools.probe != unspecified || !p.onlyProduct("nsag", tools.question) {
		return "", false
	}
	// Only the first display-only reply to a delivered menu location.
	// Look up how to verify the version without selecting one from the label.
	if p.Previous != nil && len(p.Previous.Facts) == 0 && len(tools.site) == 0 && tools.simpleMenuDisplay() {
		return "", true
	}
	if p.Previous == nil && len(tools.site) == 0 || p.Previous != nil && tools.singleCurrentNSAG() &&
		tools.site[0].VersionStatus == "confirmed" && tools.site[0].Version != "" {
		return tools.missingMenuName(), false
	}
	return "", false
}

// Verify a menu, switch or denial page against this turn's publication.
// Keep failed lookups out of the subsequent model's citation pool.
func (tools *turnTools) confirmMenuSwitch(ctx context.Context, p modelInput) string {
	name, label := tools.enabledMenuReport(p)
	s := tools.service
	denial := tools.pageDenialOnly(p)
	var display bool
	if name == "" && !denial {
		name, display = tools.groupMenu(p)
	}
	if (name == "" && !denial && !display) || s.cfg.Knowledge == nil || !s.publicationCurrent(ctx) {
		return ""
	}
	query := "no-permission /403 无权限 跳转"
	if display {
		query = displayVersionQuery
	} else if label != nil {
		query = "启用" + label[1] + " " + label[2]
	} else if !denial {
		query = "启用" + name + " sys"
	}
	site, err := tools.site.Resolve(catalog.Selection{ProductID: "nsag"})
	if err != nil {
		return ""
	}
	q := tools.knowledgeQuery(site, "answer", query)
	start := time.Now()
	result, err := s.cfg.Knowledge.Search(ctx, q)
	if err != nil || result.Status != "ok" || result.Verification != "clear" {
		return ""
	}
	tools.documentsRead("retrieval", "ok", start, result.Evidence, len(result.Leads), 0)
	var hit retrieval.Evidence
	for _, candidate := range result.Evidence {
		if !approvedNSAGDocument(q.ProductID, &candidate) || candidate.ApplicableTo != cmp.Or(q.Version, "all") {
			continue
		}
		if denial || display {
			if denial && hasDenialRoute(candidate.Excerpt) || display && displayVersionMethod(inlineText(candidate.Excerpt)) {
				hit = candidate
				break
			}
			continue
		}
		for _, line := range strings.Split(inlineText(candidate.Excerpt), "\n") {
			if row := matchingMenuRow(line, name); row != nil {
				if hit.ID != "" || menuQualifier.MatchString(line) || label != nil && (row[1] != label[2] || row[2] != "启用"+label[1]) {
					return ""
				}
				hit = candidate
			}
		}
	}
	if hit.ID == "" || hit.MatchStart < 1 {
		return ""
	}
	start = time.Now()
	page, err := s.cfg.Knowledge.ReadGitDocument(ctx, q, hit.DocumentID, hit.MatchStart)
	if err != nil || len(page.Passages) == 0 || s.current(ctx, tools.turn) != nil || !s.publicationCurrent(ctx) {
		return ""
	}
	original := page.Passages[0]
	if original.ID != hit.ID || !approvedNSAGDocument(q.ProductID, &original) {
		return ""
	}
	tools.documentsRead("read_document", "ok", start, page.Passages[:1], 0, 0)
	check := turnTools{service: s, turn: tools.turn, question: tools.question, message: tools.message,
		answers: tools.answers, site: tools.site, evidence: make(map[string]citation), consoleDenial: tools.consoleDenial,
		displayProduct: tools.displayProduct}
	check.retainOriginal(q, &original)
	if display {
		return check.versionCheck([]string{original.ID})
	}
	if denial {
		return check.menuDenialCheck(p, []string{original.ID})
	}
	return check.menuVisibilityCheck([]string{original.ID}, name, label)
}

// Retain one unambiguous visibility row from the cited NSAG console
// matrix. Never use the rejected draft, another role or an inferred submenu.
func (tools *turnTools) menuVisibilityCheck(ids []string, name string, enabled []string) string {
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
			if enabled != nil {
				if c.object != tools.site[0].ObjectRef || row[1] != enabled[2] || row[2] != "启用"+enabled[1] {
					return ""
				}
				check = codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{id},
					Text: "**你反馈“" + row[2] + "”（" + row[1] + "）已开启。**\n\n请在这台 " + scope +
						" 设备的当前 sys 会话中，只读核对「" + row[3] + "」的菜单权限和实际显示的菜单项。" +
						"若仍看不到入口，请回传脱敏后的菜单列表和权限差异，先保留当前配置。"}
				continue
			}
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
	if check.Text == "" || !verifiedMenuPath(path, true, passages, true) {
		return ""
	}
	if enabled == nil {
		if tab := tools.menuTab(ids); tab != "" {
			check.Text += "\n\n保留当前管理台的协议、主机和端口，将路径和查询参数替换为 `" + customFunctionsRoute + "`，只查看“自定义功能开关”，不保存。"
			if tab != check.EvidenceIDs[0] {
				check.EvidenceIDs = append(check.EvidenceIDs, tab)
			}
		}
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
	return verifiedMenuPath(match[2], match[1] != "", passages, false)
}

func verifiedMenuPath(path string, requireRole bool, passages []string, visibilityOnly bool) bool {
	quoted := []string{"「" + path + "」", "“" + path + "”"}
	found := false
	for _, passage := range passages {
		text := strings.ReplaceAll(strings.ReplaceAll(inlineText(passage), " ", ""), "->", "→")
		for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '。' || r == '\n' }) {
			if !strings.Contains(line, path) {
				continue
			}
			// A restriction on using a subpage does not change its parent's
			// visibility row. Never apply this exception to model prose.
			if visibilityOnly && quotedMenuChild(line, path) {
				continue
			}
			if menuQualifier.MatchString(line) {
				return false
			}
			// A child breadcrumb is neither a contradiction nor evidence
			// for its parent. Manuals also quote these paths in prose.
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

func quotedMenuChild(line, path string) bool {
	if strings.Count(line, path) != 1 {
		return false
	}
	for _, pair := range [][2]string{{"「", "」"}, {"“", "”"}} {
		before, rest, ok := strings.Cut(line, pair[0]+path)
		if !ok {
			continue
		}
		suffix, after, closed := strings.Cut(rest, pair[1])
		return closed && menuSuffix.MatchString(suffix) && !strings.Contains(before+after, "→")
	}
	return false
}
