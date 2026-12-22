package aftersales

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// Use only the affirmative rows for the requested mode. Other rows in
// these same passages describe incompatible load balancing topologies.
var (
	standbyRole      = regexp.MustCompile(`^\| *热备 HOTSPARE *\| *(一台承载业务，另一台待命) *\| *VRRP \+ VIP 漂移 *\|$`)
	standbyVIP       = regexp.MustCompile(`^\| *热备 *\| *(心跳 Redis VIP 和业务 VIP 由 VRRP 接管)(?:，不建立自负载 LVS)? *\|$`)
	standbyRow       = regexp.MustCompile(`^\| *热备(?: HOTSPARE)? *\|`)
	standbyManual    = regexp.MustCompile(`(?:^|，)指向(第[一二三四五六七八九十]+部分)“部署介绍”中的“([0-9]+\.热备模式)”，包含拓扑和首次组建流程`)
	standbyMenu      = regexp.MustCompile(`^NSAG 高可用创建入口按 Console 版本分界：([0-9.]+)–([0-9.]+) 为「([\p{Han}]+ → 高可用集群)」`)
	heartbeatBuilds  = regexp.MustCompile(`^心跳链路版本分界：([0-9.]+)\+ 起（已核 gw-cloud-rms ([0-9./]+) 源码，存在 nicType 独立心跳线网口配置）支持并建议配置(独立心跳网卡/独立链路)用于主从同步与心跳通信[；。]`)
	planTopics       = regexp.MustCompile(`(?:连线|接线|接口)[^。！？?\n]{0,32}(?:地址|步骤|流程)|(?:地址|步骤|流程)[^。！？?\n]{0,32}(?:接线|接口|连线)`)
	reserveAddresses = regexp.MustCompile(`(?:进场前|接线前|预留)[^。！？?\n]{0,32}地址`)
	siteConstraints  = regexp.MustCompile(`(?i)主机|备机|主节点|备节点|已在|在用|跑业务|承载业务|配置为准|只有|必须|能否|是否|吗|失败|不通|连不上|上次|特殊|补丁|patch|build|定制|升级|迁移`)
)

var (
	alreadyJoined  = regexp.MustCompile(`已(?:经)?(?:组建|建好|建成|创建)(?:完成|成功|集群|了|[，,。]|$)|集群(?:已建|已成立)`)
	afterJoin      = regexp.MustCompile(`(?:组建|建成|创建|创建集群|集群建立|建好|建群)(?:完成|成功)?(?:以|之)?后|已建集群`)
	syncAction     = regexp.MustCompile(`(?:进入|前往|打开|在|到|查看|点击|核对)[^，,。；;！？\n]{0,36}双机同步|双机同步[”」]*(?:页[面签]?|中|里|模块)?(?:核对|对比|查看|检查|比较)`)
	databaseAction = regexp.MustCompile(`登录(?:两端|主备)?数据库|(?:查[询看]?|核对|比对|对比|读取)[^，,。；;！？\n]{0,16}(?:主备库|主从库|数据库(?:实际|数据|记录))`)
)

var (
	resourceGap      = regexp.MustCompile(`(?:缺少?|没有|少了)[^，,。！？\n]{0,24}资源|资源[^，,。！？\n]{0,8}(?:缺失|不全)`)
	stopJoin         = regexp.MustCompile(`(?:先|应|请|立即|务必|^)(?:暂缓|暂停|停止|不要|暂不)(?:继续)?(?:组建|建群|创建集群|加入集群)`)
	assumedOverwrite = regexp.MustCompile(`(?:会被|将被|以主机值|以备机值)[^，,。！？\n]{0,14}覆盖|不属于要保留|无需保留`)
)

func (tools *turnTools) beforeStandbyJoin() bool {
	return deploymentMode(tools.question) == "热备" && standbyDifference.MatchString(tools.message) &&
		!alreadyJoined.MatchString(tools.message) && !alreadyJoined.MatchString(strings.Join(tools.answers, "\n"))
}

// A synchronization table can identify resource relationships. It cannot
// authorize overwriting a node or predict the outcome of the first join.
func (tools *turnTools) resourceReview(ids []string) string {
	if !tools.beforeStandbyJoin() || !resourceGap.MatchString(tools.message) || !strings.Contains(tools.message, "同步") ||
		!tools.singleCurrentNSAG() || tools.otherCall || len(tools.sources)+len(tools.history)+len(tools.issueNotices)+len(tools.facts) != 0 {
		return ""
	}
	o := tools.site[0]
	if o.VersionStatus != "confirmed" || o.Version == "" || o.Build != "" || o.Branch != "" {
		return ""
	}
	const fields = "资源、资源组、绑定、节点绑定、资源自动登录"
	const row = "| APP / APP_GROUP / APP_GROUP_BIND / APP_NODE_BIND / APP_USER_AUTO_LOGIN | " + fields + " |"
	for _, id := range ids {
		c := tools.evidence[id]
		if !c.original || c.role != "current" || c.object != o.ObjectRef || !approvedNSAGDocument(c.product, &c.item) ||
			c.item.ApplicableTo != o.Version || !strings.Contains(c.item.Title, "双机同步") {
			continue
		}
		lines := strings.Split(inlineText(c.item.Excerpt), "\n")
		if !slices.Contains(lines, row) || !slices.Contains(lines, "| TableType 枚举（共 21 类） | 业务含义 |") {
			continue
		}
		check := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{id}, Text: "**先暂停组建，保留现网通路。缺少的业务资源不能假定会自动补齐。**\n\n" +
			"1. 分别备份两端配置。双机同步资料列出了" + fields + "。以在用业务为起点，在两台设备上分别只读核对这些项目，标出另一端缺少的资源、绑定和依赖策略。\n" +
			"2. 清单只说明涉及哪些项目。拟用配置基准不能决定实际同步方向。分别记录各端管理地址、接口和路由，逐项确认哪些要独立保留，哪些可能被覆盖。\n" +
			"3. 在用依赖未对齐、同步方向或恢复办法未确认前，不同步、不切换。确认后再约维护窗口，组建后复验管理登录、原业务及接管，失败按预案回退。"}
		if body, _ := tools.publishedGuidance(check); body != "" {
			tools.citations("deployment_check", "accepted", time.Time{}, check.EvidenceIDs)
			return body
		}
	}
	return ""
}

// Comparing nodes that are still independent cannot rely on the UI of
// an existing cluster. Keep post-creation acceptance checks separate.
func prematureComparison(text string) bool {
	for _, s := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。；;！？\n", r) }) {
		if db := databaseAction.FindStringIndex(s); db != nil && !notRequired.MatchString(s[:db[0]]) {
			return true
		}
		if action := syncAction.FindStringIndex(s); action != nil {
			prefix := s[:action[0]]
			if !afterJoin.MatchString(prefix) && !notRequired.MatchString(prefix) {
				return true
			}
		}
	}
	return false
}

// Preserve specific sizing, topology, incident and follow-up answers. A
// single version for one node isn't evidence for the rest of the pair.
func (tools *turnTools) standbyPlanning() bool {
	if deploymentMode(tools.question) != "热备" || !planTopics.MatchString(tools.question) {
		return false
	}
	switch {
	case tools.message != tools.question || siteConstraints.MatchString(tools.question) || tools.probe != unspecified:
		tools.activity("deployment_scope", "question")
	case tools.otherCall:
		tools.activity("deployment_scope", "other_tool")
	case len(tools.sources)+len(tools.facts)+len(tools.issueNotices)+len(tools.history) > 0:
		tools.activity("deployment_scope", "mixed_evidence")
	default:
		if len(tools.site) == 1 {
			o := tools.site[0]
			if o.ProductID == "nsag" && catalog.Role(o.Role) == "current" && o.ObjectRef != "" && o.VersionStatus == "confirmed" && o.Version != "" && o.Build == "" && o.Branch == "" {
				return true
			}
		}
		tools.activity("deployment_scope", "site")
	}
	return false
}

// Only the standard first-build checklist and pre-site inventory are covered
// by checkedStandbyPlan. An extra condition, symptom or request in any clause
// needs the normal agent path even when the first clause is a deployment plan.
var (
	standbyPair    = regexp.MustCompile(`两台|2\s*台|一对`)
	firstStandby   = regexp.MustCompile(`(?:首次|第一次)(?:组建?|做|部署|搭建)(?:双机)?热备`)
	standbyInquiry = regexp.MustCompile(`怎么|怎样|如何|哪些|什么|建议|请|[？?]`)
	standbyExtra   = regexp.MustCompile(`(?i)已(?:经)?(?:接线|上线|部署|配置|接入|投产)|正在|在线|占用|冲突|异常|报错|超时|排查|连通性|不一致|差异|` +
		`有限|不足|共用|复用|跨|直连|网卡|网线|几[个张根]|多少|VLAN|VPN|交换机|拓扑|防火墙|证书|登录|反代|脚本|命令|日志|链接|修改|切换|回滚|覆盖|另外|顺便|仅|只`)
	standbyTopic = regexp.MustCompile(`(?i)NSAG|热备|(?:还没(?:有)?|尚未|未)(?:开始)?配置|连线|接线|接口|地址|(?:避免|保护|不影响).*(?:业务|现网)`)
	// A bare request for the sequence can be a separate clause. Steps for
	// another subject are not covered by the deployment checklist.
	standbySequence = regexp.MustCompile(`^(?:请问?)?(?:怎么|怎样|如何)?(?:安排|规划|提供)?(?:组建|部署|实施|操作)?(?:步骤|流程)(?:怎么安排|是什么|有哪些)?$`)
)

// Only a delivered first-build plan can supply the missing "首次" in a
// follow-up inventory question. sameDeployment already binds the device and
// release. No previous site answers may be discarded by the checklist.
func (p modelInput) standbyInventory() bool {
	prev := p.Previous
	return prev != nil && prev.Question == nil && prev.Selected == nil && len(prev.Facts) == 0 &&
		strings.Contains(p.LastReply, loadCheck) && firstStandby.MatchString(prev.Original) &&
		standbyPair.MatchString(prev.Original) && planTopics.MatchString(prev.Original) &&
		!siteConstraints.MatchString(prev.Original) && reserveAddresses.MatchString(p.Message) &&
		strings.Contains(p.Message, "接口") && !strings.Contains(p.Message, "步骤") && !strings.Contains(p.Message, "流程")
}

func (tools *turnTools) directDeploymentPlan(p modelInput) bool {
	text := tools.message
	if (p.Previous == nil && !firstStandby.MatchString(text) || p.Previous != nil && !p.standbyInventory()) ||
		!standbyPair.MatchString(text) || !standbyInquiry.MatchString(text) ||
		standbyExtra.MatchString(text) || otherDiagnosticSite.MatchString(text) || riskyOperation.MatchString(text) ||
		!tools.standbyPlanning() {
		return false
	}
	o := tools.site[0]
	versions := deploymentRelease.FindAllString(text, 2)
	if o.VersionGranularity != "exact" || o.Model != "" || p.MessageRef == "" || o.Source != p.MessageRef ||
		strings.Count(o.Version, ".") != 3 || len(versions) != 1 || versions[0] != o.Version {
		return false
	}
	for _, clause := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("，,。；;！？!?\n", r) }) {
		if clause = strings.TrimSpace(clause); clause != "" && !standbyTopic.MatchString(clause) && !standbySequence.MatchString(clause) {
			return false
		}
	}
	if strings.Contains(text, "步骤") || strings.Contains(text, "流程") {
		return strings.Contains(text, "连线") || strings.Contains(text, "接线")
	}
	return reserveAddresses.MatchString(text) && strings.Contains(text, "接口")
}

const managementRule = "管理口 IP 必须是真实网卡 IP，不应配置为 VRRP VIP"
const standbyPlanTerms = "热备模式 部署介绍 首次组建"

// A whole planning question may return only leads. Retry once on the
// deployment chapter, preserving the release, object and KB restrictions.
// The caller must still open the original to establish topology and ports.
func (tools *turnTools) includeStandbyPlan(ctx context.Context, q retrieval.Query, r *retrieval.Result) {
	if q.ProductID != "nsag" || q.Purpose != "answer" || q.VersionRole != "current" ||
		r.Status != "empty" || r.NoEligibleSources || r.Verification != "clear" ||
		tools.service.cfg.Handbook != nil || q.Query != strings.TrimSpace(tools.question) {
		return
	}
	tools.mu.Lock()
	eligible := tools.standbyPlanning() && q.Version == tools.site[0].Version && q.ObjectRef == tools.site[0].ObjectRef
	tools.mu.Unlock()
	if !eligible {
		return
	}
	tools.includePassage(ctx, q, r, standbyPlanTerms, "deployment_lookup", func(hits []retrieval.Evidence) *retrieval.Evidence {
		for i := range hits {
			h := &hits[i]
			if approvedNSAGDocument(q.ProductID, h) && h.ApplicableTo == q.Version &&
				strings.Contains(h.Excerpt, "热备模式") && strings.Contains(h.Excerpt, "首次组建") {
				return h
			}
		}
		return nil
	})
}

// The topology and interface tables occupy different subsections of one
// chapter. Parse the contiguous span so shell comments inside code fences
// do not look like chapter headings.
func sameDeploymentChapter(current, following []retrieval.Evidence, firstRow string) bool {
	var body strings.Builder
	for _, page := range [][]retrieval.Evidence{current, following} {
		for _, e := range page {
			body.WriteString(e.Excerpt)
		}
	}
	_, after, ok := strings.Cut(body.String(), firstRow)
	if !ok {
		return false
	}
	span, _, ok := strings.Cut(after, "| 管理口 |")
	if !ok {
		return false
	}
	root := goldmark.DefaultParser().Parse(text.NewReader([]byte(span)))
	for n := root.FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*ast.Heading); ok && h.Level <= 2 {
			return false
		}
	}
	return true
}

// The interface table can follow the topology page. Check at most the
// immediately following page using its original scope. Neither its other
// passages nor its navigation links become grants in this turn.
func (tools *turnTools) nextInterface(ctx context.Context, q retrieval.Query, doc string, current retrieval.DocumentPage, firstRow string) *retrieval.Evidence {
	if current.Next == 0 || !tools.service.cfg.ComposeGuidance || tools.service.cfg.Handbook != nil ||
		q.ProductID != "nsag" || q.VersionRole != "current" || q.Purpose != "answer" || !tools.standbyPlanning() ||
		q.Version != tools.site[0].Version || q.ObjectRef != tools.site[0].ObjectRef {
		return nil
	}
	for _, c := range tools.evidence {
		if c.original && c.item.DocumentID == doc && strings.Contains(c.item.Excerpt, "| 管理口 |") {
			return nil
		}
	}
	var found *retrieval.Evidence
	tools.interfaceRead.Do(func() {
		start := time.Now()
		page, err := tools.service.cfg.Knowledge.ReadGitDocument(ctx, q, doc, current.Next)
		if err != nil {
			tools.activity("interface_lookup", "unavailable")
			return
		}
		for i := range page.Passages {
			e := &page.Passages[i]
			if !strings.Contains(e.Excerpt, "| 管理口 |") {
				continue
			}
			if found != nil || !e.Readable || e.DocumentID != doc || e.SourceType != "document" || e.ReviewStatus != "approved" ||
				e.ApplicableTo != q.Version || !strings.Contains(e.Excerpt, managementRule) ||
				!sameDeploymentChapter(current.Passages, page.Passages[:i+1], firstRow) {
				found = nil
				tools.activity("interface_lookup", "ambiguous")
				return
			}
			found = e
		}
		if found != nil {
			tools.documentsRead("read_document", "ok", start, []retrieval.Evidence{*found}, 0, 0)
			tools.activity("interface_lookup", "matched")
		} else {
			tools.activity("interface_lookup", "no_exact_row")
		}
	})
	return found
}

func completeDeployment(text string) bool {
	return strings.Contains(text, "待命") && strings.Contains(text, "业务 VIP") &&
		strings.Contains(text, "Redis VIP") && strings.Contains(text, "实地址") &&
		strings.Contains(text, "同步方向") && strings.Contains(text, "接管") &&
		strings.Contains(text, "回退") && strings.Contains(text, ".热备模式")
}

// NSAG builds have four numeric components. Series, patches and unknown
// versions must not inherit a console path from a nearby release.
func inConsoleRange(version, start, end string) bool {
	var parsed [3][4]int
	for i, v := range []string{version, start, end} {
		nums := strings.Split(v, ".")
		if len(nums) != 4 {
			return false
		}
		for j, n := range nums {
			x, err := strconv.Atoi(n)
			if err != nil || x < 0 || strconv.Itoa(x) != n {
				return false
			}
			parsed[i][j] = x
		}
	}
	return slices.Compare(parsed[1][:], parsed[0][:]) <= 0 && slices.Compare(parsed[0][:], parsed[2][:]) <= 0
}

// Read an independent checklist from ONE already opened, cited document.
// Never reinterpret a model label, retain a rejected sentence or grant a
// citation for a search summary. Each original keeps its own revision.
func (tools *turnTools) deploymentCheck(draft codex.AnswerItem, reason string) (string, int) {
	if !tools.standbyPlanning() || reason == "" && completeDeployment(draft.Text) {
		return "", 0
	}
	if reason == "" {
		reason = "incomplete_plan"
	}
	return tools.checkedStandbyPlan(draft.EvidenceIDs, reason)
}

// A page question has no rejected guidance text. Its candidate passages
// must come from the same scoped read, never an inferred citation.
func (tools *turnTools) checkedStandbyPlan(ids []string, reason string) (string, int) {
	o := tools.site[0]
	reject := func(category string) (string, int) {
		tools.activity("deployment_scope", category)
		return "", 0
	}

	var refs []string
	var role, vip, section, entry, heartbeat, mgmt string
	var doc, kb string
	for id, c := range tools.evidence {
		e := c.item
		if !c.original {
			continue
		}
		if c.product != o.ProductID || c.object != o.ObjectRef || c.role != "current" || !e.Readable ||
			e.ApplicableTo != o.Version || e.SourceType != "document" || e.ReviewStatus != "approved" {
			return reject("original_scope")
		}
		used := false
		lines := strings.Split(inlineText(e.Excerpt), "\n")
		for _, raw := range lines {
			line := strings.TrimSpace(raw)
			switch {
			case standbyRow.MatchString(line):
				if m := standbyRole.FindStringSubmatch(line); m != nil && role == "" {
					role = m[1]
				} else if m := standbyVIP.FindStringSubmatch(line); m != nil && vip == "" {
					vip = m[1]
				} else {
					return reject("topology")
				}
			case strings.HasPrefix(line, "NSAG 高可用创建入口按 Console 版本分界"):
				m := standbyMenu.FindStringSubmatch(line)
				if m == nil || entry != "" || !inConsoleRange(o.Version, m[1], m[2]) {
					return reject("console")
				}
				entry = m[3]
			case strings.HasPrefix(manualSentence(line), "心跳链路版本分界"):
				m := heartbeatBuilds.FindStringSubmatch(manualSentence(line))
				if m == nil || heartbeat != "" || !inConsoleRange(o.Version, m[1], o.Version) || !slices.Contains(strings.Split(m[2], "/"), o.Version) ||
					!slices.Contains(lines, "1. 两台设备版本一致。") ||
					!slices.Contains(lines, "3. 业务网卡处于同网段，VIP 不与真实管理口 IP 冲突。") ||
					!slices.Contains(lines, "4. 对端节点的系统管理员账号可用于创建阶段的节点加入。") {
					return reject("heartbeat")
				}
				heartbeat = m[3]
			case strings.HasPrefix(line, "| 管理口 |"):
				if mgmt != "" || !strings.HasSuffix(line, "| "+managementRule+" |") {
					return reject("interface")
				}
				mgmt = managementRule
			case standbyManual.MatchString(line) && strings.Contains(e.Excerpt, "页面连通性、同步和配置比对正常不能替代真实故障切换与业务验收。"):
				if section != "" {
					return reject("section")
				}
				m := standbyManual.FindStringSubmatch(line)
				section = m[1] + "“" + m[2] + "”"
			default:
				continue
			}
			used = true
		}
		if !used {
			continue
		}
		source, part, ok := strings.Cut(e.SourceRef, "/")
		if !ok || source == "" || part == "" || e.DocumentID == "" || e.SourceRevision == "" ||
			doc != "" && (doc != e.DocumentID || kb != source) {
			return reject("document")
		}
		doc, kb = e.DocumentID, source
		refs = append(refs, id)
	}
	if mgmt == "" {
		return reject("missing_interface")
	}
	if role == "" || vip == "" || section == "" || entry == "" || heartbeat == "" {
		return reject("missing_rows")
	}
	if !slices.ContainsFunc(ids, func(id string) bool { return slices.Contains(refs, id) }) {
		return reject("uncited")
	}
	slices.SortFunc(refs, func(a, b string) int {
		return strings.Compare(tools.evidence[a].item.SourceRef, tools.evidence[b].item.SourceRef)
	})
	check := codex.AnswerItem{Kind: "guidance", EvidenceIDs: refs}
	if reserveAddresses.MatchString(tools.message) && !strings.Contains(tools.message, "步骤") && !strings.Contains(tools.message, "流程") {
		// Planning addresses should not send an installer into the join wizard.
		check.Text = "**按 " + o.Version + " 热备规划，" + role + "。保留现网通路，暂不改线。**\n\n" +
			"逐台登记管理口、业务口和心跳口的接口、实地址与掩码。\n\n" +
			"1. **管理口**　" + mgmt + "。\n" +
			"2. **业务口**　两端业务网卡处于同网段，另留业务 VIP。\n" +
			"3. **心跳口**　建议用" + heartbeat + "连接两端做同步和心跳通信，另留心跳 Redis VIP。\n\n" +
			vip + "。核对两个 VIP 均未占用，且与两端实地址无冲突。逐台对照现网规划检查路由冲突。\n\n" +
			"**保护现网**　先确认业务承载端、配置基准和同步方向，备份两端配置。按部署手册" + section + "核对拓扑和「" + entry + "」入口。约定维护窗口和回退条件，未确认前不组建。\n\n" +
			"**业务验收**　组建后核对 VIP 归属，实际访问业务。在获准的维护窗口按预案验证接管后业务仍能访问。\n\n" + loadCheck
	} else {
		check.Text = "**按 " + o.Version + " 规划双机热备，" + role + "。先保留现网管理和业务通路。**\n\n" +
			"1. **进场准备**　确认两台设备版本一致，逐台核对补丁、授权和对端系统管理员权限。备份两端配置，明确以哪台为准、同步方向、维护窗口和回退条件。未确认前暂不改线。\n" +
			"2. **接线**　逐台登记管理口、业务口和心跳口的接口、实地址与掩码。" + mgmt + "。确认两端业务网卡处于同网段，建议用" + heartbeat + "连接两端做同步和心跳通信。\n" +
			"3. **浮动地址**　" + vip + "。分别预留未占用的地址，核对与两端实地址无冲突。\n" +
			"4. **组建**　在维护窗口进入「" + entry + "」，按部署手册" + section + "核对拓扑，选择热备，核对主备角色和同步方向后再加入对端节点。\n" +
			"5. **业务验收**　先核对主备状态、同步结果和 VIP 归属，实际访问业务。再按预案实测接管，确认 VIP 漂移后业务仍能访问。接管或业务验证失败时停止变更，按预案回退。\n\n" +
			loadCheck
	}
	body, _ := tools.publishedGuidance(check)
	if body == "" {
		return reject("guidance_check")
	}
	if reason != "" {
		tools.citations("guidance", reason, time.Time{}, ids)
	}
	tools.citations("deployment_check", "accepted", time.Time{}, refs)
	return body, tools.replyLink(refs, check.Text)
}
