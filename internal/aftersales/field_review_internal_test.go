package aftersales

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestFieldReviewPreservesSourcedCapability(t *testing.T) {
	c := citation{product: "nsag", role: "current", original: true, item: retrieval.Evidence{
		SourceType: "document", Title: "SNMP", ReviewStatus: "approved", Readable: true, ApplicableTo: "7.0.x",
		Excerpt: "SNMP 轮询支持 v2c 和 v3。默认 UDP 161。",
	}}
	tools := turnTools{question: "NSAG SNMP 有哪些协议？", evidence: map[string]citation{"opened": c}}
	item := codex.AnswerItem{Kind: "guidance", Text: "**NSAG 7.0.x 支持 SNMP v2c/v3。** 默认端口 UDP 161。", EvidenceIDs: []string{"opened"}}
	require.Contains(t, tools.reviewedFieldGuidance(item, "unverified_claim"), "支持 SNMP v2c/v3")
	item.Text += "请上传密钥=private-secret。"
	require.Empty(t, tools.reviewedFieldGuidance(item, "private_or_invalid"))
	item.Text = "**NSAG SNMP 轮询。** 请检查 10.20.30.40。"
	require.Empty(t, tools.reviewedFieldGuidance(item, "private_or_invalid"))
	c.item.Excerpt += "监听地址 0.0.0.0。只读检查 IPv4 127.0.0.1。"
	tools.evidence["opened"] = c
	item.Text = "**NSAG SNMP 轮询。** 默认监听地址 0.0.0.0。只读检查 IPv4 127.0.0.1。"
	require.Contains(t, tools.reviewedFieldGuidance(item, "private_or_invalid"), "监听地址 0.0.0.0")
	item.Text = "**NSAG SNMP 轮询。** 对照 `https://<入口>/<路径>`。"
	require.Contains(t, tools.reviewedFieldGuidance(item, "reserved"), "https://<入口>/<路径>")
	item.Text = "**NSAG SNMP 轮询。**\n判断数据来源：核对标准 OID。"
	require.Contains(t, tools.reviewedFieldGuidance(item, "reserved"), "判断数据来源：")
	item.Text = "**NSAG SNMP 轮询。** 网关 IP、团体名、账号口令用现场值代入。"
	require.Contains(t, tools.reviewedFieldGuidance(item, "private_or_invalid"), "账号口令用现场值代入")
	item.Text = "**NSAG SNMP 轮询。** 认证/加密口令（口令按现场管理要求设置，如 `AUTH_PASSWORD`、`PRIV_PASSWORD`）。"
	cleaned := tools.reviewedFieldGuidance(item, "private_or_invalid")
	require.Contains(t, cleaned, "SNMP 轮询")
	require.Contains(t, cleaned, "AUTH_PASSWORD")
	item.Text = "**NSAG SNMP 轮询。** 参阅 https://example.internal/private-material。"
	cleaned = tools.reviewedFieldGuidance(item, "private_or_invalid")
	require.Contains(t, cleaned, "SNMP 轮询")
	require.NotContains(t, cleaned, "example.internal")
	item.Text = "**NSAG SNMP 轮询。** 已核对 gateway-console@7.0.29.2。\n\n来源：SNMP"
	cleaned = tools.reviewedFieldGuidance(item, "reserved")
	require.Contains(t, cleaned, "gateway-console@7.0.29.2")
	require.NotContains(t, cleaned, "来源：SNMP")
	item.Text = "**NSAG SNMP 轮询。** 请 @研发负责人核查。"
	require.Empty(t, tools.reviewedFieldGuidance(item, "reserved"))
	item.Text = "**NSAG SNMP 轮询。** 不建议直接删除正在写入的日志。"
	require.Contains(t, tools.reviewedFieldGuidance(item, "unsafe_operation"), "不建议直接删除")
	item.Text += "随后请重启网关。"
	require.Empty(t, tools.reviewedFieldGuidance(item, "unsafe_operation"))
	item.Text = "**NSAG SNMP 轮询。** 回退时删除该段配置并重新发布。"
	require.Contains(t, tools.reviewedFieldGuidance(item, "unsafe_operation"), "回退时删除该段配置")
	item.Text = "**NSAG SNMP 轮询。** 删除该段配置并重新发布。"
	require.Empty(t, tools.reviewedFieldGuidance(item, "unsafe_operation"))
	item.Text = "**NSAG SNMP 轮询。**（ev_1）\n\n先检查监听状态。\n\n删除日志目录。"
	cleaned = tools.reviewedFieldGuidance(item, "unsafe_operation")
	require.Contains(t, cleaned, "先检查监听状态")
	require.NotContains(t, cleaned, "删除日志目录")
	require.NotContains(t, cleaned, "ev_1")
	require.Empty(t, fieldOperationRejection("curl.exe -sS -i '%BACKEND_URL%/Login/GetAuthCode'", ""))
	require.Equal(t, "operation_not_in_source", fieldOperationRejection("curl -i -ddata http://localhost/", ""))
	require.Empty(t, fieldOperationRejection("curl -sS -D - -o /tmp/captcha.bin --max-time 15 https://gateway/Login/GetAuthCode", ""))
	require.Equal(t, "operation_not_in_source", fieldOperationRejection("curl -sS -D - -o /tmp/../../etc/passwd https://gateway/", ""))
	require.Equal(t, "operation_not_in_source", fieldOperationRejection("curl -sS -D - -o /tmp/captcha.bin -X POST https://gateway/", ""))
	require.Empty(t, fieldOperationRejection("把 Host 回退为原值（清空或恢复原填写值）保存发布。", ""))
	require.Equal(t, "operation_not_in_source", fieldOperationRejection("清空数据库或清空日志。", ""))
	item.Text = "**NSAG SNMP 轮询。** 请重启网关。"
	require.Empty(t, tools.reviewedFieldGuidance(item, "unsafe_operation"))
	c.item.Excerpt += "不要重启网关。"
	tools.evidence["opened"] = c
	require.Empty(t, tools.reviewedFieldGuidance(item, "unsafe_operation"))
	item.Text = "**NSAG SNMP 轮询支持 v2c。**"
	c.original = false
	tools.evidence["opened"] = c
	require.Empty(t, tools.reviewedFieldGuidance(item, "unverified_claim"))
}

func TestFieldReviewKeepsSafeStepsAndLiteralControls(t *testing.T) {
	require.Empty(t, fieldOperationRejection("当前截图不能支持直接改 default_type、强制 Content-Type。", ""))
	require.Empty(t, fieldOperationRejection("保存并仅发布该资源，不重启网关、不改全局配置。", ""))
	require.Empty(t, fieldOperationRejection("暂不建议直接改后台配置或重启服务。", ""))
	require.Empty(t, fieldOperationRejection("禁用缓存或用无痕窗口重开登录页，F12 查看响应。", ""))
	require.Empty(t, fieldOperationRejection("先禁用浏览器缓存再刷新。也不必为此重启网关。", ""))
	require.Equal(t, "operation_not_in_source", fieldOperationRejection("禁用浏览器缓存，随后禁用网关缓存。", ""))
	require.Empty(t, fieldOperationRejection("截图列表那一行显示「取消公开/下载/删除」，可点下载核对。", ""))
	require.Equal(t, "operation_not_in_source", fieldOperationRejection("点击「删除」按钮并清空文件。", ""))
	require.Equal(t, "operation_not_in_source", fieldOperationRejection("不重启网关，但直接删除文件。", ""))
	c := citation{product: "nsag", role: "current", original: true, item: retrieval.Evidence{
		Title: "文件管理", SourceType: "document", ReviewStatus: "approved", Readable: true, ApplicableTo: "all",
		Excerpt: "系统配置的文件管理可上传文件，设为公开后下载。终端下载并安装验证。",
	}}
	tools := turnTools{question: "安装包如何公开分发", evidence: map[string]citation{"opened": c}}
	item := codex.AnswerItem{Kind: "guidance", Text: "**安装包可通过文件管理公开分发。**\n\n操作步骤：\n1. 上传安装包。\n2. 设为公开，验证下载。\n3. 终端安装并验证。\n4. 删除原文件。", EvidenceIDs: []string{"opened"}}
	body := tools.reviewedFieldGuidance(item, "unsafe_operation")
	require.Contains(t, body, "1. 上传安装包。")
	require.Contains(t, body, "3. 终端安装并验证。")
	require.NotContains(t, body, "删除原文件")
}

func TestOrdinaryFieldDeliveryUsesGroundedDraftWithoutSecondModel(t *testing.T) {
	c := citation{product: "nsag", role: "current", original: true, item: retrieval.Evidence{
		SourceType: "document", Title: "HTTP 请求对照", ReviewStatus: "approved", Readable: true, ApplicableTo: "7.0.x",
		Excerpt: "反向代理请求根据 Host 和 Referer 判定来源。已核查的请求应保持其余条件一致。",
	}}
	tools := turnTools{fieldWorkflow: true, question: "NSAG 验证码异常，后端 http://10.0.0.8/，网关 https://10.0.0.9/", evidence: map[string]citation{"opened": c}}
	p := modelInput{Guide: "已发布售后工作流"}
	item := codex.AnswerItem{Kind: "guidance", Text: "**核对 Referer 来源。** 保持 Host 等其他条件一致，执行：\n```bash\ncurl -sS -w '%{content_type}' -o /dev/null -e 'https://10.0.0.9/' 'http://10.0.0.8/Login/GetAuthCode'\n```", EvidenceIDs: []string{"opened"}}
	body := tools.directFieldGuidance(p, item)
	require.Contains(t, body, "curl -sS")
	require.Contains(t, body, "HTTP 请求对照")
	item.Text += "\n\n禁用本次测试的浏览器缓存，再刷新；恢复时删除本次新增的临时 Header 配置并发布。不要全局删除 Referer，不要强制修改 Content-Type，无需重启网关。"
	for _, answer := range []string{tools.directFieldGuidance(p, item), tools.reviewedFieldGuidance(item, "unsafe_operation")} {
		require.Contains(t, answer, "禁用本次测试的浏览器缓存")
		require.Contains(t, answer, "删除本次新增的临时 Header 配置")
		require.Contains(t, answer, "不要全局删除 Referer")
	}
	item.Text += "\n\n请上传密钥=private-secret。"
	require.Empty(t, tools.directFieldGuidance(p, item))
	require.Empty(t, tools.reviewedFieldGuidance(item, "unsafe_operation"))
	item.Text = "核对 Referer 来源。"
	item.EvidenceIDs = []string{"unknown"}
	require.Empty(t, tools.directFieldGuidance(p, item))
	item.EvidenceIDs = []string{"opened"}
	c.original = false
	tools.evidence["opened"] = c
	require.Empty(t, tools.directFieldGuidance(p, item))
}

func TestOnlyPublishedSeriesRequiresOneFamily(t *testing.T) {
	p := catalog.Product{Versions: []catalog.Version{
		{Series: "7.0.x", Status: "active"}, {Series: "7.0.x", Status: "retired"}, {Series: "8.0.x", Status: "draft"},
	}}
	require.Equal(t, "7.0.x", onlyPublishedSeries(p))
	p.Versions[2].Status = "active"
	require.Empty(t, onlyPublishedSeries(p))
}

func TestFieldBindsOnlyExactOpenedMaterialParent(t *testing.T) {
	parent := citation{product: "nsag", role: "current", object: "device", original: true, item: retrieval.Evidence{
		Title: "正式手册", SourceType: "document", ReviewStatus: "approved", Readable: true, ApplicableTo: "all", DocumentID: "doc", Excerpt: "配置方法",
	}}
	material := citation{product: "nsag", role: "current", object: "device", original: true, parentOriginal: "parent", item: retrieval.Evidence{
		Title: "配套原文", SourceType: "reference", ReviewStatus: "reference_verified", Readable: true, ApplicableTo: "all", DocumentID: "doc", SourceRevision: "rev", Excerpt: "具体字段",
	}}
	tools := turnTools{evidence: map[string]citation{"parent": parent, "material": material}}
	ids := tools.withFieldParents([]string{"material"})
	require.Equal(t, []string{"material", "parent"}, ids)
	require.True(t, tools.materialsAnchored(ids))
	parent.original = false
	tools.evidence["parent"] = parent
	require.Equal(t, []string{"material"}, tools.withFieldParents([]string{"material"}))
	parent.original, parent.object = true, "another-device"
	tools.evidence["parent"] = parent
	require.Equal(t, []string{"material"}, tools.withFieldParents([]string{"material"}))
}

func TestFieldReviewSelectsOpenedOriginalWhenDraftContainsUnknownCitation(t *testing.T) {
	const original = "ev_123456789012345"
	tools := turnTools{evidence: map[string]citation{original: {
		product: "nsag", role: "current", object: "gateway", original: true,
		item: retrieval.Evidence{SourceType: "source", Title: "界面字段", Excerpt: "配置项实际存在。", Readable: true,
			ReviewStatus: "source_verified", SourceRevision: "release", ApplicableTo: "7.0.21.14"},
	}}}
	item := codex.AnswerItem{Kind: "guidance", Text: "请核对配置项。", EvidenceIDs: []string{original, "ev_000000000000000"}}
	require.Equal(t, []string{original}, tools.reviewOriginals(t.Context(), modelInput{Guide: "产品工作流"}, item, "unverified_claim"))
	item.EvidenceIDs = []string{"ev_000000000000000"}
	require.Empty(t, tools.reviewOriginals(t.Context(), modelInput{Guide: "产品工作流"}, item, "unverified_claim"))
}

func TestFieldCredentialLabels(t *testing.T) {
	for _, text := range []string{"认证密码、加密密码。", "认证密码 -x AES -X 加密密码 NSAG地址:161"} {
		require.NotContains(t, fieldCredentialLabel.ReplaceAllString(text, "凭据字段${1}"), "密码")
	}
	for _, text := range []string{"认证密码=Secret123", "加密密码 privateSecret"} {
		require.Equal(t, text, fieldCredentialLabel.ReplaceAllString(text, "凭据字段${1}"))
	}
	require.True(t, reportedImplementationIdentifier("旧版本如何配置 X‑Forwarded‑Proto？", "x_forwarded_proto"))
	require.False(t, reportedImplementationIdentifier("旧版本如何配置 X‑Forwarded‑Proto？", "other_forwarded_proto"))
	text := "v3：支持 authPriv，需填用户名、认证算法（MD5/SHA）与认证密码、加密算法（AES/DES）与加密密码。\n" +
		"snmpwalk -v 3 -l authPriv -a MD5 -u 用户名 -A 认证密码 -x AES -X 加密密码 NSAG地址:161 .1.3.6.1.4.1.39908"
	validation := fieldCredentialLabel.ReplaceAllString(text, "凭据字段${1}")
	require.Equal(t, validation, privacy.ManualText(validation))
	text = "报“没有匹配的签名证书密钥”，先核对公钥。"
	validation = fieldCredentialLabel.ReplaceAllString(text, "凭据字段${1}")
	require.Equal(t, validation, privacy.ManualText(validation))
}

func TestCompactGatewayReleaseIsAmbiguous(t *testing.T) {
	raw, version := compactGatewayRelease("524网关 正向代理 访问速度慢")
	require.Equal(t, "524", raw)
	require.Equal(t, "5.2.4", version)
	require.True(t, compactVersionConfirmed.MatchString("是的  网关版本"))
}

func TestFieldContinuationOfActualReportedStepAndImage(t *testing.T) {
	prior := conversation{Original: "反向代理后验证码未显示", Recent: []string{"反向代理后验证码未显示"}, AskedAt: 10}
	p := modelInput{}
	for _, m := range []ingress.Message{
		{Text: "自定义 Host 字段改成原应用地址还是不行", CreatedAt: 11, Images: []ingress.Image{{Number: 1}}},
		{CreatedAt: 12, Images: []ingress.Image{{Number: 1}}},
	} {
		require.True(t, p.fieldContinuation(m, prior))
	}
	require.False(t, p.fieldContinuation(ingress.Message{Text: "另一个问题，怎么配置 SNMP？", CreatedAt: 11}, prior))
	require.True(t, p.fieldContinuation(ingress.Message{Text: "还是无法显示验证码", CreatedAt: 11 + 12*60*1000}, prior))
	require.False(t, p.fieldContinuation(ingress.Message{Text: "还是无法显示验证码", CreatedAt: 11 + 3*60*60*1000}, prior))
	prior.Recent = nil
	require.False(t, p.fieldContinuation(ingress.Message{CreatedAt: 11, Images: []ingress.Image{{Number: 1}}}, prior))
}

func TestFieldHistoryKeepsEarlierDeliveredActions(t *testing.T) {
	prior := conversation{Original: "登录页验证码不显示", AskedAt: 10, Recent: []string{"登录页验证码不显示", "Host 改了仍失败"},
		FieldHistory: []fieldExchange{{Message: "登录页验证码不显示", Reply: "先做 Host 对照。"}, {Message: "Host 改了仍失败", Reply: "检查响应正文和无痕窗口。"}}}
	msg := ingress.Message{Text: "无痕还是失败", CreatedAt: 11}
	var next conversation
	p := modelInput{Previous: &previousCase{Original: prior.Original}}
	p.rememberField(msg, prior, &next)
	require.Equal(t, prior.FieldHistory, p.FieldHistory)
	rememberFieldExchange(&next, "turn-3", msg.Text, "对照 Referer。")
	require.Len(t, next.FieldHistory, 3)
	require.Equal(t, "先做 Host 对照。", next.FieldHistory[0].Reply)
	var unrelated conversation
	p = modelInput{}
	p.rememberField(ingress.Message{Text: "另一个问题，配置 SNMP", CreatedAt: 12}, prior, &unrelated)
	require.Empty(t, p.FieldHistory)
	require.Empty(t, unrelated.FieldHistory)
}

func TestFieldDialogueSurvivesNewFailureCaption(t *testing.T) {
	prior := conversation{Original: "怎么把中间件挂在NSAG网关", AskedAt: 10,
		Recent:       []string{"怎么把中间件挂在NSAG网关"},
		FieldHistory: []fieldExchange{{Message: "怎么把中间件挂在NSAG网关", Reply: "将安装包公开供终端下载。"}}}
	m := ingress.Message{Text: "上传中间件失败", CreatedAt: 10 + (15 * time.Minute).Milliseconds(), Images: []ingress.Image{{Number: 1}}}
	p := modelInput{}
	var next conversation
	p.rememberField(m, prior, &next)
	require.Nil(t, p.Previous, "dialogue does not require inheriting case scope")
	require.Equal(t, prior.FieldHistory, p.FieldHistory)
	require.Equal(t, prior.FieldHistory, next.FieldHistory)
	require.Equal(t, append(slices.Clone(prior.Recent), m.Text), next.Recent)
	require.Empty(t, p.Site)
	p = modelInput{}
	p.rememberField(ingress.Message{Text: "另一个问题，SNMP 怎么配置", CreatedAt: m.CreatedAt}, prior, &next)
	require.Empty(t, p.FieldHistory)
	require.Empty(t, next.FieldHistory)
}

func TestFieldDialogueIncludesTenPairedExchanges(t *testing.T) {
	var next conversation
	for i := range 12 {
		rememberFieldExchange(&next, fmt.Sprintf("turn-%d", i), fmt.Sprintf("report-%d", i), fmt.Sprintf("reply-%d", i))
	}
	require.Len(t, next.FieldHistory, 10)
	require.Equal(t, "turn-2", next.FieldHistory[0].MessageRef)
	require.Equal(t, "reply-11", next.FieldHistory[9].Reply)
}

func TestFieldResolutionUsesExplicitOperatorFeedback(t *testing.T) {
	p := modelInput{FieldHistory: []fieldExchange{{Message: "验证码不显示", Reply: "核对请求来源"}}}
	msg := ingress.Message{Text: "脚本配置后，问题已解决", Images: []ingress.Image{{Number: 1}}}
	require.True(t, p.confirmedFieldResolution(msg))
	msg.Text = "脚本配置后，问题还没解决"
	require.False(t, p.confirmedFieldResolution(msg))
	msg.Text = "脚本配置后，问题已解决"
	require.False(t, (modelInput{}).confirmedFieldResolution(msg))
	body := fieldResolutionObservation("验证码已恢复，截图响应为 image/Gif，617 字节。再用新验证码登录验证一次。")
	require.Contains(t, body, "617 字节")
	require.Contains(t, body, "新验证码登录")
	require.Equal(t, fieldResolutionReply, fieldResolutionObservation("请上传密钥=private-secret。"))
}

func TestFieldValidationProtectsOnlyReportedAddresses(t *testing.T) {
	tools := turnTools{question: "后端 http://10.10.12.26:6102/，网关 https://10.10.5.114:6102/", fieldWorkflow: true, fieldImageReview: true}
	known := `curl -i "http://10.10.12.26:6102/Login/GetAuthCode"`
	require.Empty(t, privacyCategory(tools.fieldValidationText(known)))
	placeholder := `http://10.10.12.26:6102/Login/GetAuthCode?time=实际值`
	protected, restore := tools.protectFieldValues(placeholder, true)
	require.Equal(t, placeholder, restore.Replace(privacy.ManualText(protected)))
	secretURL := `http://10.10.12.26:6102/Login/GetAuthCode?token=secret-value`
	protected, restore = tools.protectFieldValues(secretURL, true)
	require.NotContains(t, restore.Replace(privacy.ManualText(protected)), "secret-value")
	require.Equal(t, "address", privacyCategory(tools.fieldValidationText("请访问 10.1.2.3")))
	require.Equal(t, "redaction", privacyCategory(tools.fieldValidationText("密码=secret-value")))
	require.Empty(t, markupCategory(tools.fieldValidationText("版本 >=7.0.29.2；请求 https://<后端地址>/<路径>")))
}

func TestFieldInputKeepsOnlyReportedDiagnosticEndpoints(t *testing.T) {
	input := "应用地址：[http://10.10.12.26:6102/](http://10.10.12.26:6102/) 网关 https://10.10.5.114:6102/Login/GetAuthCode，另有 http://user:abc@10.0.0.1、http://10.0.0.2/path?token=secret、https://example.com/file，密码=pass-secret。"
	clean := fieldInputText(input)
	require.Contains(t, clean, "http://10.10.12.26:6102/")
	require.Contains(t, clean, "https://10.10.5.114:6102/Login/GetAuthCode")
	for _, private := range []string{"user:abc", "token=secret", "example.com", "pass-secret"} {
		require.NotContains(t, clean, private)
	}
}

func TestFieldOpeningPreservesInlineEmphasisAndSteps(t *testing.T) {
	require.Equal(t, "**现场返回 HTML。**\n\n打开响应正文核对。", normalizeFieldOpening("现场返回 **HTML**。打开响应正文核对。"))
	require.Equal(t, "**现场返回 HTML。**\n\n查看正文。", normalizeFieldOpening("现场返回 **HTML。**查看正文。"))
	require.Equal(t, "**保持当前配置。**", normalizeFieldOpening("**保持当前配置。**"))
}

func TestCompletedFieldReplyDoesNotRecommendANewChange(t *testing.T) {
	text := "**验证码已恢复显示，现场反馈已确认。**\n\n将原有脚本内容清空并发布。"
	got := completedFieldReply("脚本配置后，问题已解决", text)
	require.Contains(t, got, "验证码已恢复显示")
	require.Contains(t, got, "复验")
	require.NotContains(t, got, "清空")
	require.Equal(t, text, completedFieldReply("还是失败", text))
}
