package aftersales

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
)

var explicitPort = regexp.MustCompile(`\b([1-9][0-9]{0,4})[ \t]*端口|端口[ \t]*[：:]?[ \t]*([1-9][0-9]{0,4})\b`)
var standaloneNumber = regexp.MustCompile(`\b[0-9]+\b`)

// A missing container can be expected on another release. Neither that
// observation nor one successful login establishes overall service health.
var installVerdict = regexp.MustCompile(`(?:^|[，,。；;！\n])\s*(?:就|即|则)?(?:并非|不是|不属于|可以?排除)(?:(?:容器(?:挂了|异常|故障)[或和])?安装(?:异常|故障|问题)|(?:服务|组件|容器)?故障)(?:$|[，,。；;！\n])`)
var routeVerdict = regexp.MustCompile(`(?:(?:登录|访问|打开)(?:成功|正常)|(?:能够?|可以?|正常|成功)(?:正常|成功)?(?:打开|登录|访问)(?:管理页(?:面)?)?(?:并登录)?)` +
	`[，,。；;\s]*(?:(?:即|就|则|即可|就能|足以|可以)?(?:说明|证明|确认|表明|代表))?(?:整个|全部|所有)?` +
	`(?:管理面(?:链路|服务|(?:全部|所有)?路由)?|管理链路|管理路由)(?:即在|均在|都在|都|均|整体|全部|运行|是)?` +
	`(?:正常(?:工作|的)?|没(?:有)?问题|无异常)(?:$|[，,。；;！\n])`)

// A follow-up can report both a success and a failure on another path.
// Only use the single-request check when the user isolates the command.
func (tools *turnTools) commandOnlyFailure() bool {
	msg := strings.TrimSpace(tools.message)
	return strings.Contains(msg, "命令报错") && strings.Contains(msg, "正常") &&
		commandImpact.MatchString(msg) && commandFailure.MatchString(tools.question)
}

var allRoutesHealthy = regexp.MustCompile(`(?:^|[，,。；;！\n])\s*(?:因此|所以)?(?:全部|所有)管理面?路由(?:都|均)?正常`)
var scopedSuccess = regexp.MustCompile(`(?:只|仅)(?:能)?(?:说明|证明|代表|验证|确认|本次|这次|该次)[^，,。；;！？\n]{0,15}(?:请求|访问|登录)|(?:不能|不代表|无法|不足以)[^，,。；;！？\n]{0,15}(?:路由|管理面|其他请求)`)
var routeCheck = regexp.MustCompile(`(?:只读|核对|检查|查询)[^。；;！？\n]{0,30}路由|路由[^。；;！？\n]{0,30}(?:只读|核对|检查|查询)`)

// A documented listener is not evidence of public reachability or a
// successful management request. Keep explicit cautions and checks intact.
var listenerVerdict = regexp.MustCompile(`(?:监听|运行正常)[^；;。！？\n]{0,24}(?:则说明|即可证明|就能确认)(?:管理)?(?:网关|服务|接口)(?:并未异常|没有异常|运行正常|正常)`)
var exposureClaim = regexp.MustCompile(`(?:是|已|为|向公网|默认)对外开放|对外开放的|暴露在公网`)
var exposureCaution = regexp.MustCompile(`不能|无法|不足以|不应|禁止|不要|切勿|并非|是否|避免`)
var documentedListener = regexp.MustCompile(`(?:本机|通配监听)端口 ([1-9][0-9]{0,4})(?:[\s|]|$)`)

func listenerInference(body, reviewed string) bool {
	listeners := documentedListener.FindAllStringSubmatch(reviewed, -1)
	if len(listeners) == 0 {
		return false
	}
	if listenerVerdict.MatchString(body) {
		return true
	}
	for _, clause := range strings.FieldsFunc(body, func(r rune) bool { return strings.ContainsRune("，,。！？；;\n", r) }) {
		if !exposureClaim.MatchString(clause) || exposureCaution.MatchString(clause) {
			continue
		}
		for _, n := range standaloneNumber.FindAllString(clause, -1) {
			for _, listener := range listeners {
				if n == listener[1] {
					return true
				}
			}
		}
	}
	return false
}

func commandPort(message string) string {
	if !commandFailure.MatchString(message) || strings.Count(message, "端口") != 1 {
		return ""
	}
	text := concreteValue.ReplaceAllString(message, "…")
	m := explicitPort.FindStringSubmatch(text)
	// Skip ranges and lists instead of guessing which listener was meant.
	if m == nil || len(standaloneNumber.FindAllString(text, 2)) != 1 {
		return ""
	}
	port := m[1] + m[2]
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return ""
	}
	return port
}

func hasPortRow(e retrieval.Evidence, port string) bool {
	if port == "" || !e.Readable || e.SourceType != "document" || e.ReviewStatus != "approved" {
		return false
	}
	for line := range strings.SplitSeq(e.Excerpt, "\n") {
		row, ok := strings.CutPrefix(strings.TrimSpace(line), "|")
		column, _, end := strings.Cut(row, "|")
		column = strings.TrimSpace(column)
		if ok && end && (column == "本机端口 "+port || column == "通配监听端口 "+port) {
			return true
		}
	}
	return false
}

func portRow(hits []retrieval.Evidence, port string) *retrieval.Evidence {
	for i := range hits {
		if hasPortRow(hits[i], port) {
			return &hits[i]
		}
	}
	return nil
}

// Recover the explicit listener only for the same confirmed installation.
// An impact follow-up does not ask to repeat the previous command or table.
func (tools *turnTools) recoveryPort(first citation) string {
	if !tools.singleCurrentNSAG() {
		return ""
	}
	o := tools.site[0]
	if o.VersionStatus != "confirmed" || o.Version == "" || strings.HasSuffix(o.Version, ".x") ||
		first.product != o.ProductID || first.object != o.ObjectRef || first.role != "current" || first.item.ApplicableTo != o.Version {
		return ""
	}
	return commandPort(tools.message)
}

var containerExec = regexp.MustCompile(`(?i)\b(?:docker|podman|kubectl)[ \t]+exec[ \t]+` + listenerComponent + `(?:[^a-z0-9_.-]|$)`)

// A mention of a container is not a version boundary. Require a single
// release line that assigns it elsewhere and identifies the current owner.
func commandOwner(text, version, component string) string {
	for line := range strings.SplitSeq(text, "\n") {
		if !strings.Contains(line, "适用版本线") {
			continue
		}
		var named bool
		var current string
		for _, fact := range documentedOwner.FindAllStringSubmatch(inlineText(line), -1) {
			if strings.EqualFold(fact[5], component) {
				named = true
			} else if supportsListenerOwner(line, version, fact[5]) {
				if current != "" && !strings.EqualFold(current, fact[5]) {
					return ""
				}
				current = fact[5]
			}
		}
		if named && current != "" && !supportsListenerOwner(line, version, component) {
			return current
		}
	}
	return ""
}

func (tools *turnTools) failedContainer() string {
	if !tools.singleCurrentNSAG() || tools.site[0].VersionStatus != "confirmed" ||
		listenerRelease(tools.site[0].Version) == nil || strings.Contains(tools.message, "端口") {
		return ""
	}
	return failedContainerName(tools.message)
}

func failedContainerName(text string) string {
	cmd := containerExec.FindAllStringSubmatch(text, 2)
	if len(cmd) != 1 || !strings.Contains(commandFailure.FindString(text), cmd[0][0]) {
		return ""
	}
	return cmd[0][1]
}

func commandMatch(component string) func(retrieval.Query, *retrieval.Evidence) bool {
	return func(q retrieval.Query, h *retrieval.Evidence) bool {
		return approvedNSAGDocument(q.ProductID, h) && h.ApplicableTo == q.Version && h.MatchStart > 0 &&
			h.DocumentID != "" && commandOwner(h.Excerpt, q.Version, component) != ""
	}
}

const (
	commandImpactHint  = "本轮仅该命令报错。用本轮所引原文简述命令是否适用于实际组件。明确成功只说明本次请求正常，不能判定其他路由或整机状态。不要写“不是故障”。无需因为这条报错改动服务。若原问题查路由，只读核对对应组件、目标路由和该次请求结果。省略命令、端口列表和版本演进。"
	commandReleaseHint = "用户给出的版本是排查条件，不能当成已核实的实际安装版本。按原文说明这个版本标准部署使用的组件和原命令适用范围。缺少版本依据时请核实现有组件。原文写明新旧组件的分界时，用“截至…使用…，从…起使用…”分别写明两个边界，不断言现场版本，不自行推算。用“请核对”直接写只读动作，避免“可用”“支持”等措辞，不复制命令或原文里的比较符。"
)

// A failed command and an explicit management port can be resolved together
// when a single port search finds both the release rule and the listener table.
// Do not grant partial results or infer the owner from the table alone.
func (tools *turnTools) preloadCommand(ctx context.Context, p *modelInput) {
	if !tools.singleCurrentNSAG() || tools.service.cfg.Handbook != nil || p.Previous != nil && !tools.commandOnlyFailure() {
		return
	}
	o := tools.site[0]
	msg := tools.question
	port := commandPort(msg)
	if port == "" || o.VersionStatus != "confirmed" || listenerRelease(o.Version) == nil || !managementPortQuestion.MatchString(msg) {
		return
	}
	component := failedContainerName(msg)
	if component == "" {
		return
	}
	match := commandMatch(component)
	if p.Previous != nil {
		q := tools.knowledgeQuery(o, "answer", component+" 适用版本线")
		if tools.preloadOriginal(ctx, p, q, "command_version_lookup", match, "") != "" {
			p.DiagnosticFocus = commandImpactHint
		}
		return
	}
	q := tools.knowledgeQuery(o, "answer", port)
	s := tools.service
	if len(q.AllowedKBs) == 0 || !s.publicationCurrent(ctx) {
		return
	}
	start := time.Now()
	r, err := s.cfg.Knowledge.Search(ctx, q)
	if err != nil || r.Status != "ok" || r.Verification != "clear" || r.NoEligibleSources {
		return
	}
	row := portRow(r.Evidence, port)
	index := slices.IndexFunc(r.Evidence, func(h retrieval.Evidence) bool { return match(q, &h) })
	if row == nil || index < 0 || row.DocumentID == r.Evidence[index].DocumentID {
		return
	}
	hit := r.Evidence[index]
	tools.extraLookup.Do(func() {
		tools.documentsRead("retrieval", "ok", start, []retrieval.Evidence{hit, *row}, 0, 0)
		start = time.Now()
		page, err := s.cfg.Knowledge.ReadGitDocument(ctx, q, hit.DocumentID, hit.MatchStart)
		if err != nil || len(page.Passages) == 0 || page.Passages[0].ID != hit.ID || !match(q, &page.Passages[0]) {
			return
		}
		owner := commandOwner(page.Passages[0].Excerpt, q.Version, component)
		pair := tools.openManagementListeners(ctx, q, row, port, component, owner)
		if len(pair) != 2 || s.current(ctx, tools.turn) != nil || !s.publicationCurrent(ctx) {
			return
		}
		parts := append(page.Passages[:1:1], pair...)
		tools.documentsRead("read_document", "ok", start, parts, 0, 0)
		for _, e := range parts {
			tools.retainOriginal(q, &e)
			p.Manual = append(p.Manual, manualSection{ID: e.ID, DocumentID: e.DocumentID, Title: e.Title, Text: e.Excerpt})
		}
		tools.listenerPair = [2]string{p.Manual[1].ID, p.Manual[2].ID}
		p.DiagnosticFocus = "用一段 guidance 引用三段原文。" + commandReleaseHint +
			"分别写明本机管理端口与管理 HTTPS 入口的号码和用途。仅凭命令报错不能判断安装或服务状态。只读核对实际组件和路由。"
		tools.activity("command_version_lookup", "matched")
	})
}

// Render only adjacent, explicitly documented release bounds. Never
// calculate a missing endpoint or rewrite comparison operators in a draft.
func commandTransition(text, current, requested string) (string, string) {
	for line := range strings.SplitSeq(text, "\n") {
		if !strings.Contains(line, "适用版本线") {
			continue
		}
		var last, first string
		for _, fact := range documentedOwner.FindAllStringSubmatch(inlineText(line), -1) {
			switch {
			case strings.EqualFold(fact[5], current) && (fact[1] == "<=" || fact[1] == "≤" || fact[3] == "及以前"):
				if last != "" {
					return "", ""
				}
				last = fact[2]
			case strings.EqualFold(fact[5], requested) && (fact[4] != "" || fact[3] == "+" || fact[3] == "起"):
				if first == "" || slices.Compare(listenerRelease(fact[2]), listenerRelease(first)) < 0 {
					first = fact[2]
				}
			}
		}
		a, b := listenerRelease(last), listenerRelease(first)
		if a != nil && b != nil && slices.Equal(a[:3], b[:3]) && a[3]+1 == b[3] {
			return last, first
		}
	}
	return "", ""
}

var installQuestion = regexp.MustCompile(`(?:容器|安装)(?:挂了|异常|坏了|故障)|安装有问题`)
var missingContainer = regexp.MustCompile(`(?i)(?:提示|显示|返回)[：:\s]*(?:没有|找不到|不存在)\s*` + listenerComponent + `?\s*容器`)

// A missing container has a narrow answer when the installed release,
// command and listener roles can all be checked against opened originals.
func (tools *turnTools) commandComparison(p modelInput) string {
	if p.DiagnosticFocus == "" || !tools.singleCurrentNSAG() || !installQuestion.MatchString(tools.question) ||
		!strings.Contains(tools.question, "路由") || strings.ContainsAny(strings.TrimRight(tools.question, "？?。"), "。；;？?\n") ||
		len(deploymentRelease.FindAllString(tools.question, 2)) != 1 {
		return ""
	}
	component := failedContainerName(tools.question)
	missing := missingContainer.FindStringSubmatch(tools.question)
	if component == "" || missing == nil || missing[1] != "" && !strings.EqualFold(missing[1], component) {
		return ""
	}
	follow := p.Previous != nil && tools.commandOnlyFailure()
	if follow && len(p.Manual) != 1 || !follow && (len(p.Manual) != 3 ||
		tools.listenerPair != [2]string{p.Manual[1].ID, p.Manual[2].ID}) {
		return ""
	}
	version := tools.site[0].Version
	var ids []string
	for _, section := range p.Manual {
		c := tools.evidence[section.ID]
		if !c.original || !approvedNSAGDocument(c.product, &c.item) || c.item.ApplicableTo != version ||
			c.object != tools.site[0].ObjectRef || c.role != "current" {
			return ""
		}
		ids = append(ids, section.ID)
	}
	rule := tools.evidence[ids[0]].item.Excerpt
	owner := commandOwner(rule, version, component)
	last, first := commandTransition(rule, owner, component)
	if owner == "" || last == "" {
		return ""
	}
	body := "**按 " + version + " 标准部署，管理面使用 " + owner + "，这条 " + component + " 命令不适用。**"
	if follow {
		body += "\n\n成功只说明本次请求正常，不能据此判断其他路由。无需因这条命令报错变更服务。若仍需查管理路由，请只读核对 " + owner + " 的目标路由和对应请求。"
	} else {
		var entry string
		for _, row := range documentedListener.FindAllStringSubmatch(tools.evidence[ids[2]].item.Excerpt, -1) {
			if strings.HasPrefix(row[0], "通配监听端口") {
				entry = row[1]
			}
		}
		if entry == "" {
			return ""
		}
		body += "\n\n" + last + " 及以前使用 " + owner + "，从 " + first + " 起使用 " + component + "。仅凭找不到容器不能判断安装或服务异常。\n\n" +
			"1. " + commandPort(tools.question) + " 是网关本机管理端口，" + entry + " 是管理 Web/API HTTPS 入口。\n" +
			"2. 请先只读核对 " + owner + " 容器状态、本机实际监听进程和目标管理路由。管理台登录或业务访问也受影响吗？"
	}
	answer, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: body, EvidenceIDs: ids})
	if reason != "" {
		tools.activity("diagnostic_check", reason)
		return ""
	}
	tools.citations("diagnostic_check", "accepted", time.Time{}, ids)
	return answer
}

func (tools *turnTools) includeCommandBoundary(ctx context.Context, q retrieval.Query, r *retrieval.Result) {
	component := tools.failedContainer()
	if component == "" {
		return
	}
	o := tools.site[0]
	if q.ProductID != o.ProductID || q.ObjectRef != o.ObjectRef || q.Version != o.Version {
		return
	}
	match := commandMatch(component)
	tools.includePassage(ctx, q, r, component+" 适用版本线", "command_version_lookup", func(hits []retrieval.Evidence) *retrieval.Evidence {
		for i := range hits {
			h := &hits[i]
			if !match(q, h) {
				continue
			}
			// Search excerpts can include text from a previous passage. Verify
			// the matching original but retain only the ordinary search grant.
			begin := time.Now()
			page, err := tools.service.cfg.Knowledge.ReadGitDocument(ctx, q, h.DocumentID, h.MatchStart)
			if err != nil || len(page.Passages) == 0 {
				continue
			}
			part := page.Passages[0]
			if part.ID == h.ID && part.MatchStart == h.MatchStart && match(q, &part) {
				tools.documentsRead("command_version", "matched", begin, page.Passages[:1], 0, 0)
				return h
			}
		}
		return nil
	})
}

// A command and its listener may have different version histories. Preserve
// the scoped component search and surface the exact table row before Git
// excerpts are compacted. This grants no new scope and forces no citation.
func (tools *turnTools) includeCommandPort(ctx context.Context, q retrieval.Query, r *retrieval.Result) []retrieval.Evidence {
	if r.Status != "ok" || r.Verification != "clear" || tools.service.cfg.Handbook != nil || tools.probe != unspecified ||
		len(tools.site) != 1 || q.Purpose != "answer" || q.VersionRole != "current" || q.Version == "" || strings.HasSuffix(q.Version, ".x") {
		return nil
	}
	port := commandPort(tools.message)
	if port == "" {
		tools.includeCommandBoundary(ctx, q, r)
		return nil
	}
	row := tools.includeRankedPassage(ctx, q, r, port, "port_lookup", func(hits []retrieval.Evidence) (*retrieval.Evidence, *retrieval.Evidence) {
		return portRow(hits, port), nil
	})
	pair := tools.openManagementListeners(ctx, q, row, port)
	if len(pair) != 0 {
		// includeRankedPassage prepended the overlapping search result.
		r.Evidence[0] = pair[0]
	}
	return pair
}

func (tools *turnTools) openManagementListeners(ctx context.Context, q retrieval.Query, row *retrieval.Evidence, port string, owners ...string) []retrieval.Evidence {
	o := tools.site[0]
	if row == nil || !tools.singleCurrentNSAG() || !managementPortQuestion.MatchString(tools.message) ||
		o.VersionStatus != "confirmed" || q.ProductID != o.ProductID || q.ObjectRef != o.ObjectRef || q.Version != o.Version ||
		row.MatchStart < 1 || row.DocumentID == "" || row.ApplicableTo != q.Version {
		return nil
	}
	// Search excerpts may overlap. Reopen the exact hit and inspect only
	// the adjacent original in the same allowed publication and release.
	begin := time.Now()
	page, err := tools.service.cfg.Knowledge.ReadGitDocument(ctx, q, row.DocumentID, row.MatchStart)
	if err != nil || len(page.Passages) < 2 {
		return nil
	}
	local, entry := page.Passages[0], page.Passages[1]
	if local.ID != row.ID || local.DocumentID != row.DocumentID || local.ApplicableTo != q.Version || !approvedNSAGDocument(q.ProductID, &local) ||
		local.MatchStart != row.MatchStart || entry.MatchStart != local.MatchStart+1 ||
		entry.DocumentID != row.DocumentID || entry.ApplicableTo != q.Version || !approvedNSAGDocument(q.ProductID, &entry) ||
		!pairedManagementListeners(local.Excerpt, entry.Excerpt, port, owners...) {
		return nil
	}
	tools.documentsRead("management_listener", "matched", begin, page.Passages[1:2], 0, 0)
	return page.Passages[:2]
}

// A failed draft may have selected only one listener row. Offer its
// already opened counterpart for correction without displacing any citation.
func (tools *turnTools) withPairedListener(ids []string) []string {
	local, entry := tools.listenerPair[0], tools.listenerPair[1]
	if slices.Contains(ids, entry) {
		local, entry = entry, local
	}
	if local == "" || entry == "" || len(ids) >= maxRepairPassages || !slices.Contains(ids, local) || slices.Contains(ids, entry) {
		return ids
	}
	return append(slices.Clip(ids), entry)
}

var managementPortQuestion = regexp.MustCompile(`管理(?:面|台|路由|端口|接口|入口|页面)`)
var listenerContainer = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*(?:/[A-Za-z0-9][A-Za-z0-9_.-]*)*$`)
var exclusiveListener = regexp.MustCompile(`(?i)(?:只|仅)(?:属于?|对|适用于|由|是)?\s*([a-z0-9_.-]+)|属于?\s*([a-z0-9_.-]+)\s*版本线|([a-z0-9_.-]+)\s*(?:的)?(?:专属|独有)`)
var dataPlaneRow = regexp.MustCompile(`本机端口 ([1-9][0-9]{0,4})\s*\|\s*API 网关本机管理数据面端口\s*\|`)

const listenerVersion = `\b\d+(?:\.\d+){3}\b`
const listenerComponent = `([a-z][a-z0-9_-]*)`

var versionOwner = regexp.MustCompile(`(?i)((?:当前|本|该|此|这个)版本|` + listenerVersion + `)\s*(?:的?管理(?:面|网关))?\s*(?:使用|对应|采用|部署)(?:的是|的|了)?\s*` + listenerComponent)

// Git manuals use exact releases, one-sided bounds and closed ranges.
// Bind only the affirmative owner immediately following that range. A list
// of examples in parentheses does not change the bound, and a later
// mention (e.g. "无 ... 容器") must not authorize another component.
var documentedOwner = regexp.MustCompile(`(?i)(<=|>=|≤|≥)?[ \t]*(` + listenerVersion + `)[ \t]*` +
	`(?:(\+|起|及以前|及以下|及以上)|(?:~|至|–|-)[ \t]*(` + listenerVersion + `))?[ \t]*` +
	`(?:[（(]含[^（）()；;。\n]+[）)]|含[\d.x/+、 \t]+)?[（( \t]*` +
	`(?:版本)?(?:的?管理(?:面|入口|网关))?[ \t]*(?:使用|对应|采用|部署|经|改为|为)?(?:的是|的|了)?[ \t]*` + listenerComponent)

func listenerRelease(v string) []uint64 {
	parts := strings.Split(v, ".")
	if len(parts) != 4 {
		return nil
	}
	release := make([]uint64, len(parts))
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return nil
		}
		release[i] = n
	}
	return release
}

func supportsListenerOwner(text, version, owner string) bool {
	target := listenerRelease(version)
	if target == nil {
		return false
	}
	for _, fact := range documentedOwner.FindAllStringSubmatch(inlineText(text), -1) {
		bound := listenerRelease(fact[2])
		if bound == nil || !strings.EqualFold(fact[5], owner) {
			continue
		}
		cmp := slices.Compare(target, bound)
		switch fact[1] + fact[3] {
		case "<=", "≤", "及以前", "及以下":
			if cmp <= 0 {
				return true
			}
		case ">=", "≥", "+", "起", "及以上":
			if cmp >= 0 {
				return true
			}
		case "":
			if fact[4] == "" && cmp == 0 || fact[4] != "" && cmp >= 0 && slices.Compare(target, listenerRelease(fact[4])) <= 0 {
				return true
			}
		}
	}
	return false
}

var listenerPurpose = regexp.MustCompile(`(?i)(本机端口|(?:本机(?:API网关)?|API网关)管理(?:接口|端口))|通配监听端口|管理(?:Web/API)?(?:HTTPS)?入口|HTTPS入口`)
var portBeforePurpose = regexp.MustCompile(`([0-9]+)(?:端口)?(?:是|为|对应|作为|[:：])$`)
var portAfterPurpose = regexp.MustCompile(`^(?:是|为|对应|[:：])?([0-9]+)`)

// The validated pair contains one wildcard HTTPS entry, potentially
// alongside other local ports. Compare only directly assigned roles so
// listing both listeners or distinguishing them is still allowed.
func swappedListenerPurpose(body, local, entryTable string) bool {
	var entry string
	for _, row := range documentedListener.FindAllStringSubmatch(entryTable, -1) {
		if strings.HasPrefix(row[0], "通配监听端口") {
			entry = row[1]
		}
	}
	if local == "" || entry == "" {
		return false
	}
	for _, clause := range strings.FieldsFunc(body, func(r rune) bool { return strings.ContainsRune("，,。；;！？\n", r) }) {
		text := strings.Join(strings.Fields(clause), "")
		for _, role := range listenerPurpose.FindAllStringSubmatchIndex(text, -1) {
			wrong := local
			if role[2] >= 0 {
				wrong = entry
			}
			before, after := text[:role[0]], text[role[1]:]
			if exposureCaution.MatchString(before) {
				continue
			}
			if m := portBeforePurpose.FindStringSubmatch(before); m != nil && m[1] == wrong {
				return true
			}
			if m := portAfterPurpose.FindStringSubmatch(after); m != nil && m[1] == wrong {
				return true
			}
		}
	}
	return false
}

// The adjacent row is context for the management entry. The listener table
// alone cannot select an owner for the installed release.
func (tools *turnTools) unsupportedListenerDetail(body string, ids []string) bool {
	portText := concreteValue.ReplaceAllString(body, "…")
	if swappedListenerPurpose(portText, commandPort(tools.message), tools.evidence[tools.listenerPair[1]].item.Excerpt) {
		return true
	}
	if !strings.Contains(tools.message, "数据面") {
		numbers := standaloneNumber.FindAllString(portText, -1)
		requested := standaloneNumber.FindAllString(concreteValue.ReplaceAllString(tools.message, "…"), -1)
		for _, id := range tools.listenerPair {
			for _, row := range dataPlaneRow.FindAllStringSubmatch(tools.evidence[id].item.Excerpt, -1) {
				if slices.Contains(numbers, row[1]) && !slices.Contains(requested, row[1]) {
					return true
				}
			}
		}
	}
	return tools.unsupportedVersionOwner(body, ids, tools.evidence[tools.listenerPair[0]].item.ApplicableTo)
}

func (tools *turnTools) unsupportedVersionOwner(body string, ids []string, current string) bool {
	for _, claim := range versionOwner.FindAllStringSubmatch(body, -1) {
		version := claim[1]
		if strings.HasSuffix(version, "版本") {
			version = current
		}
		if !slices.ContainsFunc(ids, func(id string) bool {
			return !slices.Contains(tools.listenerPair[:], id) &&
				supportsListenerOwner(tools.evidence[id].item.Excerpt, version, claim[2])
		}) {
			return true
		}
	}
	return false
}

// The version of a command can differ from the scope of its port.
// Check only the requested local row and stop before another port's claim.
func sharedListenerInference(body, port, table string) bool {
	for line := range strings.SplitSeq(table, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) != 8 || strings.TrimSpace(cells[1]) != "本机端口 "+port {
			continue
		}
		owners := strings.Split(strings.ToLower(strings.TrimSpace(cells[3])), "/")
		if len(owners) < 2 {
			return false
		}
		for _, clause := range strings.FieldsFunc(body, func(r rune) bool { return strings.ContainsRune("。；;！？\n", r) }) {
			for _, pos := range standaloneNumber.FindAllStringIndex(clause, -1) {
				if clause[pos[0]:pos[1]] != port {
					continue
				}
				after := clause[pos[1]:]
				if next := standaloneNumber.FindStringIndex(after); next != nil {
					after = after[:next[0]]
				}
				m := exclusiveListener.FindStringSubmatch(after)
				if m == nil || !slices.Contains(owners, strings.ToLower(m[1]+m[2]+m[3])) {
					continue
				}
				// Only a caution preceding this assertion can qualify it.
				before := clause[:pos[1]+strings.Index(after, m[0])]
				if !exposureCaution.MatchString(before[max(0, strings.LastIndexAny(before, "，,")):]) {
					return true
				}
			}
		}
	}
	return false
}

// Only the six-column listener table can link a local admin API and a
// management HTTPS entry. A different container or a table break ends it.
func pairedManagementListeners(local, next, port string, owners ...string) bool {
	var owner, entry string
	for i, part := range []string{local, next} {
		for line := range strings.SplitSeq(strings.TrimSuffix(part, "\n"), "\n") {
			fields := strings.Split(strings.TrimSpace(line), "|")
			if len(fields) != 8 || fields[0] != "" || fields[7] != "" {
				return false
			}
			kind, number, _ := strings.Cut(strings.TrimSpace(fields[1]), " ")
			purpose, container := strings.TrimSpace(fields[2]), strings.TrimSpace(fields[3])
			if _, err := strconv.ParseUint(number, 10, 16); err != nil || strings.HasPrefix(number, "0") || !listenerContainer.MatchString(container) {
				return false
			}
			switch purpose {
			case "API 网关管理端口", "API 网关本机管理数据面端口":
				if kind != "本机端口" {
					return false
				}
				if number == port {
					if i != 0 || owner != "" || purpose != "API 网关管理端口" {
						return false
					}
					owner = container
				}
			case "管理 Web/API HTTPS 入口":
				if kind != "通配监听端口" || number == port || i != 1 || entry != "" {
					return false
				}
				entry = container
			default:
				return false
			}
		}
	}
	if owner == "" || owner != entry {
		return false
	}
	for _, required := range owners {
		if !slices.Contains(strings.Split(strings.ToLower(owner), "/"), strings.ToLower(required)) {
			return false
		}
	}
	return true
}
