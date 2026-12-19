package aftersales

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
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
func commandBoundary(text, version, component string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if !strings.Contains(line, "适用版本线") {
			continue
		}
		var named, current bool
		for _, fact := range documentedOwner.FindAllStringSubmatch(inlineText(line), -1) {
			if strings.EqualFold(fact[5], component) {
				named = true
			} else if supportsListenerOwner(line, version, fact[5]) {
				current = true
			}
		}
		if named && current && !supportsListenerOwner(line, version, component) {
			return true
		}
	}
	return false
}

func (tools *turnTools) failedContainer() string {
	if !tools.singleCurrentNSAG() || tools.site[0].VersionStatus != "confirmed" ||
		listenerRelease(tools.site[0].Version) == nil || strings.Contains(tools.message, "端口") {
		return ""
	}
	cmd := containerExec.FindAllStringSubmatch(tools.message, 2)
	if len(cmd) != 1 || !strings.Contains(commandFailure.FindString(tools.message), cmd[0][0]) {
		return ""
	}
	return cmd[0][1]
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
	tools.includePassage(ctx, q, r, component+" 适用版本线", "command_version_lookup", func(hits []retrieval.Evidence) *retrieval.Evidence {
		for i := range hits {
			h := &hits[i]
			if !approvedNSAGDocument(q.ProductID, h) || h.ApplicableTo != q.Version || h.MatchStart < 1 || h.DocumentID == "" || !commandBoundary(h.Excerpt, q.Version, component) {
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
			if part.ID == h.ID && part.MatchStart == h.MatchStart && commandBoundary(part.Excerpt, q.Version, component) {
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
		!pairedManagementListeners(local.Excerpt, entry.Excerpt, port) {
		return nil
	}
	// includeRankedPassage prepended the hit. Replace the overlapping
	// search excerpt with exactly the original before compaction.
	r.Evidence[0] = local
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
func pairedManagementListeners(local, next, port string) bool {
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
	return owner != "" && owner == entry
}
