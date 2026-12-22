package aftersales

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

// Only confirmed deliveries become usable conversation context. A restarted
// worker can restore the question without replaying the original SDK thread.
type conversation struct {
	VerifiedUsage                                           string
	PendingVersion                                          *catalog.Selection
	PendingImageVersion                                     string       `json:",omitempty"`
	PendingScreen                                           *screenOwner `json:",omitempty"`
	Site                                                    catalog.Observations
	CaseID, ThreadID, Instance, Snapshot, Original, ReplyID string
	Revision, AskedAt                                       int64
	Question                                                *codex.AnswerItem
	Pictures                                                []picture
	RecentPictures                                          []picture `json:",omitempty"`
	Facts                                                   []string
	Recent                                                  []string        `json:",omitempty"`
	FieldHistory                                            []fieldExchange `json:",omitempty"`
	LastGuidance                                            string
	LastSources                                             []string `json:",omitempty"`
	LastImageIDs                                            []string `json:",omitempty"`
	LastLinkIndex                                           int      `json:",omitempty"`
	// A request for observations or site conditions can anchor a reply, but cannot be
	// repeated as reviewed guidance or resumed with the rejected draft.
	ProbeRequest string `json:",omitempty"`
	// A delivered diagnostic fallback may link the user's own reports.
	// It is not guidance, a pending question, or permission to escalate.
	UnresolvedDiagnostic bool `json:",omitempty"`
	// An unresolved reply can anchor an explicit reference to the user's
	// problem, but is never an approved procedure or an SDK thread to resume.
	HandoffOnly  bool   `json:",omitempty"`
	ScopeNotice  string `json:",omitempty"`
	LastComposed bool
	MenuProduct  string `json:",omitempty"`
	// A delivered management comparison can identify the subject of a
	// question about another device. Never reuse its evidence or version.
	ManagementOwner string `json:",omitempty"`
	AcceptedSeq     int64
	// Showing the directory must not renew the original clarification window.
	ProductAskedAt int64 `json:",omitempty"`
	// One downloaded image may be the survivor of a multi-image upload.
	SingleProductScreen bool `json:",omitempty"`
	// A delivered source result may anchor a fresh lookup on the other node.
	SourceNodes bool `json:",omitempty"`
	// Keep both products in the original ticket. Only the failed product
	// owns the clarification appended to a delivered partial answer.
	PendingProduct *productQuestion `json:",omitempty"`
}

// Rebuild only the read-only check for a known probe. No model text or
// evidence from a failed turn may become guidance or an escalation.
func (c conversation) packetFollowup() string {
	if len(c.Facts) == 0 || len(c.Pictures) != 0 || c.ThreadID != "" ||
		currentProbe(c.Original, c.Facts) != applicationEndpoint || !pairedProbe.MatchString(c.Original) ||
		probeOrigin(c.Original) == "发起端" {
		return ""
	}
	if _, ok := probeDevice(c.Site); !ok {
		return ""
	}
	observations := c.Original + "\n" + strings.Join(c.Facts, "\n")
	if !echoOnly(observations) || clusterLink.MatchString(observations) {
		return ""
	}
	check, _ := nextPacketCheck(observations)
	return check
}

type previousCase struct {
	Original string            `json:"original"`
	Question *codex.AnswerItem `json:"pending_question,omitempty"`
	Selected *codex.Option     `json:"selected,omitempty"`
	Facts    []string          `json:"answers,omitempty"`
}

// Delivered advice and the report it answered. Advice is conversation
// context, never an observation or a reusable evidence grant.
type fieldExchange struct {
	MessageRef string `json:"message_ref,omitempty"`
	Message    string `json:"message"`
	Reply      string `json:"delivered_reply,omitempty"`
}

type modelInput struct {
	// A verified link between two user observations. Never serialized,
	// supplied by a model, or reused as a document or evidence grant.
	diagnosticReport *diagnosticTopic
	// Only set after the normal per-item and per-image checks have run.
	allowScreenCheck  bool
	Guide             string                  `json:"product_guide,omitempty"`
	Skills            []retrieval.SkillInfo   `json:"product_skills,omitempty"`
	LastReply         string                  `json:"last_delivered_reply,omitempty"`
	Matters           []duty.Registration     `json:"existing_matters,omitempty"`
	PreviousUsage     string                  `json:"previously_verified_usage,omitempty"`
	Site              catalog.Observations    `json:"observations,omitempty"`
	MessageRef        string                  `json:"message_ref"`
	Products          []retrieval.ProductInfo `json:"available_products,omitempty"`
	Defaults          []string                `json:"group_default_products,omitempty"`
	Images            []imageRef              `json:"images,omitempty"`
	Missing           []int                   `json:"missing_images,omitempty"`
	Previous          *previousCase           `json:"previous_case,omitempty"`
	Manual            []manualSection         `json:"manual,omitempty"`
	ClientComparison  []string                `json:"client_comparison,omitempty"`
	ProductQuestions  []productQuestion       `json:"product_questions,omitempty"`
	RepairHint        string                  `json:"repair_hint,omitempty"`
	ReviewDraft       string                  `json:"review_draft,omitempty"`
	ProbeTarget       string                  `json:"probe_target,omitempty"`
	ProbeBrief        bool                    `json:"probe_brief,omitempty"`
	DiagnosticFocus   string                  `json:"diagnostic_focus,omitempty"`
	ScreenFocus       string                  `json:"screen_focus,omitempty"`
	ScreenIntake      bool                    `json:"screen_intake,omitempty"`
	ScreenTask        string                  `json:"screen_task,omitempty"`
	IncidentIntake    bool                    `json:"incident_intake,omitempty"`
	ScreenBrief       bool                    `json:"screen_brief,omitempty"`
	ScreenReviewOnly  bool                    `json:"screen_review_only,omitempty"`
	ProbeObservations *probeObservations      `json:"probe_observations,omitempty"`
	Recent            []string                `json:"recent_messages,omitempty"`
	FieldHistory      []fieldExchange         `json:"field_history,omitempty"`
	FieldResolution   bool                    `json:"field_resolution,omitempty"`
	IssueLookup       bool                    `json:"issue_lookup,omitempty"`
	IssueIndexHint    string                  `json:"issue_index_hint,omitempty"`
	History           []Issue                 `json:"checked_history,omitempty"`
	HandoffHint       string                  `json:"handoff_hint,omitempty"`
	HandoffBrief      bool                    `json:"handoff_brief,omitempty"`

	GuideDocuments  []retrieval.RelatedDocument `json:"product_guide_documents,omitempty"`
	GuideReferences []string                    `json:"product_guide_references,omitempty"`

	// Keep the current request after history and retrieved material, including on repair.
	Message string `json:"message"`
}

// For a single-product handbook only. This is a short transcript of user
// messages, never trusted observations, selected options or tool credentials.
// Only a confirmed reply saves next in this sender's session.
func (p *modelInput) remember(m ingress.Message, prior conversation, next *conversation) {
	if prior.recentReply(m) {
		p.Recent = prior.Recent
	}
	next.Recent = append(slices.Clone(p.Recent), m.Text)
	if len(next.Recent) > 3 {
		next.Recent = next.Recent[len(next.Recent)-3:]
	}
}

// A published workflow can reason over the recent conversation just as the
// field operator does. These are user reports, not scope grants or evidence.
// The transcript belongs to this sender's conversation. It is available
// even when the current wording does not establish a continuation of the
// same device or case. The case selection and evidence scopes remain local.
func (p *modelInput) fieldDialogue(m ingress.Message, prior conversation) bool {
	return prior.fieldRecentReply(m) && !newTopic.MatchString(m.Text) &&
		!p.differentProduct(prior.Site, p.Site, m.Text)
}

func (p *modelInput) rememberField(m ingress.Message, prior conversation, next *conversation) {
	if p.fieldDialogue(m, prior) {
		if len(prior.Recent) != 0 {
			p.Recent = slices.Clone(prior.Recent)
		} else if prior.Original != "" {
			p.Recent = append([]string{prior.Original}, prior.Facts...)
		}
		if prior.LastComposed && p.LastReply == "" {
			p.LastReply = previousGuidance(prior.LastGuidance)
		}
		p.FieldHistory = slices.Clone(prior.FieldHistory)
	}
	next.FieldHistory = slices.Clone(p.FieldHistory)
	next.Recent = slices.Clone(p.Recent)
	if strings.TrimSpace(m.Text) != "" {
		next.Recent = append(next.Recent, m.Text)
	}
	if len(next.Recent) > 10 {
		next.Recent = next.Recent[len(next.Recent)-10:]
	}
}

func rememberFieldExchange(next *conversation, ref, message, reply string) {
	next.FieldHistory = append(next.FieldHistory, fieldExchange{MessageRef: ref, Message: message, Reply: privacy.ManualText(previousGuidance(reply))})
	// The online worker reads up to twenty user/assistant messages. Keep
	// ten paired exchanges, including reports whose answer did not arrive.
	if len(next.FieldHistory) > 10 {
		next.FieldHistory = next.FieldHistory[len(next.FieldHistory)-10:]
	}
}

func (p modelInput) confirmedFieldResolution(m ingress.Message) bool {
	return (len(p.FieldHistory)+len(p.Recent) != 0 || p.Previous != nil) &&
		fieldResolved.MatchString(strings.TrimSpace(m.Text)) && !requestsHandoff(m)
}

const fieldResolutionReply = "收到，现场反馈问题已解决。再用原来失败的业务验证一次，确认恢复后保留当前有效配置即可。"

var fieldResolved = regexp.MustCompile(`^(?:[^。！？?\n]{1,40}(?:后|，|,))?(?:问题)?(?:已(?:经)?解决(?:了)?|已恢复正常|恢复正常了)[。！!\s]*$`)

var fieldFeedback = regexp.MustCompile(`(?:还是|仍然|依然|仍|也(?:是)?无法|也不行|未恢复|没解决|改成|改为|调整后|配置后|如图配置|测试结果|继续|补充|该两项|这两项)`)
var fieldImageComparison = regexp.MustCompile(`(?:对比|比较|对照|结合|参照)[^。！？\n]{0,30}(?:之前的图|原图|前图|上[一轮条张]+(?:图|截图)|前面(?:的)?截图)|(?:前后|两次|两张)(?:截图|图)(?:对比|对照|比较)`)

// Field checks can take longer than a message exchange. Keep explicit
// feedback eligible for two hours with the same last delivered reply.
func (prev conversation) fieldRecentReply(m ingress.Message) bool {
	return m.CreatedAt > prev.AskedAt && m.CreatedAt-prev.AskedAt <= (2*time.Hour).Milliseconds() &&
		(!m.Quoted || m.ReplyToBot && prev.ReplyID != "" && m.QuotedID == prev.ReplyID)
}

// The published workflow keeps an ordinary dialogue history. Explicit
// references, results of an attempted step and additional attachments
// can anchor the same user's incident. The caller still validates new
// attachment ownership and never carries old evidence grants forward.
func (p *modelInput) fieldContinuation(m ingress.Message, prev conversation) bool {
	if len(prev.Recent) == 0 || prev.Original == "" || len(prev.Facts) >= 8 || !prev.fieldRecentReply(m) ||
		newTopic.MatchString(m.Text) || requestsHandoff(m) || releaseUpdate.MatchString(m.Text) || p.differentProduct(prev.Site, p.Site, m.Text) {
		return false
	}
	if slices.ContainsFunc(p.Site, func(o catalog.Observation) bool { return o.Version != "" }) {
		return false
	}
	if m.Quoted && m.ReplyToBot || contextReference.MatchString(m.Text) || fieldFeedback.MatchString(m.Text) {
		return true
	}
	// A captionless new screenshot in an active field conversation is
	// context for interpretation, never confirmation of the former device.
	return strings.TrimSpace(m.Text) == "" && len(m.Images) > 0
}

const timeOfDay = `(?:早上|上午|中午|下午|傍晚|晚上|凌晨)`

var faultTime = regexp.MustCompile(`^(今天|昨天|前天|昨晚|[0-9]{1,2}月[0-9]{1,2}[号日])?` + timeOfDay + `?([0-9]{1,2}|[一二三四五六七八九十]{1,3})(点(半|[0-9]{1,2}分)?|[:：][0-9]{2})(左右)?[。.!！]?$`)
var statusTime = regexp.MustCompile(`^(?:刚才|之前|上面)(?:说的|的|那个)?\s*(?:HTTP\s*)?([45][0-9]{2})\s*只?在` + timeOfDay + `(?:出现|发生|复现)[。.!！]?$`)
var reportedStatus = regexp.MustCompile(`(?i)(?:返回|报错?|出现|状态码|HTTP)\s*[:：]?\s*([45][0-9]{2})\b`)
var versionAnswer = regexp.MustCompile(`^[vV]?[0-9]+(\.[0-9]+){0,4}\.(?:[0-9]+|[xX])$`)
var namedVersionAnswer = regexp.MustCompile(`(?i)^(.+?)\s*(?:主机|备机)?\s*(?:现场|当前|目标|升级前)?\s*(?:版本号?|版)?\s*(?:是|为|:|：)?\s*v?([0-9]+(?:\.[0-9]+){0,4}\.(?:[0-9]+|x))。?$`)

// A failed step needs both an explicit reference and an outcome. Match the
// whole response so a new question in the same message starts a fresh case.
var stepFeedback = regexp.MustCompile(`^(?:我)?(?:已(?:经)?)?(?:按(?:照)?|根据)?(?:上述|上面|刚才|之前|你(?:刚才)?(?:说|给|建议)?)的?(?:步骤|建议|方法|方案|第\s*[一二三四五六七八九十0-9]+\s*步)` +
	`(?:排查|检查|操作|处理|验证|尝试|试|做)(?:过|了|完)?(?:之后|后)?[，,\s]*(?:仍然?|还是|依旧|依然)\s*(?:报错|失败|不行|未恢复|没(?:有)?解决|无法登录|[45][0-9]{2})[。.!！]?$`)
var requestImage = regexp.MustCompile(`(?:发|提供|补|上传|贴).{0,16}(?:截图|截屏|图片|照片)`)
var linkedImage = regexp.MustCompile(`^(?:(?:按(?:照)?(?:刚才|你|上面)?的?要求)?补(?:充|发)?|这是刚才的)(?:脱敏)?(?:报错|故障|现场|界面)?(?:截图|截屏|图片|照片|图)(?:如下)?[。.!！]?$`)

// A short request may name the previous problem instead of repeating a
// product. Match the entire message, including an explicit link or outcome.
const transferAction = `(?:转(?:给)?研(?:发)?|联系研发|通知研发|请研发介入)`
const transferSuffix = `(?:处理|看看|看下|跟进|吧)?`
const transferRequest = `(?:麻烦|请)?(?:帮(?:我|忙)?)?` + transferAction + transferSuffix + `[。.!！]?$`
const transferSeparator = `[。！!，,；;\n]`

var linkedTransfer = regexp.MustCompile(`^(?:(?:就)?(?:刚才|上面|之前|前面)(?:的|这个|那个)?(?:问题|故障|情况)|这个问题)[，,\s]*(?:(?:还(?:是)?|仍然?)?(?:没(?:有)?解决|不行|未恢复)[，,\s]*)?` + transferRequest)
var failedTransfer = regexp.MustCompile(`^(?:还(?:是)?|仍然?)(?:没(?:有)?解决|不行|未恢复)[，,\s]*` + transferRequest)
var quotedTransfer = regexp.MustCompile(`^` + transferRequest)
var repeatedTransfer = regexp.MustCompile(`(?s)^(.+)` + transferSeparator + `\s*(?:` + transferRequest +
	`|(?:请问?)?(?:` + transferStatus + `|` + declineTransfer + `)[？?。！!]?$)`)
var handoffTail = regexp.MustCompile(`^[ \t]*` + transferSeparator + `\s*(.+)$`)

var handoffComma = regexp.MustCompile(`[ \t]*[,，][ \t]*`)

// Keep example payloads in the diagnostic prompt, not in the request,
// the incident summary, or the comparison with an earlier registration.
func handoffText(text string) string {
	return strings.TrimSpace(catalog.WithoutConfigExamples(text))
}

// Only fold the case of an enabled product code. Keep device names,
// version strings, and the rest of the report case sensitive.
func handoffComparison(text string, products []catalog.Product) string {
	text = handoffComma.ReplaceAllString(strings.TrimSpace(text), ",")
	id := transferProduct.FindString(text)
	if _, ok := catalog.Find(products, strings.ToLower(id)); ok {
		return strings.ToLower(id) + text[len(id):]
	}
	return text
}

func repeatedHandoffCommand(original, text string, products []catalog.Product) string {
	previous := repeatedTransfer.FindStringSubmatch(strings.TrimSpace(original))
	if previous == nil {
		return ""
	}
	tail, ok := strings.CutPrefix(text, strings.TrimSpace(previous[1]))
	if !ok {
		// Equivalent typography can retrieve a status, never renew an event.
		current := repeatedTransfer.FindStringSubmatch(text)
		if current == nil || handoffComparison(previous[1], products) != handoffComparison(current[1], products) {
			return ""
		}
		tail = text[len(current[1]):]
	}
	if command := handoffTail.FindStringSubmatch(tail); command != nil {
		return command[1]
	}
	return ""
}

// Keep a new incident followed by a standalone request separate from a
// request about the previous turn. This hint never authorizes a delivery.
var directTransfer = regexp.MustCompile(`^(.+)` + transferSeparator + `\s*` + transferRequest)
var conditionalTransfer = regexp.MustCompile(`(?:如果|假如|若|要是|假设|一旦|等到|的话)[^。！？!\n]*$`)

func directHandoffReport(m ingress.Message) string {
	if m.Quoted || len(m.Images)+len(m.QuotedImages) != 0 {
		return ""
	}
	parts := directTransfer.FindStringSubmatch(handoffText(m.Text))
	if parts == nil || !safeHandoffQuote(incidentClaimText(parts[1])) || strings.Contains(parts[1], "转研") {
		return ""
	}
	// A comma can also end a condition or a reference to the previous case.
	if _, linked := handoffReference(m); linked || conditionalTransfer.MatchString(parts[1]) || readOnlyTransfer.MatchString(parts[1]) {
		return ""
	}
	return parts[1]
}

func requestsHandoff(m ingress.Message) bool {
	text := handoffText(m.Text)
	return linkedTransfer.MatchString(text) || failedTransfer.MatchString(text) || m.Quoted && quotedTransfer.MatchString(text)
}

func (prev conversation) handoffTarget() bool {
	if prev.Question != nil || len(prev.Site) == 0 {
		return false
	}
	first := prev.Site[0]
	for _, o := range prev.Site {
		if o.ProductID == "" || o.Source == "" || o.ObjectRef == "" || o.ProductID != first.ProductID || o.ObjectRef != first.ObjectRef || o.VersionStatus == "conflict" {
			return false
		}
	}
	return true
}

var transferProduct = regexp.MustCompile(`(?i)^[a-z0-9_-]+`)

// A notification without a separate answer has no reply timestamp. An
// explicit reference can still look up the matter, never authorize a new one.
func handoffReference(m ingress.Message) (string, bool) {
	if len(m.Images)+len(m.QuotedImages) > 0 {
		return "", false
	}
	if requestsHandoff(m) {
		return "", true
	}
	text := handoffText(m.Text)
	id := transferProduct.FindString(text)
	if id == "" {
		return "", false
	}
	m.Text = strings.TrimLeft(text[len(id):], " \t，,：:")
	if requestsHandoff(m) {
		return id, true
	}
	return "", false
}

func (prev conversation) handoffRequest(m ingress.Message) bool {
	id, ref := handoffReference(m)
	return ref && prev.handoffTarget() && prev.recentReply(m) && (id == "" || strings.EqualFold(id, prev.Site[0].ProductID))
}

var (
	newTopic = regexp.MustCompile(`另(?:外)?(?:一|有)?(?:个|台|款)?(?:问题|产品|设备|网关|客户)|换(?:个|一台)(?:话题|问题|产品|设备)|(?:换|切)到(?:主机|备机|另|其他)|另外[，, ]|新问题`)
	// A demonstrative reference can be interpreted against recent user
	// questions without assuming a product, version or accepted prescription.
	contextReference = regexp.MustCompile(`(?:这|该|上述|前述|之前提到的)(?:[一二两三四五六七八九十0-9几]+)(?:项|条|个)|^(?:那其实|接着问|继续问)`)
	// A release mentioned without a product cannot confirm a new version,
	// but it rules out reusing the old one. Bare IPs and HTTP codes do not.
	releaseUpdate      = regexp.MustCompile(`(?:版本号?\s*(?:是|为|[:：]|改为)?|[升降]级(?:到|至|为)了?)\s*[vV]?[0-9]+\.(?:[0-9]+|[xX])`)
	observedStep       = regexp.MustCompile(`刚才|查到了|重新打开|重试|复测|再试|成功|未生效|没生效|(?:仍然?|还是|依然|依旧)(?:没(?:有)?看到|看不到|找不到)`)
	observedState      = regexp.MustCompile(`仍然?|还是|依然|已经|依旧|无效|接着问|只测了|已(?:打开|开启|关闭)`)
	stepObject         = regexp.MustCompile(`(?i)保存|发布|配置|回退|复测|证书|登录|网关地址|接口|路由|资源|后端|请求|节点|代理|日志|客户端|host|http|vpn|dns`)
	stepQuestion       = regexp.MustCompile(`^(?:那|那么|请问|接下来)?(?:然后呢|下一步(?:呢|怎么(?:做|操作|查|排查))?|接下来呢|第\s*[一二三四五六七八九十0-9]+\s*步(?:呢|怎么(?:做|操作|查)|在哪里)|(?:怎么|如何)(?:确认生效|验证(?:是否生效)?|复测|回退|恢复原值)|这个(?:在哪(?:里)?|怎么(?:看|查|验证|操作)))(?:呢)?[？?。！!]?$`)
	imageSelection     = regexp.MustCompile(`^(?:选|选择|看|是)?\s*(?:图|第)\s*([1-4一二三四])\s*(?:张(?:截图|图片|图)?|台)?[。.!！]?$`)
	displayReply       = regexp.MustCompile(`^(?:页面|管理台)?右上角\s*(?:显示|标注)(?:的)?(?:是|为|[：:])?\s*[vV]?[0-9]{1,3}\.[0-9]{1,3}[。.]?$`)
	menuContext        = regexp.MustCompile(`菜单|页面|管理台|管理界面|入口|右上角`)
	menuQuestion       = regexp.MustCompile(`菜单|入口|什么位置|在哪里|在哪儿|找不到|看不到|没(?:有)?看到`)
	ambiguousMenu      = regexp.MustCompile(`工单|附件|截图|样例|示例|计划|目标版本|主备|双机|[两多几]台|#\d+|\d+\.\d+`)
	menuVersionField   = regexp.MustCompile(`(?i)((?:当前|本机|现场)?(?:后台|设备)(?:输出|返回)(?:里|中)?[：:\s]*)?["\x60]?upgradeVersion["\x60]?\s*(?:是|为|[=:：])\s*["\x60]?v?(\d+(?:\.\d+){1,6})["\x60]?`)
	menuVersionRequest = regexp.MustCompile(`(?i)(?:补充|提供|回传|发来|贴出|告知)[^，,。；;！？\n]{0,32}\bupgradeVersion\b`)
	menuHistoryAnswer  = regexp.MustCompile(`^(?:[「“]?升级后的版本[」”]?\s*(?:是|为|[:：=])?\s*)?[vV]?(\d+(?:\.\d+){3})[。.]?$`)
	menuFeedback       = regexp.MustCompile(`^(?:我?(?:确认)?登录的?(?:是|为)\s*([\w.-]+)[，,。；;\s]+)?(?:展开[“「"]?[\p{Han}\w ]{1,24}[”」"]?后[，,\s]*)?` +
		`(?:还是|仍然?|依旧|依然)(?:没(?:有)?看到|看不到|找不到)[“「"]?([\p{Han}\w]{2,24})[”」"]?$`)
)

// Only a single product backed by approved, current documents can anchor
// a later report. The product itself is not an observed device or release.
func (tools *turnTools) menuProduct() string {
	id, scope := tools.menuScope()
	if scope != "all" {
		return ""
	}
	return id
}

// A confirmed device may use its own version's menu rows, but cannot
// establish an unversioned menu anchor for a later device.
func (tools *turnTools) menuScope() (string, string) {
	if !menuQuestion.MatchString(tools.question) || tools.otherCall || len(tools.site) > 1 || len(tools.sources)+len(tools.history)+len(tools.issueNotices) != 0 {
		return "", ""
	}
	var id string
	for _, c := range tools.evidence {
		if c.product == "" || id != "" && id != c.product || c.role != "current" ||
			c.item.SourceType != "document" || c.item.ReviewStatus != "approved" {
			return "", ""
		}
		id = c.product
	}
	for _, o := range tools.site {
		if o.ProductID != id || catalog.Role(o.Role) != "current" || o.VersionStatus == "conflict" || o.ObjectRef != id+"-1" {
			return "", ""
		}
		if o.Version != "" {
			if o.VersionStatus != "confirmed" {
				return "", ""
			}
			return id, o.Version
		}
	}
	return id, "all"
}

func (p *modelInput) observeMenuVersion(m ingress.Message, prev conversation, field []string) bool {
	// The field can precede or follow the symptom. Only an explicit request
	// for this field permits an otherwise unqualified reply. No version is
	// ever read out of the last answer, its citations or the display label.
	rest := strings.Trim(strings.Replace(m.Text, field[0], "", 1), " ，,。；;！!\t\r\n")
	last, _, _ := strings.Cut(prev.LastGuidance, "〔")
	if (rest == "" || field[1] == "") && !menuVersionRequest.MatchString(last) {
		return false
	}
	if rest != "" {
		match := menuFeedback.FindStringSubmatch(rest)
		if match == nil || !strings.Contains(prev.Original, match[2]) {
			return false
		}
	}
	return p.bindMenuVersion(m, prev, field[2])
}

func (p *modelInput) bindMenuVersion(m ingress.Message, prev conversation, version string) bool {
	id := prev.MenuProduct
	if id == "" || !prev.LastComposed && prev.ProbeRequest != menuReleaseCheck || strings.Count(version, ".") != 3 ||
		len(p.Site) != 0 || len(m.Images)+len(m.QuotedImages) != 0 || p.MessageRef == "" ||
		deviceLabel.MatchString(prev.Original) || ambiguousMenu.MatchString(prev.Original) || !p.onlyProduct(id, prev.Original) {
		return false
	}
	p.Site = catalog.Observations{{ProductID: id, ObjectRef: id + "-1", Role: "current", Version: version, Source: p.MessageRef, At: m.CreatedAt}}
	return true
}

// Some bare product names do not create an observation. A second product
// still rules out carrying the previous identity forward.
func (p *modelInput) onlyProduct(id, text string) bool {
	text = strings.ToLower(text)
	active := false
	for _, other := range p.Products {
		if other.ID == id {
			active = true
			continue
		}
		names := append([]string{other.ID, other.Name}, other.Aliases...)
		scope := catalog.WithoutLogExamples(text, names)
		for _, name := range names {
			if name != "" && strings.Contains(scope, strings.ToLower(name)) {
				return false
			}
		}
	}
	return active
}

var productListRequest = regexp.MustCompile(`^(?:请)?(?:发(?:一下|给我)?|显示|查看)?产品列表[。！!]?$`)

const productScopeQuestion = "请补充产品名称、简称或型号。"

// Only a whole message made of generic support terms can be answered
// before the model runs. Leave versions, error codes and specific objects
// to the agent, even if the symptom itself is generic.
var genericProductQuestion = regexp.MustCompile(`^(?:请问[，,]?)?(?:` +
	`(?:内网|外网)?(?:SSLVPN|SSL|VPN)?(?:网关|管理系统|后台|服务|功能)?` +
	`(?:访问(?:资源|后台)?|登录)?(?:提示)?(?:连接|配置)?(?:一直|总是)?` +
	`(?:失败|异常|报错|超时|登录不了|登录不上|连接不上|打不开|用不了)(?:[，,]?(?:怎么|如何)(?:办|处理|排查))?` +
	`|最新版(?:怎么|如何)升级|(?:怎么|如何)升级到最新版)[。？！?!]?$`)

func (p *modelInput) needsProduct(m ingress.Message) bool {
	if len(p.Products) < 2 || len(p.Defaults) == 1 || p.Previous != nil || len(p.Site)+len(p.Matters) > 0 ||
		m.Quoted || len(m.Images)+len(m.QuotedImages) > 0 {
		return false
	}
	return genericProductQuestion.MatchString(strings.ToUpper(strings.Join(strings.Fields(m.Text), "")))
}

// Only ask once, on a direct answer to the generic product question.
// An unbound version in prose is still a reason not to ask for it again.
func (p *modelInput) missingInstalledVersion(m ingress.Message, prior conversation, previousSeq int64) bool {
	return p.Previous != nil && prior.AcceptedSeq == previousSeq && prior.Question != nil &&
		prior.Question.Question == productScopeQuestion && len(prior.Facts) == 0 &&
		len(prior.Pictures) == 0 && p.confirmsProduct(m, prior) && p.Site[0].Version == "" &&
		!strings.ContainsAny(m.Text, "0123456789版") && !deviceLabel.MatchString(m.Text)
}

func (prev conversation) pendingProduct(m ingress.Message) bool {
	return prev.Question != nil && (prev.Question.Field == "product" || prev.Question.Field == "product_id") && prev.recentReply(m)
}

func (prev conversation) recentReply(m ingress.Message) bool {
	start := prev.AskedAt
	if prev.ProductAskedAt != 0 {
		start = prev.ProductAskedAt
	}
	return m.CreatedAt > prev.AskedAt && m.CreatedAt-start <= (10*time.Minute).Milliseconds() &&
		(!m.Quoted || m.ReplyToBot && prev.ReplyID != "" && m.QuotedID == prev.ReplyID)
}

// A quote of the last delivered fallback identifies the user's own case.
// It grants no access to a rejected draft, an old screenshot or tool IDs.
func (p *modelInput) quotesUnresolved(m ingress.Message, prev conversation) bool {
	return prev.HandoffOnly && prev.recentReply(m) && m.Quoted && m.ReplyToBot &&
		len(prev.Facts) < 8 && len(prev.Pictures)+len(m.Images)+len(m.QuotedImages) == 0 &&
		!requestsHandoff(m) && !newTopic.MatchString(m.Text) && !releaseUpdate.MatchString(m.Text) &&
		!p.differentProduct(prev.Site, p.Site, m.Text) && !slices.ContainsFunc(p.Site, func(o catalog.Observation) bool { return o.Version != "" })
}

// Both turns must independently identify the same diagnostic. A fallback
// cannot supply a missing product, device, version, or answer to a short reply.
func (p *modelInput) continuesDiagnostic(m ingress.Message, prev conversation) bool {
	text := strings.TrimSpace(m.Text)
	if !prev.UnresolvedDiagnostic || !prev.recentReply(m) || len(prev.Facts) >= 8 ||
		m.Quoted || len(m.Images)+len(m.QuotedImages) != 0 || requestsHandoff(m) ||
		newTopic.MatchString(text) || text == strings.TrimSpace(prev.Original) ||
		!observedState.MatchString(text) && !observedStep.MatchString(text) {
		return false
	}
	topic := diagnosticLookup(text)
	if topic.query == "" || topic.query != diagnosticLookup(prev.Original).query {
		return false
	}
	scope := prev.Original + "\n" + text
	if !p.onlyProduct("nsag", scope) || otherDiagnosticGateway.MatchString(text) || certificateIssuer.MatchString(text) ||
		ticketMention.MatchString(text) || strings.Contains(text, "工单") || strings.Contains(text, "源码") ||
		strings.Contains(text, "转研") || strings.Contains(text, "研发") || len(clientsIn(text)) != 0 ||
		deploymentChange.MatchString(scope) || releaseUpdate.MatchString(text) || len(p.Site) != len(prev.Site) ||
		!slices.Equal(deviceLabel.FindAllString(text, -1), deviceLabel.FindAllString(prev.Original, -1)) {
		return false
	}
	if len(p.Site) == 0 {
		return len(p.Defaults) == 1 && p.Defaults[0] == "nsag" && !deploymentRelease.MatchString(scope)
	}
	if len(p.Site) != 1 {
		return false
	}
	old, now := prev.Site[0], p.Site[0]
	if now.ProductID != "nsag" || catalog.Role(now.Role) != "current" || now.ObjectRef != old.ObjectRef || now.Version != old.Version {
		return false
	}
	if now.Version == "" {
		return !deploymentRelease.MatchString(scope)
	}
	// A second, unbound release may be omitted by the product parser.
	return len(deploymentRelease.FindAllString(prev.Original, 2)) == 1 && len(deploymentRelease.FindAllString(text, 2)) == 1
}

var (
	patchName      = regexp.MustCompile(`(?i)\bpatch\d+\b`)
	packageRelease = regexp.MustCompile(`\b\d+(?:\.\d+){3}\b`)
	upgradeOutcome = regexp.MustCompile(`升级(?:记录|历史)[^。\n]{0,96}(?:成功|失败)`)
)

// A returned package can answer a question about a specific patch. A shared
// patch number on a different release must not carry a conversation across.
// This check never turns an installer name or an image tag into an observation.
func patchFeedback(question, text string) bool {
	if !upgradeOutcome.MatchString(text) {
		return false
	}
	for _, pattern := range []*regexp.Regexp{patchName, packageRelease} {
		values := pattern.FindAllString(question+"\n"+text, -1)
		if len(values) < 2 || !pattern.MatchString(question) || !pattern.MatchString(text) ||
			slices.ContainsFunc(values, func(v string) bool { return !strings.EqualFold(v, values[0]) }) {
			return false
		}
	}
	return true
}

const (
	wiringCheck = "接线方案还需核实。请先保留现网管理和业务通路，暂不改线。\n\n" +
		"1. 分别记录两端管理口和业务口的接口、实地址与掩码，标出空闲接口。\n" +
		"2. 确认心跳走哪条链路，是否需要独立接口和浮动地址。核对拟用地址是否冲突。\n" +
		"3. 确认配置备份、同步方向、变更窗口和回退条件。条件未确认前先不操作。\n\n" +
		loadCheck
	loadCheck        = "目前哪台设备在承载业务？如果两台都未上线，也请说明。"
	menuReleaseCheck = "本轮未能核实菜单入口。请补充这台 NSAG 的完整安装版本号，以便核对菜单位置和显示条件。"
	wiringBasisCheck = "请继续保留现有管理和业务通路。为核对同步方向，组建时以哪台设备的配置为准？"
	wiringReview     = "接线方案仍需核实。请保留原有管理和业务通路，核对两端备份、同步方向和回退条件。条件未确认前先不操作。"
	loadField        = "当前承载业务的设备"
	basisField       = "组建时的配置基准"
	accessCheck      = "目前还无法核实具体接入方案。请保留原有管理通道，暂不扩大管理入口的访问范围。请补充用途和访问来源、目标是本机还是另一台管理台，以及管理员用 UKey 还是用口令？"
	keyCheck         = "请先保留原有管理通道，暂不扩大管理入口的访问范围。为核对 UKey 的认证环节，请确认是打开页面前就要选证书，还是到了登录页才用 UKey 签名？"
	commandCheck     = "仅凭命令报错还不能判断服务是否异常。请先保留运行状态，核对命令适用的版本和实际部署的组件。\n\n只有这条命令报错，还是管理台登录或业务访问也受影响？"
	commandStatus    = `(?:(?:只有|仅有?|只是)(?:这条)?命令报错|(?:管理台(?:登录|访问)?|业务(?:访问)?)(?:也|仍然?|都)?(?:正常|异常|失败|超时|受影响|不受影响|不可用|无法登录))`
)

var (
	commandImpact  = regexp.MustCompile(`^` + commandStatus + `(?:[，, ]+` + commandStatus + `)?[。.]?$`)
	impactQuestion = regexp.MustCompile(`(?:管理台登录|业务访问|业务)[^。！？?\n]{0,20}(?:正常|受影响|异常)[？?]`)
	// Never borrow a status from the next clause to qualify the first device.
	siteLoad    = regexp.MustCompile(`^(?:目前|现在|现场)?(?:这)?(?:两台|一台|主机|备机|主节点|备节点|两边|设备)[^，,；;。？！?！\s]{0,24}(?:在用|在线|承载业务|跑业务|有业务|新设备|没接线|未上线|没上线)[^。？！?！\n]{0,32}[。.]?$`)
	standbyLoad = regexp.MustCompile(`^(?:目前|现在|当前)?(?:业务(?:目前|现在|当前)?(?:跑)?在(主|备)(?:机|节点)上?|(主|备)(?:机|节点)(?:目前|现在|当前)?(?:正在|在)(?:跑(?:业务)?|承载业务))` +
		`(?:[，,；;]\s*(主|备)(?:机|节点)(?:还)?(?:没|未)(?:上线|接线))?[。.]?$`)
	standbyBasis      = regexp.MustCompile(`^以(主机|备机|主节点|备节点)的为准[。.]?$`)
	loadQuestion      = regexp.MustCompile(`(?:哪一?[台端]|是否|有没有|有无)[^，,。；;！？?\n]{0,12}(?:在用|承载(?:现有|现网)?业务|跑业务|有业务)[^。；;！？?\n]{0,30}[？?]`)
	siteNode          = regexp.MustCompile(`^(?:主机|备机|主节点|备节点)[。.]?$`)
	nodeQuestion      = regexp.MustCompile(`(?:^|[。！\n])\s*(?:请(?:先)?确认|请问)?(?:目前|现在|当前)?哪一?[台端](?:设备|机器|网关)?(?:目前|现在|当前)?(?:正在|在)?(?:承载(?:现有|现网)?业务|跑业务|在用|有业务)[？?]`)
	basisQuestion     = regexp.MustCompile(`(?:以|沿用|保留)哪一?[台端](?:设备|机器|网关)?的?配置(?:为准)?[？?]`)
	basisOnly         = regexp.MustCompile(`(?:^|[。！\n])\s*(?:请(?:先)?确认|请问)?(?:组建时|最终)?` + basisQuestion.String())
	siteBasis         = regexp.MustCompile(`^(?:以|沿用|保留)?(主机|备机|主节点|备节点)(?:的?配置)?(?:为准)?[。.]?$`)
	explicitBasis     = regexp.MustCompile(`(?:^|[，,；;])\s*以(?:主机|备机|主节点|备节点)(?:的?配置)?为准[。.]?$`)
	accessOrigin      = regexp.MustCompile(`外地|远程|异地|公网|内网|本地`)
	accessDestination = regexp.MustCompile(`(?i)(?:本机|本台|这台|另一台|对端)[ \t]*(?:NSAG[ \t]*)?的?` + managementPage)
)

// Only these specific host questions can accept a short site description.
// They are never eligible for replay as approved steps or for SDK resume.
var siteChecks = map[string]func(string) bool{
	commandCheck:     commandImpact.MatchString,
	wiringCheck:      siteLoad.MatchString,
	loadCheck:        siteLoad.MatchString,
	wiringBasisCheck: siteBasis.MatchString,
	accessCheck: func(s string) bool {
		return accessMethod.MatchString(s) || accessScopeAnswer(s)
	},
	accessScopeCheck: accessScopeAnswer,
	accessLoginCheck: accessMethod.MatchString,
	keyCheck:         keyStage.MatchString,
}

func deploymentLoad(original, answer string) bool {
	return wiringPlan.MatchString(original) && !ambiguousDeployment.MatchString(original) && siteLoad.MatchString(answer)
}

// A node name alone answers only the specific question that was delivered.
// Keep the label with the answer when that question drops out of history.
func standbyReplyField(original, reply, answer string) string {
	if deploymentMode(original) != "热备" {
		return ""
	}
	body, _, _ := strings.Cut(reply, "〔")
	body = inlineText(body)
	if strings.Count(body, "？")+strings.Count(body, "?") != 1 {
		return ""
	}
	switch {
	case reply == wiringCheck || nodeQuestion.MatchString(body):
		if siteNode.MatchString(answer) || reportedActiveNode(answer) != "" {
			return loadField
		}
	case reply == wiringBasisCheck || basisOnly.MatchString(body):
		if siteBasis.MatchString(answer) || standbyBasis.MatchString(answer) {
			return basisField
		}
	}
	return ""
}

// The optional offline node must differ from the active one.
func reportedActiveNode(text string) string {
	if nodes := standbyLoad.FindStringSubmatch(strings.TrimSpace(text)); nodes != nil &&
		(nodes[3] == "" || nodes[3] != nodes[1] && nodes[3] != nodes[2]) {
		return nodes[1] + nodes[2] + "机"
	}
	return ""
}

func (prev *previousCase) activeNode() string {
	facts := prev.Facts
	// A follow-up asking for the wiring checklist does not answer the
	// load question. Keep it in history and defer any site-specific or
	// potentially conflicting update to the normal review.
	if len(facts) == 2 && deploymentMode(facts[0]) == "热备" && planTopics.MatchString(facts[0]) &&
		!siteConstraints.MatchString(facts[0]) && strings.ContainsAny(facts[0], "?？") {
		facts = facts[1:]
	}
	if len(facts) != 1 || deploymentMode(prev.Original) != "热备" {
		return ""
	}
	active, labelled := strings.CutPrefix(facts[0], loadField+"：")
	if !labelled {
		return reportedActiveNode(active)
	}
	active = strings.TrimSpace(active)
	if !siteNode.MatchString(active) {
		return ""
	}
	return strings.TrimRight(active, "。.")
}

// After a delivered plan, collecting the two site facts requires no new
// product claims. Never turn a proposed source into a synchronization order.
func standbyBasisPrompt(active string) string {
	return "当前由" + active + "承载业务。请保留现网管理和业务通路。组建时以哪台设备的配置为准？"
}

const standbyDifferencePrompt = "两端有哪些配置差异？请优先说明现网业务依赖、但另一端缺少的资源或策略。"

var standbyDifference = regexp.MustCompile(`(?:主机|备机|主节点|备节点|两端|两台|主备)[^。！？?\n]{0,50}(?:` +
	`(?:配置|资源|策略|同步)[^。！？?\n]{0,30}(?:差异|缺|不同|不一致|同步|覆盖)|(?:缺|没有|少了)[^。！？?\n]{0,25}(?:资源|策略|配置))`)

func (p *modelInput) standbyConfirmation(next *conversation, deliveredPlan bool) string {
	if p.Previous == nil || len(p.Images)+len(p.Missing) != 0 {
		return ""
	}
	switch p.standbyField(p.Message) {
	case loadField:
		if deliveredPlan && p.Previous.Question == nil {
			report := previousCase{Original: next.Original, Facts: next.Facts}
			if active := report.activeNode(); active != "" {
				return standbyBasisPrompt(active)
			}
		}
	case basisField:
		if p.Previous.activeNode() != "" {
			return p.wiringRequest(next.Original, p.Message) + "\n\n" + standbyDifferencePrompt
		}
	}
	return ""
}

// After a recorded load answer, an explicit configuration choice identifies
// its own field regardless of how the last delivered guidance was worded.
// Bare nodes and additional instructions still need the normal checks.
func (prev *previousCase) basisAfterLoad(answer string) bool {
	return prev.Question == nil && siteBasis.MatchString(answer) && explicitBasis.MatchString(answer) && prev.activeNode() != ""
}

func (p *modelInput) standbyField(answer string) string {
	if p.Previous == nil || p.Previous.Selected != nil || len(p.Images) != 0 {
		return ""
	}
	answer = strings.TrimSpace(answer)
	if p.Previous.basisAfterLoad(answer) {
		return basisField
	}
	reply := p.LastReply
	if q := p.Previous.Question; q != nil {
		if q.Field != "purpose" && q.Field != "affected_object" {
			return ""
		}
		reply = q.Question
	}
	return standbyReplyField(p.Previous.Original, reply, answer)
}

// Keep the load report separate from permission to use either device as
// the configuration source. Ask only for the detail still missing.
func (p *modelInput) wiringRequest(original, message string) string {
	text := strings.TrimSpace(message)
	field := p.standbyField(text)
	switch {
	case field == basisField || p.LastReply == wiringBasisCheck && siteBasis.MatchString(text):
		// Only repeat a labelled answer to the delivered load question.
		// Choosing a basis does not authorize changing the active node.
		if field == basisField {
			active := p.Previous.activeNode()
			source := siteBasis.FindStringSubmatch(text)
			if source == nil {
				source = standbyBasis.FindStringSubmatch(text)
			}
			if active != "" && source != nil {
				return "当前由" + active + "承载业务，拟以" + source[1] + "配置为准。先保留现网管理和业务通路，暂不覆盖配置或切换。\n\n" +
					"1. 分别备份两端配置，逐项比对管理入口、业务资源、策略和路由差异，标出现网依赖。\n" +
					"2. 选择基准不代表已确认同步方向。按现场版本核对哪些配置会同步、哪些需各端保留。拟用配置缺少现网依赖时先停止组建。\n" +
					"3. 确认维护窗口、回退条件和两端恢复办法，约定变更后复验管理登录、原有业务与接管。"
			}
		}
		return wiringReview
	case field == loadField || original != message && deploymentLoad(original, text):
		if explicitBasis.MatchString(text) {
			return wiringReview
		}
		return wiringBasisCheck
	case wiringPlan.MatchString(text):
		return wiringCheck
	}
	return ""
}

// The blank-page check accepts one redacted failure row with or without
// the login stage. Do not infer a stage or an HTTP cause from a bare path.
const blankStage = `(?:是|在|从)?登录(?:之)?[前后](?:就|才|一直|开始)?(?:白屏|空白|一片空白)?(?:了)?`

var (
	incidentStageAsk = regexp.MustCompile(`登录(?:之)?前.{0,24}登录(?:之)?后|登录(?:之)?后.{0,24}登录(?:之)?前`)
	incidentErrorAsk = regexp.MustCompile(`错误码|报错(?:原文|文字|内容)|错误(?:原文|提示)|触发.{0,16}操作`)
	incidentCode     = regexp.MustCompile(`^(?:错误码[ \t]+[A-Za-z0-9_-]{2,24}|[Ee][0-9]{2,10})[。.]?$`)
	blankStageReply  = regexp.MustCompile(`(?i)^(?:` + blankStage + `|(?:` + blankStage + `[，,。 \t]+)?(?:` +
		requestMethodPath + `|/[a-z0-9._~%/-]*)[ \t]+(?:返回[ \t]*|HTTP[ \t]+)?[45][0-9]{2})[。.]?$`)
	errorDetailReply = regexp.MustCompile(`^(?:(?:在)?[^，。？！,!?；;\n]{1,20}时(?:报错|提示)|(?:原始|完整)?(?:错误码|报错|错误提示)(?:是|为|[：:]))[^，。？！,!?；;\n]{1,80}[。.]?$`)
)

// A question in a citation title cannot invite a follow-up.
func siteFeedback(original, reply, answer string) bool {
	body, _, _ := strings.Cut(reply, "〔")
	if briefIncident.MatchString(strings.TrimSpace(original)) {
		if strings.Contains(original, "管理") {
			return incidentStageAsk.MatchString(body) && blankStageReply.MatchString(answer)
		}
		if strings.Contains(body, "错误码") && incidentCode.MatchString(answer) {
			return true
		}
		return incidentErrorAsk.MatchString(body) && !strings.Contains(answer, "另") &&
			!deviceLabel.MatchString(answer) && errorDetailReply.MatchString(answer)
	}
	if commandFailure.MatchString(original) && commandImpact.MatchString(answer) {
		return strings.Contains(answer, "命令报错") || impactQuestion.MatchString(inlineText(body))
	}
	return standbyReplyField(original, reply, answer) != "" ||
		deploymentLoad(original, answer) && loadQuestion.MatchString(inlineText(body)) ||
		accessFeedback(original, reply, answer)
}

var deploymentChange = regexp.MustCompile(`(?i)patch|补丁|build|构建号|定制|[升降]级|迁移|(?:另|换)(?:一|外)?(?:组|对|套|批|现场)`)
var deploymentRelease = regexp.MustCompile(`\d+(?:\.\d+){2,}`)

// Repeating a release is normally a fresh question. A verified reply or
// explicit follow-up may narrow the same plan without borrowing its version.
func (p *modelInput) sameDeployment(m ingress.Message, prev conversation, mode string) bool {
	if !prev.LastComposed || !m.Quoted && !strings.HasPrefix(strings.TrimSpace(m.Text), "接着问") ||
		len(prev.Site) != 1 || len(p.Site) != 1 || len(prev.Pictures)+len(m.Images)+len(m.QuotedImages) != 0 ||
		deploymentMode(m.Text) != mode || deploymentChange.MatchString(prev.Original) {
		return false
	}
	old, now := prev.Site[0], p.Site[0]
	return old.ProductID == "nsag" && now.ProductID == old.ProductID && p.onlyProduct(old.ProductID, prev.Original+"\n"+m.Text) &&
		old.VersionStatus == "confirmed" && (old.VersionGranularity == "version" || old.VersionGranularity == "exact") &&
		now.Version == old.Version &&
		old.ObjectRef != "" && now.ObjectRef == old.ObjectRef && catalog.Role(old.Role) == "current" && catalog.Role(now.Role) == "current" &&
		old.Build == "" && old.Branch == "" && now.Build == "" && now.Branch == "" &&
		now.Source != "" && now.Source == p.MessageRef && now.At == m.CreatedAt && len(deploymentRelease.FindAllString(m.Text, 2)) == 1
}

// A corrected version and a new diagnostic target can arrive together.
// Resolve only the same pair. Earlier packet observations and the former
// target are not observations of the new path.
var samePairProbe = regexp.MustCompile(`(?i)^(?:还是|仍是|仍然是)?同一对\s*(?:NSAG\s*)?(?:网关|设备)?[，,。；; ]+\s*(?:(?:当前|现场)?版本号?\s*(?:更正为|纠正为)\s*v?(\d+\.\d+\.\d+\.\d+)\s*[，,。；; ]+\s*)?(?:先|暂时)?不查(心跳(?:链路)?|后端(?:访问)?)了?\s*[，,。；; ]+\s*(?:改查|改为查|转查)(.+)$`)

func (p *modelInput) redirectProbe(m ingress.Message, prev conversation) string {
	if m.Quoted || len(m.Images)+len(m.QuotedImages)+len(prev.Pictures) != 0 ||
		!prev.recentReply(m) || len(p.Site) > 1 ||
		newTopic.MatchString(m.Text) || requestsHandoff(m) || p.MessageRef == "" {
		return ""
	}
	parts := samePairProbe.FindStringSubmatch(strings.TrimSpace(m.Text))
	if parts == nil || !p.onlyProduct("nsag", m.Text) {
		return ""
	}
	old, ok := probeDevice(prev.Site)
	if !ok || old.Node != "" || !pairedProbe.MatchString(prev.Original) || m.CreatedAt <= old.At {
		return ""
	}
	from, to := peerLink, applicationEndpoint
	if strings.HasPrefix(parts[2], "后端") {
		from, to = to, from
	}
	if currentProbe(prev.Original, prev.Facts) != from || diagnosticTarget(parts[3]) != to {
		return ""
	}
	if !prev.LastComposed && (prev.ProbeRequest == "" ||
		prev.ProbeRequest != prev.probeTimeout() && prev.ProbeRequest != prev.probeFailure(invalidProbe) &&
			prev.ProbeRequest != from.fallback(prev.Original+"\n"+strings.Join(prev.Facts, "\n"))) {
		return ""
	}
	if len(p.Site) == 1 {
		now := p.Site[0]
		if now.ProductID != old.ProductID || now.ObjectRef != old.ObjectRef || now.Node != "" ||
			catalog.Role(now.Role) != "current" || now.Version != "" && now.Version != parts[1] ||
			now.Source != p.MessageRef || now.At != m.CreatedAt {
			return ""
		}
	}
	version := parts[1]
	if deploymentRelease.MatchString(parts[3]) {
		return ""
	}
	if version != "" {
		if catalog.NSAGIndexRef(version) == "" {
			return ""
		}
		old = catalog.Observation{ProductID: old.ProductID, ObjectRef: old.ObjectRef, Role: "current",
			Version: version, Source: p.MessageRef, At: m.CreatedAt}
	}
	p.Site = catalog.Observations{old}
	return strings.TrimSpace(parts[3])
}

// Reuse only the authenticated, delivered reply in this user's session.
// Never use quoted callback content or infer a version from a screenshot.
func (p *modelInput) continueGuidance(m ingress.Message, prev conversation) *previousCase {
	if prev.Question != nil || (prev.LastGuidance == "" && prev.ProbeRequest == "") || len(prev.Facts) >= 8 || requestsHandoff(m) ||
		!prev.recentReply(m) ||
		newTopic.MatchString(m.Text) || p.differentProduct(prev.Site, p.Site, m.Text) {
		return nil
	}
	if prev.MenuProduct == "nsag" && missingMenu.MatchString(strings.ReplaceAll(prev.Original, " ", "")) {
		if prev.ProbeRequest == menuReleaseCheck {
			version := strings.TrimSpace(m.Text)
			if catalog.NSAGIndexRef(version) != "" && p.bindMenuVersion(m, prev, version) {
				return &previousCase{Original: prev.Original, Facts: prev.Facts}
			}
			return nil
		}
		body, _, _ := strings.Cut(prev.LastGuidance, "〔")
		if answer := menuHistoryAnswer.FindStringSubmatch(strings.TrimSpace(m.Text)); answer != nil &&
			strings.HasSuffix(strings.TrimSpace(body), menuBaseCheck) && catalog.NSAGIndexRef(answer[1]) != "" &&
			p.bindMenuVersion(m, prev, answer[1]) {
			return &previousCase{Original: prev.Original, Facts: prev.Facts}
		}
	}
	if mode := deploymentMode(prev.Original); mode != "" {
		// A release with an attached patch can parse as a product mention
		// only. Don't let the ordinary quoted-reply path restore the base.
		if deploymentChange.MatchString(m.Text) {
			return nil
		}
		if len(p.Site) == 1 && p.Site[0].Version != "" {
			if !p.sameDeployment(m, prev, mode) {
				return nil
			}
			return &previousCase{Original: prev.Original, Facts: prev.Facts}
		}
	}
	if releaseUpdate.MatchString(m.Text) {
		return nil
	}
	if prev.accessVersionReply(m.Text) {
		text := strings.TrimSpace(m.Text)
		if len(m.Images)+len(m.QuotedImages) != 0 || !needsAccessVersion(prev.Site) || !managementAccess.MatchString(prev.Original) {
			return nil
		}
		if len(p.Site) == 1 {
			o, parts := p.Site[0], namedVersionAnswer.FindStringSubmatch(text)
			if parts == nil || p.exactProduct(parts[1]) != "nsag" || parts[2] != o.Version || o.Source != p.MessageRef ||
				o.At != m.CreatedAt || o.ObjectRef != prev.Site[0].ObjectRef || o.ProductID != "nsag" || catalog.Role(o.Role) != "current" || o.VersionStatus == "conflict" {
				return nil
			}
			text = o.Version
		} else if len(p.Site) != 0 {
			return nil
		}
		if !accessRelease.MatchString(text) || prev.ProbeRequest == "" && catalog.NSAGIndexRef(strings.TrimLeft(text, "vV")) == "" {
			return nil
		}
		return &previousCase{Original: prev.Original, Facts: prev.Facts}
	}
	for _, o := range p.Site {
		if o.Version != "" {
			return nil
		}
	}
	out := &previousCase{Original: prev.Original, Facts: prev.Facts}
	// A question about the field, or progress in an unrelated workflow,
	// still follows the ordinary continuation rules below.
	if field := menuVersionField.FindStringSubmatch(m.Text); field != nil &&
		(menuQuestion.MatchString(prev.Original) || displayReply.MatchString(strings.TrimSpace(prev.Original))) {
		if !p.observeMenuVersion(m, prev, field) {
			return nil
		}
		return out
	}
	// These prompts were delivered without a verified plan. Accept an
	// answer to that specific question, not a repeat or a vague next step.
	if prev.ProbeRequest != "" && len(m.Images)+len(m.QuotedImages)+len(p.Site) == 0 {
		text := strings.TrimSpace(m.Text)
		if active := out.activeNode(); active != "" && prev.ProbeRequest == standbyBasisPrompt(active) &&
			standbyReplyField(prev.Original, prev.ProbeRequest, text) == basisField {
			return out
		}
		if strings.HasSuffix(prev.ProbeRequest, standbyDifferencePrompt) && standbyDifference.MatchString(text) {
			return out
		}
	}
	if check := siteChecks[prev.ProbeRequest]; check != nil {
		text := strings.TrimSpace(m.Text)
		if len(m.Images)+len(m.QuotedImages) == 0 &&
			(check(text) || standbyReplyField(prev.Original, prev.ProbeRequest, text) != "") {
			return out
		}
		return nil
	}
	// Let screenCandidate validate the new attachment and its version,
	// including when the operator quotes the delivered answer.
	if len(m.Images) == 1 && confirmsScreenCaption(m.Text) {
		return nil
	}
	if m.Quoted {
		return out
	}
	text := strings.TrimSpace(m.Text)
	if len(m.Images) > 0 {
		// A bare image can be a different incident. Only the current
		// attachment will be staged, never the prior device's pictures.
		if linkedImage.MatchString(text) && (prev.requestedScreen() ||
			strings.Contains(text, "刚才") && !noScreenRequest.MatchString(inlineText(previousGuidance(prev.LastGuidance)))) {
			return out
		}
		return nil
	}
	target := currentProbe(prev.Original, prev.Facts)
	if target == applicationEndpoint && pairedProbe.MatchString(prev.Original) && echoOnly(prev.Original) {
		if clusterLink.MatchString(text) {
			return nil
		}
		// The operator may report an ingress observation and ask what it
		// proves in one message. Resolve that node before using a prior miss.
		if len(p.Site) == 0 && ingressFollowup(probeOrigin(prev.Original), text) {
			return out
		}
		if gatewayCapture.MatchString(text) || earlierCapture.MatchString(text) || pendingCapture.MatchString(text) {
			return nil
		}
		if captureQuestion.MatchString(text) && captureMiss.MatchString(text) {
			report := observeProbe(prev.Original + "\n" + strings.Join(prev.Facts, "\n"))
			if report.MissedAt == "" || differentProbe.MatchString(text) || connectionProbe.MatchString(text) ||
				otherTest.MatchString(text) || len(p.Site) > 0 {
				return nil
			}
			return out
		}
		if same, different := reportedEchoFields(text); echoAddressAdvice(text) != "" || echoOnly(text) && (same != 0 || different != 0) {
			return out
		}
	}
	if probeResult(target, text) || patchFeedback(prev.Original, text) {
		return out
	}
	if prev.LastComposed && len(m.QuotedImages) == 0 &&
		(siteFeedback(prev.Original, prev.LastGuidance, text) || len(p.Site) == 0 && (out.basisAfterLoad(text) || prev.menuSwitchReply(text) || prev.clientIdentityReply(text))) {
		return out
	}
	// A short UI label can clarify a menu question without establishing
	// an installed release. Do not apply it to a different or ambiguous device.
	if prev.LastComposed && len(prev.Site) <= 1 && len(p.Site) == 0 && displayReply.MatchString(text) &&
		!deviceLabel.MatchString(prev.Original) && menuContext.MatchString(prev.Original+" "+prev.LastGuidance) &&
		(len(prev.Site) == 0 || prev.Site[0].Version == "") {
		return out
	}
	if !stepQuestion.MatchString(text) {
		// A status word can start an independent question. Match its object
		// against the user's own problem and updates. Only an explicit step
		// result can also refer to an object introduced by our instructions.
		topic := prev.Original + " " + strings.Join(prev.Facts, " ")
		if observedStep.MatchString(text) {
			reply, _, _ := strings.Cut(prev.LastGuidance, "〔")
			topic += " " + reply + " " + prev.ProbeRequest
		} else if !observedState.MatchString(text) {
			return nil
		}
		topic = strings.ToLower(topic)
		related := slices.ContainsFunc(stepObject.FindAllString(text, -1), func(term string) bool { return strings.Contains(topic, strings.ToLower(term)) })
		if !related {
			return nil
		}
	}
	return out
}

// A delivered access question can invite more than a choice of labels.
// Keep a complete answer as user-provided facts, never as a selected option.
// The caller first tries the exact match and requires an adjacent turn.
func (p *modelInput) answersAccessClarification(m ingress.Message, prev conversation) bool {
	q := prev.Question
	if q == nil || prev.PendingVersion != nil || !prev.recentReply(m) || len(prev.Facts) >= 8 ||
		len(prev.Pictures)+len(m.Images)+len(m.QuotedImages) != 0 ||
		len(prev.Site) != 1 || len(p.Site) != 0 || newTopic.MatchString(m.Text) || requestsHandoff(m) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(q.Field)) {
	case "product", "product_id", "version", "product_version", "fault_time", "time", "occurred_at", "screenshot":
		return false
	}
	// “另一台” describes a possible destination, not a numbered device.
	hasDevice := func(s string) bool { return deviceLabel.MatchString(strings.ReplaceAll(s, "另一台", "")) }
	o := prev.Site[0]
	if o.ProductID != "nsag" || o.ObjectRef != "nsag-1" || o.Source == "" || catalog.Role(o.Role) != "current" ||
		o.VersionStatus == "conflict" || o.Version != "" && o.VersionStatus != "confirmed" ||
		hasDevice(prev.Original) || hasDevice(q.Question) || requestImage.MatchString(q.Question) {
		return false
	}
	for _, opt := range q.Options {
		if opt.ImageNo != 0 || opt.ObjectRef != "" || opt.MessageRef != "" || hasDevice(opt.Label) {
			return false
		}
	}
	return accessFeedback(prev.Original, q.Question, strings.TrimSpace(m.Text))
}

func (p *modelInput) match(m ingress.Message, prev conversation) *previousCase {
	// A short text answer can restore a product, a version and an SDK
	// thread just as an image selection can. Apply the same reply window.
	if !prev.recentReply(m) || len(prev.Facts) >= 8 || newTopic.MatchString(m.Text) {
		return nil
	}
	text := strings.TrimSpace(m.Text)
	out := &previousCase{Original: prev.Original, Question: prev.Question, Facts: prev.Facts}
	if prev.Question == nil {
		if prev.LastGuidance != "" && len(m.Images) == 0 && stepFeedback.MatchString(text) {
			return out
		}
		return nil
	}
	if len(m.Images) > 0 {
		if prev.requestedScreen() &&
			(m.Quoted && text == "" || linkedImage.MatchString(text)) {
			return out
		}
		return nil
	}
	var selectedNo int
	// Device order can differ from upload order. An answer like “第二台”
	// must match an option label below, never an inferred image number.
	if found := imageSelection.FindStringSubmatch(text); found != nil && strings.ContainsAny(text, "图张") {
		selectedNo = slices.Index([]string{"1", "2", "3", "4", "一", "二", "三", "四"}, found[1])%4 + 1
		// A picture number still works if the model omitted the option IDs.
		if prev.Question.Field == "affected_object" && len(prev.Pictures) > 0 {
			for _, pic := range prev.Pictures {
				if pic.Number == selectedNo {
					out.Selected = &codex.Option{Label: text, ImageNo: selectedNo, ObjectRef: pic.ObjectRef, MessageRef: pic.MessageRef}
					return out
				}
			}
			return nil
		}
	}
	if len(prev.Question.Options) > 0 {
		for i, o := range prev.Question.Options {
			if strings.EqualFold(text, o.Label) || selectedNo > 0 && o.ImageNo == selectedNo {
				if out.Selected != nil {
					return nil
				}
				out.Selected = &prev.Question.Options[i]
			}
		}
		if out.Selected == nil {
			return nil
		}
		return out
	}
	if (prev.Question.Field == "purpose" || prev.Question.Field == "affected_object") &&
		len(m.QuotedImages) == 0 && len(prev.Site) <= 1 && len(p.Site) == 0 &&
		!releaseUpdate.MatchString(text) && !requestsHandoff(m) && siteFeedback(prev.Original, prev.Question.Question, text) {
		return out
	}
	switch prev.Question.Field {
	case "product", "product_id":
		if p.exactProduct(text) != "" {
			return out
		}
	case "fault_time", "time", "occurred_at":
		// The 403 check asks for method and path together with the time.
		// Accept the time before or after one request, keeping the original as evidence.
		if prev.Question.Question == denialRequestCheck && len(p.Site) == 0 {
			text = denialMethodPath.ReplaceAllString(text, "$1$2")
		}
		if faultTime.MatchString(text) {
			return out
		}
		// A period alone is ambiguous. A reference to one reported HTTP
		// status can answer the pending time question for that same device.
		if match := statusTime.FindStringSubmatch(text); match != nil && len(prev.Site) == 1 && len(p.Site) == 0 {
			codes := reportedStatus.FindAllStringSubmatch(prev.Original, 2)
			if len(codes) == 1 && codes[0][1] == match[1] {
				return out
			}
		}
	case "version", "product_version":
		if versionAnswer.MatchString(text) {
			return out
		}
		if len(p.Site) != 1 {
			return nil
		}
		o := p.Site[0]
		parts := namedVersionAnswer.FindStringSubmatch(text)
		if parts == nil || o.ProductID == "" || p.exactProduct(parts[1]) != o.ProductID || !strings.EqualFold(parts[2], o.Version) ||
			o.ObjectRef == "" || o.Source == "" || o.Source != p.MessageRef || o.At != m.CreatedAt {
			return nil
		}
		// Compatibility checks name a precise slot. A plain version question
		// can refine only a single previously observed device and role.
		q := prev.PendingVersion
		if q == nil {
			if len(prev.Site) != 1 {
				return nil
			}
			old := prev.Site[0]
			if old.Source == "" || old.At <= 0 || old.At >= o.At || old.VersionStatus == "conflict" {
				return nil
			}
			// A named version reply without a device label otherwise gets
			// the catalog's default object instead of the one selected image.
			if len(prev.Pictures) == 1 && prev.Pictures[0].ObjectRef == old.ObjectRef &&
				o.ProductID == old.ProductID && catalog.Role(o.Role) == catalog.Role(old.Role) && !deviceLabel.MatchString(text) {
				p.Site[0].ObjectRef = old.ObjectRef
				return out
			}
			q = &catalog.Selection{ProductID: old.ProductID, Role: old.Role, ObjectRef: old.ObjectRef}
		}
		if o.ProductID == q.ProductID && catalog.Role(o.Role) == catalog.Role(q.Role) && o.ObjectRef == q.ObjectRef {
			return out
		}
	case "purpose":
		if (m.Quoted || text == "给用户登录用" || text == "证书登录" || text == "登录" || strings.EqualFold(text, "https")) && text != "" && len(text) < 120 {
			return out
		}
	}
	return nil
}

// Match only an affirmative product label in the first clause. Keep the
// complete answer as this turn's observation, including any new symptom.
var productAnswerPrefix = regexp.MustCompile(`^(?:产品(?:是|为|[:：])|我用的是|是)\s*`)

func (p *modelInput) confirmsProduct(m ingress.Message, prev conversation) bool {
	// pendingProduct verifies the quoted bot receipt and reply window.
	// Accept a quote only for the single original upload checked by bindScreenProduct.
	if m.Quoted && (!prev.SingleProductScreen || len(prev.Pictures) != 1) {
		return false
	}
	if !prev.pendingProduct(m) || len(m.Images)+len(m.QuotedImages) != 0 ||
		len(prev.Question.Options)+len(prev.Site) != 0 || len(prev.Facts) >= 8 || len(p.Site) != 1 ||
		newTopic.MatchString(m.Text) || requestsHandoff(m) || ticketMention.MatchString(prev.Original) || ticketMention.MatchString(m.Text) {
		return false
	}
	label := strings.TrimSpace(m.Text)
	if i := strings.IndexAny(label, "，,。；;"); i >= 0 {
		label = strings.TrimSpace(label[:i])
	}
	label = productAnswerPrefix.ReplaceAllString(label, "")
	id, o := p.exactProduct(label), p.Site[0]
	if id == "" {
		// A product and version may answer one clarification together.
		// Only accept a version independently observed in this reply.
		parts := namedVersionAnswer.FindStringSubmatch(label)
		if parts == nil || !strings.EqualFold(parts[2], o.Version) || o.VersionStatus == "conflict" ||
			o.ObjectRef == "" || o.Source == "" || o.Source != p.MessageRef || o.At != m.CreatedAt {
			return false
		}
		id = p.exactProduct(parts[1])
	}
	return id != "" && id == o.ProductID && o.Role == "current" && p.onlyProduct(id, m.Text)
}

// Bind the user's explicit product to the original screen. The screenshot
// can contradict that choice, but cannot supply a release to a tool.
func (p *modelInput) bindScreenProduct(m ingress.Message, prev conversation, products []catalog.Product) bool {
	if !prev.SingleProductScreen || len(prev.Pictures) != 1 || !p.confirmsProduct(m, prev) {
		return false
	}
	pic, site := prev.Pictures[0], &p.Site[0]
	if pic.Number != 1 || pic.ObjectRef == "" || pic.MessageRef != prev.CaseID ||
		site.Source != p.MessageRef || site.At != m.CreatedAt || site.VersionStatus == "conflict" {
		return false
	}
	labels := strings.TrimSpace(pic.OCR + "\n" + pic.Text)
	scope := prev.Original + "\n" + m.Text + "\n" + labels
	if deviceLabel.MatchString(scope) || pairedProbe.MatchString(scope) || !p.onlyProduct(site.ProductID, scope) {
		return false
	}
	if parts := installedScreen.FindStringSubmatch(labels); parts != nil {
		if site.ProductID != "nsag" || site.Version != "" && parts[1] != site.Version {
			return false
		}
	} else if releaseUpdate.MatchString(labels) {
		return false
	}
	for _, o := range catalog.Observe(products, labels, pic.ObjectRef, m.CreatedAt) {
		if o.ProductID != site.ProductID || o.Role != "current" || o.VersionStatus == "conflict" ||
			site.Version != "" && o.Version != "" && site.Version != o.Version {
			return false
		}
	}
	site.ObjectRef = pic.ObjectRef
	return true
}

func (p *modelInput) exactProduct(text string) string {
	var id string
	for _, product := range p.Products {
		for _, name := range append([]string{product.ID, product.Name}, product.Aliases...) {
			if strings.EqualFold(name, text) && text != "" {
				if id != "" {
					return ""
				}
				id = product.ID
				break
			}
		}
	}
	return id
}

func (p *modelInput) differentProduct(prior, rows catalog.Observations, label string) bool {
	if len(prior) == 0 {
		return false
	}
	known := func(id string) bool {
		return slices.ContainsFunc(prior, func(old catalog.Observation) bool { return old.ProductID == id })
	}
	// A product label can rule out continuity without creating an
	// observation. For example, a bare "CA" is not a confirmed release.
	if id := p.exactProduct(strings.TrimSpace(label)); id != "" && !known(id) {
		return true
	}
	if len(rows) == 0 {
		if fields := strings.Fields(label); len(fields) > 1 {
			if id := p.exactProduct(fields[0]); id != "" && !known(id) {
				return true
			}
		}
	}
	for _, row := range rows {
		if !known(row.ProductID) {
			return true
		}
	}
	return false
}

func validOptions(options []codex.Option, images []picture) bool {
	labels := map[string]bool{}
	for _, o := range options {
		k := strings.ToLower(strings.TrimSpace(o.Label))
		if labels[k] {
			return false
		}
		labels[k] = true
		if o.MessageRef == "" && o.ImageNo == 0 && o.ObjectRef == "" {
			continue
		}
		found := false
		for _, pic := range images {
			if pic.MessageRef == o.MessageRef && pic.Number == o.ImageNo && pic.ObjectRef == o.ObjectRef {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
