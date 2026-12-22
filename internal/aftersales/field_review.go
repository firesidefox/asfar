package aftersales

import (
	"context"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

// These legacy checks depend on wording or literal overlap. For an opened,
// reviewed original, a separate model pass can evaluate the meaning and
// retain a supported answer even if the same lexical rule fires again.
func fieldReviewReason(reason string) bool {
	switch reason {
	case "format", "unverified_claim", "menu_order", "passage_not_used", "unsupported_value", "unsupported_block",
		"restricted_markup", "private_or_invalid", "unsafe_operation", "reserved", "response_body_inference":
		return true
	}
	return false
}

func fieldOriginal(c citation) bool {
	if !c.original || !c.item.Readable || c.role != "current" || c.product == "" {
		return false
	}
	return approvedNSAGDocument(c.product, &c.item) ||
		(c.item.ReviewStatus == "source_verified" || c.item.ReviewStatus == "history_verified" || c.item.ReviewStatus == "reference_verified") && c.item.SourceRevision != ""
}

// The tool already verified the link from an opened parent to this
// material. Bind that exact grant if the model only cited the material.
// Never guess a parent or open a different document to satisfy the check.
func (tools *turnTools) withFieldParents(ids []string) []string {
	out := slices.Clone(ids)
	for _, id := range ids {
		c := tools.evidence[id]
		if c.item.ReviewStatus != "reference_verified" || c.parentOriginal == "" || slices.Contains(out, c.parentOriginal) {
			continue
		}
		p := tools.evidence[c.parentOriginal]
		if p.original && approvedNSAGDocument(p.product, &p.item) && p.product == c.product && p.role == c.role &&
			p.object == c.object && p.item.DocumentID == c.item.DocumentID && p.item.ApplicableTo == c.item.ApplicableTo {
			out = append(out, c.parentOriginal)
		}
	}
	return out
}

func (tools *turnTools) materialsAnchored(ids []string) bool {
	for _, id := range ids {
		c := tools.evidence[id]
		if c.item.ReviewStatus != "reference_verified" {
			continue
		}
		if !slices.ContainsFunc(ids, func(parentID string) bool {
			p := tools.evidence[parentID]
			return p.original && approvedNSAGDocument(p.product, &p.item) && p.product == c.product && p.role == c.role &&
				p.object == c.object && p.item.DocumentID == c.item.DocumentID && p.item.ApplicableTo == c.item.ApplicableTo
		}) {
			return false
		}
	}
	return true
}

func (tools *turnTools) reviewOriginals(ctx context.Context, p modelInput, item codex.AnswerItem, reason string) []string {
	if p.Guide == "" || item.Text == "" || !fieldReviewReason(reason) || p.ProbeBrief || p.DiagnosticFocus != "" ||
		p.ScreenTask != "" || p.ScreenFocus != "" || p.ScreenIntake || p.ScreenReviewOnly || len(p.ProductQuestions) != 0 ||
		len(tools.failedProducts()) != 0 || len(tools.facts) != 0 {
		return nil
	}
	var ids []string
	var first citation
	for _, id := range item.EvidenceIDs {
		c := tools.evidence[id]
		if !c.original {
			opened, _ := tools.openedOriginal(id)
			if opened == "" {
				opened = tools.openCitedOriginal(ctx, c)
			}
			id = opened
			c = tools.evidence[id]
		}
		if !fieldOriginal(c) {
			// The independent review may remove claims supported only by a
			// search hit. Keep other current originals available for it.
			continue
		}
		if first.product == "" {
			first = c
		}
		if c.product != first.product || c.role != first.role || c.object != first.object || !composableScope(c.item, first.item) {
			return nil
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	// A verified implementation can have been opened before the model's
	// retrieval. Keep it with the cited originals if the scope agrees.
	for _, section := range p.Manual {
		c := tools.evidence[section.ID]
		if fieldOriginal(c) && c.item.ReviewStatus == "source_verified" && (first.product == "" ||
			c.product == first.product && c.role == first.role && c.object == first.object && composableScope(c.item, first.item)) && !slices.Contains(ids, section.ID) {
			if first.product == "" {
				first = c
			}
			ids = append([]string{section.ID}, ids...)
		}
	}
	if len(ids) != 0 && tools.service != nil {
		tools.activity("semantic_review", "selected")
	}
	return tools.boundedRepairIDs(tools.withFieldParents(ids))
}

// A model can cite a retrieval excerpt instead of explicitly opening it.
// Resolve the exact current publication part before the independent review;
// do not broaden the query's product, version or document scope.
func (tools *turnTools) openCitedOriginal(ctx context.Context, c citation) string {
	if !approvedNSAGDocument(c.product, &c.item) || c.item.DocumentID == "" || c.item.MatchStart < 1 || tools.service == nil || tools.service.cfg.Knowledge == nil {
		return ""
	}
	o, err := tools.site.Resolve(catalog.Selection{ProductID: c.product, Role: c.role, ObjectRef: c.object})
	if err != nil {
		return ""
	}
	q := tools.knowledgeQuery(o, "answer", "")
	page, err := tools.service.cfg.Knowledge.ReadGitDocument(ctx, q, c.item.DocumentID, max(1, c.item.MatchStart))
	if err != nil {
		return ""
	}
	for _, ev := range page.Passages {
		if ev.SourceRef == c.item.SourceRef && ev.SourceRevision == c.item.SourceRevision && ev.ApplicableTo == c.item.ApplicableTo && ev.MatchStart == c.item.MatchStart && strings.HasSuffix(c.item.Excerpt, privacy.PublishedText(ev.Excerpt)) {
			tools.retainOriginal(q, &ev)
			tools.activity("review_original", "opened")
			return ev.ID
		}
	}
	return ""
}

var fieldAddress = regexp.MustCompile(`\b(?:10\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])|192\.168)\.\d{1,3}\.\d{1,3}\b`)
var fieldLocalAddress = regexp.MustCompile(`\b(?:0\.0\.0\.0|127\.0\.0\.1)\b`)

// Preserve labels in ordinary lists and concrete CLI templates. Assigned
// credential values remain subject to the regular redactor.
var fieldCredentialLabel = regexp.MustCompile(`(?:(?:认证|加密|解密|文件|证书|PFX文件|登录|导入)(?:密码|口令)|(?:签名证书|加密证书|证书|对称)密钥)([，。、；！？）】」”*\x60]|[ \t]+(?:-[A-Za-z](?:[ \t]|$)|NSAG地址(?:[ :]|$))|$)`)
var fieldCredentialPlaceholder = regexp.MustCompile(`(?:密码|口令|密钥)(?:用现场(?:实际)?值(?:代入|替换)|以现场实际值为准|按现场配置填写)`)
var fieldReferenceQualifier = regexp.MustCompile(`(?:现场|实际|当前安装)(?:的)?(?:网关|设备)?(?:实际|安装|完整|具体|详细|小|精确|补丁)?版本[^。！？\n]{0,24}(?:未确认|尚未确认|待确认|需确认|需核实|待核实|尚未核实|为准|确认后)`)
var fieldReferenceConfirmed = regexp.MustCompile(`(?:现场|当前安装)(?:的)?(?:网关|设备)?(?:实际|安装|完整|具体|详细|小|精确|补丁)?版本(?:已经?|已|确定|确认)(?:确认|是|为|：|:)`)
var fieldObservedVersion = regexp.MustCompile(`(?:截图|升级历史|升级记录|版本记录)(?:中)?(?:显示|表明|确认)(?:[，, ]*)现场(?:的)?(?:网关|设备)?(?:版本)(?:已是|已为|为|是|：|:)\s*v?\d+(?:\.\d+){1,5}`)
var fieldURL = regexp.MustCompile(`https?://[^\s，。；、<>"'\[\]()\x60]+`)
var fieldURLTemplate = regexp.MustCompile(`https?://<(?:入口|地址|网关地址|后端地址|域名|IP|NSAG_IP|GATEWAY_IP|BACKEND_IP)>(?::[0-9]+)?(?:/<(?:路径|PATH)>)?`)
var fieldQueryName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)
var fieldURLHostTemplate = regexp.MustCompile(`^(?:NSAG_IP|GATEWAY_IP|BACKEND_IP|SITE_IP|SITE_HOST|HOST)$`)
var fieldSafePath = regexp.MustCompile(`^(?:/[A-Za-z0-9_.~-]{0,32}){0,8}$`)
var fieldCommandVariable = regexp.MustCompile(`<[-A-Z][A-Z0-9_-]{1,48}>`)
var fieldSecretDisclosure = regexp.MustCompile(`(?i)(?:请|直接|需要)\s*(?:上传|发送|回传|提供|粘贴)\s*(?:密钥|私钥|密码|口令|令牌|token)\s*[:=：]`)
var fieldTechnicalVersionRef = regexp.MustCompile(`(?i)\b[A-Za-z][A-Za-z0-9_-]*@v?\d+(?:\.\d+){1,5}\b`)
var fieldSourceFooter = regexp.MustCompile(`^(?:\*\*)?(?:来源|参考资料)(?:\*\*)?\s*[:：]\s*\S`)
var fieldInlineCitation = regexp.MustCompile(`[(（\[]\s*ev_(?:[1-6]|[0-9]{15})(?:\s*[，,、]\s*ev_(?:[1-6]|[0-9]{15}))*\s*[)）\]]`)

// A heading such as "判断 Cookie 来源：" is diagnostic prose. Reserve a
// standalone source footer and internal handles for the reply renderer.
var fieldReservedMarkup = regexp.MustCompile(`(?i)^(?:来源(?:[：:]|\s+|$)|参考资料|源码定位|关联记录|转研进度|需要研发协助)|(?:^|[\s。；;])来源[：:]|://|www\.|SOURCES:|＠|\bev_(?:[1-6]|[0-9]{15}|[A-Z2-7]{16})\b`)

// Strip only the explicitly negated action itself. A later affirmative
// command in the same sentence still has to be checked against originals.
var fieldSafetyWarning = regexp.MustCompile(`(?:不要|不建议|禁止|勿|不得|无需|不需要|不必|避免|不能|不应|不)(?:直接|手工|手动|强制|随意|重复|立即|盲目|为此|先){0,4}(?:删除|清空|重启|停机|停服|禁用|绕过|重置|卸载|格式化|降级|恢复出厂)`)
var fieldConfigurationRollback = regexp.MustCompile(`((?:回退(?:时|方法|方式)?|无效|需恢复)[^。；;\n]{0,48})删除(?:刚才|本次|上述|新增|该条|这条|该段|这段|该)(?:新增的?)?(?:配置|指令|脚本|规则|绑定映射)(?:并|后|，|、)(?:重新发布|恢复原值|恢复原配置)`)

// An empty original configuration field can be restored to its recorded
// value. The exemption is limited to the parenthesized value explanation.
var fieldValueRollback = regexp.MustCompile(`(?i)((?:Host|[\p{Han}]{1,12}(?:字段|参数|选项))[ \t]*(?:的值)?(?:回退|恢复)为?原值)[（(]清空或恢复原(?:填写)?值[）)]`)

// Quoted lists of visible controls describe the interface; they do not
// instruct the operator to perform the actions named by those controls.
const fieldButtonLabel = `(?:公开|取消公开|下载|删除|编辑|上传|详情)`

var fieldObservedButtons = regexp.MustCompile(`((?:截图|页面|列表|该行|记录)[^。！？；;\n]{0,24}(?:显示|可见|已有|包含|提供|有))[「“]` + fieldButtonLabel + `(?:[/／、，, ]+` + fieldButtonLabel + `){1,6}[」”]`)
var fieldNegatedForce = regexp.MustCompile(`((?:不要|不能|不应|不建议|不得)(?:支持)?(?:直接|盲目|随意)?(?:把|将|改)[^，,。！？；;\n]{0,40})强制`)
var fieldNegatedConfigRestart = regexp.MustCompile(`((?:不建议|不要|不得|不能|不应)(?:直接|手工|手动)?(?:改|修改)(?:后台|服务端|服务器)?(?:配置文件|配置))(?:或|和|、)重启(?:服务|容器|网关)?`)

// DevTools cache controls and an incognito comparison change only the
// browser's diagnostic session. Keep gateway/application cache controls
// subject to the usual operation checks.
var fieldBrowserCacheCheck = regexp.MustCompile(`禁用浏览器缓存|禁用缓存(?:，|,)?或(?:使用|用)无痕(?:窗口|模式)`)

func fieldActionText(plain string) string {
	actions := fieldObservedButtons.ReplaceAllString(plain, "$1界面按钮")
	actions = fieldNegatedForce.ReplaceAllString(actions, "$1")
	actions = fieldNegatedConfigRestart.ReplaceAllString(actions, "$1")
	actions = fieldBrowserCacheCheck.ReplaceAllString(actions, "浏览器缓存对照")
	actions = unsupportedBypass.ReplaceAllString(fieldSafetyWarning.ReplaceAllString(withoutChangeWarnings(actions), ""), "")
	return fieldValueRollback.ReplaceAllString(fieldConfigurationRollback.ReplaceAllString(actions, "$1"), "$1")
}

var fieldCurl = regexp.MustCompile(`(?i)\bcurl(?:\.exe)?\b`)
var fieldHTTPInspection = regexp.MustCompile(`(?:^|[ \t])(?:-I|-i|-D[ \t]+-|--head|--include|-w|--write-out)(?:[ \t]|$)`)

// Saving a diagnostic response body to a simple temporary file still
// leaves the HTTP request read-only. Other output locations are checked.
var fieldHTTPTempOutput = regexp.MustCompile(`(?:^|[ \t])(?:-o|--output)[ \t]+(?:/dev/null|NUL|/tmp/[A-Za-z0-9][A-Za-z0-9_.-]{0,127})(?:[ \t]|$)`)
var fieldHTTPMutation = regexp.MustCompile(`(?:^|[ \t])(?:-[XdFTKo]|--request|--data|--form|--upload-file|--config|--output|>)|\|\s*(?:sh|bash|powershell)\b`)

const maxFieldGuidanceBytes = 3500
const fieldValueMarker = "\uE101"

// A field report frequently begins with a private application and proxy URL.
// Keep that exact diagnostic endpoint from the user's report, without
// preserving embedded credentials, arbitrary links or query parameters.
func fieldInputText(text string) string {
	report := catalog.WithoutConfigExamples(text)
	reported := fieldURL.FindAllString(report, -1)
	var replacements []string
	protected := fieldURL.ReplaceAllStringFunc(text, func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || !fieldSafePath.MatchString(u.Path) || !slices.Contains(reported, raw) {
			return raw
		}
		ip, err := netip.ParseAddr(u.Hostname())
		if err != nil || !ip.Is4() || !ip.IsPrivate() {
			return raw
		}
		marker := fieldValueMarker + strconv.Itoa(len(replacements)) + fieldValueMarker
		replacements = append(replacements, marker, raw)
		return marker
	})
	return strings.NewReplacer(replacements...).Replace(catalog.RedactMessage(protected, privacy.ProblemText))
}

// Keep only values that were explicitly supplied, visible in the reviewed
// image, or standard command placeholders. Redact other detected secrets
// without discarding an otherwise source-grounded answer.
func (tools *turnTools) protectFieldValues(text string, imageReviewed bool) (string, *strings.Replacer) {
	inputs := tools.question + "\n" + tools.message + "\n" + strings.Join(tools.answers, "\n") + "\n" + strings.Join(tools.fieldReports, "\n")
	reportedURLs := fieldURL.FindAllString(inputs, -1)
	var replacements []string
	protect := func(value string) string {
		marker := fieldValueMarker + strconv.Itoa(len(replacements)) + fieldValueMarker
		replacements = append(replacements, marker, value)
		return marker
	}
	text = fieldURLTemplate.ReplaceAllStringFunc(text, protect)
	text = fieldURL.ReplaceAllStringFunc(text, func(raw string) string {
		u, err := url.Parse(raw)
		if err == nil && u.User == nil && fieldCommandQuery(u) && u.Fragment == "" &&
			(slices.ContainsFunc(reportedURLs, func(reported string) bool {
				v, err := url.Parse(reported)
				return err == nil && v.User == nil && v.Scheme == u.Scheme && v.Host == u.Host
			}) || u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || fieldURLHostTemplate.MatchString(u.Hostname()) ||
				imageReviewed && tools.fieldImageReview && fieldAddress.MatchString(u.Hostname())) {
			return protect(raw)
		}
		return raw
	})
	text = fieldAddress.ReplaceAllStringFunc(text, func(addr string) string {
		if slices.Contains(fieldAddress.FindAllString(inputs, -1), addr) || imageReviewed && tools.fieldImageReview {
			return protect(addr)
		}
		return addr
	})
	text = fieldLocalAddress.ReplaceAllStringFunc(text, protect)
	text = fieldCredentialLabel.ReplaceAllStringFunc(text, protect)
	text = fieldCredentialPlaceholder.ReplaceAllStringFunc(text, protect)
	return text, strings.NewReplacer(replacements...)
}

// An explicitly unfilled command parameter is not customer data. Keep the
// actionable URL template, while actual query values remain redacted.
func fieldCommandQuery(u *url.URL) bool {
	if u.RawQuery == "" {
		return true
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) != 1 {
		return false
	}
	for key, values := range query {
		return fieldQueryName.MatchString(key) && len(values) == 1 && (values[0] == "实际值" || values[0] == "现场值" || values[0] == "REPLACE_ME")
	}
	return false
}

// Formatting and privacy checks do not need a second model call to recognize
// a customer-provided endpoint, version comparison or a command placeholder.
// The first draft still cannot introduce an address seen only by the model.
func (tools *turnTools) fieldValidationText(text string) string {
	protected, _ := tools.protectFieldValues(text, false)
	protected = versionOperator.ReplaceAllString(protected, "版本条件")
	return fieldCommandVariable.ReplaceAllString(protected, "现场参数")
}

// Add the normal bold opening without changing the meaning of the first
// sentence. Direct Markdown may already contain inline emphasis or a
// multi-sentence opening paragraph.
func normalizeFieldOpening(body string) string {
	text := strings.TrimSpace(body)
	if text == "" || guidanceOpening.MatchString(text) || strings.HasPrefix(text, "```") {
		return text
	}
	end := strings.IndexAny(text, "\n。！？")
	if end < 0 {
		end = len(text)
	} else if text[end] != '\n' {
		_, n := utf8.DecodeRuneInString(text[end:])
		end += n
	}
	if strings.Count(text[:end], "**")%2 != 0 {
		if strings.HasPrefix(text[end:], "**") {
			end += 2
		} else {
			return text
		}
	}
	opening := strings.TrimSpace(strings.TrimLeft(text[:end], "#"))
	opening = strings.ReplaceAll(opening, "**", "")
	if opening == "" || len(opening) > 500 || strings.Contains(opening, "*") {
		return text
	}
	rest := strings.TrimSpace(text[end:])
	if rest == "" {
		return "**" + opening + "**"
	}
	return "**" + opening + "**\n\n" + rest
}

// Once the operator reports recovery, keep a read-only conclusion and the
// final business verification. Any additional change or rollback belongs to
// a new request, even if the draft appended it out of habit.
func completedFieldReply(message, body string) string {
	if !fieldResolved.MatchString(strings.TrimSpace(message)) {
		return body
	}
	first, _, _ := strings.Cut(strings.TrimSpace(body), "\n\n")
	if first == "" || len(first) > 1800 {
		first = "**已收到现场恢复反馈。**"
	}
	return first + "\n\n请用原来失败的业务复验一次，确认恢复后保留当前有效配置。"
}

// A recovery image is a supplied field observation, not product knowledge.
// Only the explicitly confirmed recovery path uses this source-free text.
func fieldResolutionObservation(body string) string {
	text := strings.TrimSpace(body)
	plain := inlineText(text)
	if text == "" || len(text) > 800 || strings.Contains(text, "```") || privacy.ManualText(plain) != plain || privacy.HasPrivateAddress(plain) || fieldSecretDisclosure.MatchString(plain) || strings.ContainsAny(plain, "〔〕") {
		return fieldResolutionReply
	}
	for _, line := range strings.Split(plain, "\n") {
		if fieldReservedMarkup.MatchString(manualSentence(line)) {
			return fieldResolutionReply
		}
	}
	return normalizeFieldOpening(text)
}

func (tools *turnTools) qualifiedReference(item codex.AnswerItem) bool {
	for _, id := range item.EvidenceIDs {
		c := tools.evidence[id]
		if c.standardReference && (!strings.Contains(item.Text, c.item.ApplicableTo) || !fieldReferenceQualifier.MatchString(item.Text)) {
			return false
		}
	}
	return true
}

// Reference versions are issued by the host after reading a fixed release.
// Include their scope as provenance rather than requiring the model to
// repeat the same release number or a particular disclaimer sentence.
func (tools *turnTools) fieldReferenceNote(item codex.AnswerItem) (string, bool) {
	var versions []string
	claims := item.Text
	if tools.fieldImageReview {
		// A version explicitly attributed to an observed image is a field
		// report, separate from what a standard source checkout establishes.
		claims = fieldObservedVersion.ReplaceAllString(claims, "")
	}
	for _, id := range item.EvidenceIDs {
		c := tools.evidence[id]
		if !c.standardReference {
			continue
		}
		if c.item.ApplicableTo == "" || fieldReferenceConfirmed.MatchString(claims) {
			return "", false
		}
		if !slices.Contains(versions, c.item.ApplicableTo) {
			versions = append(versions, c.item.ApplicableTo)
		}
	}
	explicitReference := strings.Contains(item.Text, "参考版本") || strings.Contains(item.Text, "标准版") || strings.Contains(item.Text, "标准实现")
	if len(versions) == 0 || explicitReference && tools.qualifiedReference(item) {
		return "", true
	}
	return "\n\n以上源码按标准参考版本 " + strings.Join(versions, "、") + " 核对，现场安装版本及补丁状态以实际为准。", true
}

// A read-only HTTP status/header comparison needs no product-specific curl
// citation. Requests with data, explicit methods, uploads, or a writable
// output path still undergo the normal operation check.
func fieldOperationRejection(plain, original string) string {
	actions := fieldActionText(plain)
	var lines []string
	for _, line := range strings.Split(actions, "\n") {
		flags := fieldHTTPTempOutput.ReplaceAllString(line, " ")
		if fieldCurl.MatchString(line) && fieldHTTPInspection.MatchString(line) && !fieldHTTPMutation.MatchString(flags) {
			line = fieldCurl.ReplaceAllString(line, "")
		}
		lines = append(lines, line)
	}
	actions = strings.Join(lines, "\n")
	if removeProtection.MatchString(actions) || switchAction.MatchString(actions) {
		return "protected_operation"
	}
	for _, action := range riskyOperation.FindAllString(actions, -1) {
		if !strings.Contains(strings.ToLower(original), strings.ToLower(action)) {
			return "operation_not_in_source"
		}
	}
	return ""
}

// The final reply is still constrained by exact scope, evidence IDs,
// transport size and sensitive-value checks. Operator-provided addresses
// and addresses examined in the independent review of the current images
// can be used in diagnostic steps. Product terms are not secret values.
func (tools *turnTools) reviewedFieldGuidance(item codex.AnswerItem, reason string) string {
	if !fieldReviewReason(reason) {
		return ""
	}
	return tools.renderFieldGuidance(item, true)
}

// Ordinary field answers are produced by the product's published workflow.
// Validate the current evidence scope and delivery constraints directly. A
// second model pass is reserved for unusable or unsafe drafts, instead of
// requiring lexical overlap between a diagnostic command and a manual.
func (tools *turnTools) directFieldGuidance(p modelInput, item codex.AnswerItem) string {
	if !tools.fieldDirectEligible(p) {
		return ""
	}
	return tools.renderFieldGuidance(item, false)
}

func (tools *turnTools) fieldDirectEligible(p modelInput) bool {
	return tools.fieldWorkflow && p.Guide != "" && !p.ProbeBrief && p.DiagnosticFocus == "" && p.ScreenTask == "" && p.ScreenFocus == "" && !p.ScreenIntake && !p.ScreenReviewOnly && len(p.ProductQuestions)+len(tools.facts) == 0 && len(tools.site) <= 1 && tools.probe == unspecified && !tools.skipRecovery(p) && !tools.menuLocationOnly()
}

// A citation can refer to a search excerpt although the corresponding
// original is already open, or can be opened at the same revision and
// scoped position. Resolve that purely mechanical distinction without a
// new model call. Unknown or mismatched citations never become evidence.
func (tools *turnTools) directFieldOriginals(ctx context.Context, item codex.AnswerItem) codex.AnswerItem {
	item.EvidenceIDs = slices.Clone(item.EvidenceIDs)
	for i, id := range item.EvidenceIDs {
		opened, reason := tools.openedOriginal(id)
		if reason != "" {
			c := tools.evidence[id]
			opened = tools.openCitedOriginal(ctx, c)
		}
		if opened != "" {
			item.EvidenceIDs[i] = opened
		}
	}
	item.EvidenceIDs = tools.withFieldParents(item.EvidenceIDs)
	return item
}

func (tools *turnTools) renderFieldGuidance(item codex.AnswerItem, reviewed bool) string {
	stage := "field_delivery"
	if reviewed {
		stage = "semantic_review"
	}
	reject := func(outcome string) string {
		if tools.service != nil {
			tools.activity(stage, outcome)
		}
		return ""
	}
	if len(item.EvidenceIDs) == 0 {
		return reject("evidence")
	}
	if !tools.materialsAnchored(item.EvidenceIDs) {
		return reject("material_parent")
	}
	referenceNote, qualified := tools.fieldReferenceNote(item)
	if !qualified {
		return reject("reference_scope")
	}
	text := strings.TrimSpace(fieldInlineCitation.ReplaceAllString(item.Text, ""))
	if tools.fieldWorkflow {
		text = completedFieldReply(tools.message, text)
	}
	// The reply renderer supplies its own provenance. An extra source
	// footer from the model is a presentation error, not an invalid answer.
	for {
		last := strings.LastIndexByte(text, '\n')
		if last < 0 || !fieldSourceFooter.MatchString(strings.TrimSpace(text[last+1:])) {
			break
		}
		text = strings.TrimSpace(text[:last])
	}
	if text == "" || len(text) > maxFieldGuidanceBytes {
		return reject("length")
	}
	plain := inlineText(text)
	if bodyFromHeaders.MatchString(plain) {
		return reject("unsupported_content")
	}
	if strings.Contains(text, fieldValueMarker) || fieldSecretDisclosure.MatchString(plain) {
		return reject("private_value")
	}
	if strings.ContainsAny(plain, "〔〕") || fabricatedReceipt.MatchString(fieldTechnicalVersionRef.ReplaceAllString(plain, "模块版本")) || unsupportedNotice.MatchString(plain) {
		return reject("unsupported_content")
	}
	protected, restore := tools.protectFieldValues(text, true)
	validation := inlineText(protected)
	if privacy.HasPrivateAddress(validation) {
		return reject("private_value")
	}
	if clean := privacy.ManualText(validation); clean != validation {
		// The reviewer checked the complete draft against original sources;
		// remove the detected value rather than reject all other useful steps.
		protected = privacy.ManualText(protected)
		validation = inlineText(protected)
		if privacy.ManualText(validation) != validation {
			protected, validation = clean, clean
		}
		text, plain = restore.Replace(protected), restore.Replace(validation)
		if tools.service != nil {
			tools.activity(stage, "redacted")
		}
	}
	for _, line := range strings.Split(validation, "\n") {
		if fieldReservedMarkup.MatchString(manualSentence(line)) {
			return reject("transport_markup")
		}
	}
	first := tools.evidence[item.EvidenceIDs[0]]
	var titles, passages []string
	used := false
	for _, id := range item.EvidenceIDs {
		c := tools.evidence[id]
		if !fieldOriginal(c) || c.product != first.product || c.object != first.object ||
			c.role != first.role || c.role != "current" || !composableScope(c.item, first.item) {
			return reject("scope")
		}
		used = used || mentionsExcerpt(plain, c.item.Excerpt)
		if !slices.Contains(titles, c.item.Title) {
			titles = append(titles, c.item.Title)
		}
		passages = append(passages, c.item.Excerpt)
	}
	if !used || !tools.loginScope(plain, item.EvidenceIDs) || !tools.clientAnswerScope(plain, item.EvidenceIDs) {
		return reject("source_or_domain")
	}
	// The published field agent decides the meaning and risk of advice to
	// an operator. Mechanical checks here protect the issued evidence and
	// transport; a word in prose does not represent an executed operation.
	if !reviewed {
		inputs := tools.question + "\n" + tools.message + "\n" + strings.Join(tools.answers, "\n") + "\n" + strings.Join(tools.fieldReports, "\n")
		if managementRejection(inputs, plain) != "" || offerFromCert.MatchString(plain) || unsupportedBrowserHandshake(inputs, plain) {
			return reject("domain_inference")
		}
	}
	// Preserve the exact-step policy of legacy manual review, while the
	// ordinary published workflow relies on its agent's semantic judgment.
	var original, failure string
	if !tools.fieldWorkflow {
		original = withoutChangeWarnings(strings.Join(passages, "\n"))
		failure = fieldOperationRejection(plain, original)
	}
	if failure != "" {
		if !reviewed {
			return reject(failure)
		}
		// Keep a complete source-grounded diagnostic prefix when a later
		// unsupported change cannot be delivered. Never retain a partial
		// code block or any instruction after the rejected section.
		var safe []string
		for _, paragraph := range strings.Split(text, "\n\n") {
			if fieldOperationRejection(inlineText(paragraph), original) != "" {
				// Markdown steps often share a paragraph. Retain complete
				// one-line list items preceding an unsupported later item;
				// never split a code fence or a multi-line instruction.
				rows := strings.Split(paragraph, "\n")
				start := 0
				if !manualListPrefix.MatchString(rows[0]) {
					start = 1
				}
				if start < len(rows) && !strings.Contains(paragraph, "```") && !slices.ContainsFunc(rows[start:], func(line string) bool {
					return !manualListPrefix.MatchString(line)
				}) && (start == 0 || fieldOperationRejection(inlineText(rows[0]), original) == "") {
					end := start
					for end < len(rows) && fieldOperationRejection(inlineText(rows[end]), original) == "" {
						end++
					}
					if end > start {
						safe = append(safe, strings.Join(rows[:end], "\n"))
					}
				}
				break
			}
			safe = append(safe, paragraph)
		}
		prefix := strings.TrimSpace(strings.Join(safe, "\n\n"))
		if prefix != "" && len(prefix) < len(text) && strings.Count(prefix, "```")%2 == 0 && fieldOperationRejection(inlineText(prefix), original) == "" {
			item.Text = prefix + "\n\n请先按已核实的内容推进，后续变更方式仍需查证。"
			if revised := tools.renderFieldGuidance(item, true); revised != "" {
				if tools.service != nil {
					tools.activity("semantic_review", "trimmed_operation")
				}
				return revised
			}
		}
		return reject(failure)
	}
	if !reviewed && tools.service != nil {
		tools.activity(stage, "accepted")
	}
	return text + referenceNote + "〔" + first.product + " · " + strings.Join(titles, "、") + "〕"
}
