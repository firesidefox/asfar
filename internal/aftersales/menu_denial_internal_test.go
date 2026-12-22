package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/assert"
)

func TestMenuDenialProductErrorCode(t *testing.T) {
	for _, msg := range []string{"NSAG 错误码：403", "错误代码为 403。", "NSAG 错误码是403"} {
		assert.True(t, unsupportedDenialCause(msg, "说明是后端接口拒绝。"), msg)
		assert.False(t, unsupportedDenialCause(msg, "请核对请求方法、脱敏路径和实际状态码。"), msg)
		assert.False(t, denialNetworkReport("同一会话 F12 看到"+msg), msg)
	}
	for _, msg := range []string{"工单编号 403。", "错误码：4030", "查询返回错误码 403 条记录。", "错误代码：E403"} {
		assert.False(t, unsupportedDenialCause(msg, "说明是后端接口拒绝。"), msg)
	}
}

func TestMenuDenialMultipleNodes(t *testing.T) {
	p := modelInput{Message: "两台设备都打不开，见截图。", Defaults: []string{"nsag"},
		Site: catalog.Observations{{ProductID: "nsag"}, {ProductID: "nsag"}}}
	draft := codex.AnswerItem{Kind: "clarify", Field: "time", Question: "截图显示 HTTP 403，说明是后端接口拒绝。请提供时间。"}
	for _, product := range []string{"nsag", "aisg", ""} {
		p.Site[1].ProductID = product
		got, why := p.checkedClarification(draft, p.Message)
		if product == "nsag" {
			assert.Equal(t, "menu_inference", why)
			assert.NotContains(t, got.Question, "后端接口拒绝")
		} else {
			assert.NotEqual(t, "menu_inference", why)
		}
	}
}

func TestMenuDenialStatusOnlyInDraft(t *testing.T) {
	const question = "反代页面打不开，请看 F12 截图。"
	p := modelInput{Message: "是 NSAG 7.0.29.2，刚才的图就是这台设备。", Defaults: []string{"nsag"},
		Images: []imageRef{{Number: 1, MessageRef: "other"}}}
	for _, draft := range []string{
		"截图显示 HTTP 403，说明是后端接口拒绝。",
		"图中 app.js 返回 403，确定是网关拦截。",
		"截图显示 403 Forbidden。当前账号没有权限。",
		"请求 GET /api/deny 403，说明是代理拒绝。",
		"截图里的 403 说明当前账号没有权限。",
		"图中的 403 说明是后端接口拒绝。",
		"403 说明是后端接口拒绝。",
		"截图显示 HTTP 403，说明是后端返回。",
	} {
		assert.True(t, unsupportedDenialCause(question, draft), draft)
		item, why := p.checkedClarification(codex.AnswerItem{Kind: "clarify", Field: "time", Question: draft + "请补充时间。"}, question)
		assert.Equal(t, "menu_inference", why, draft)
		assert.NotContains(t, item.Question, "403", "a draft cannot establish the status")
		assert.Contains(t, item.Question, "状态码")
	}
	for _, draft := range []string{
		"HTTP 403 不代表是后端接口拒绝。请核对访问日志。",
		"截图中 app.js 返回 403，仅凭状态码不能确定是后端接口拒绝。",
		"截图显示 HTTP 403，没有证据说明是后端接口拒绝。",
		"截图显示 HTTP 403，尚无证据表明是后端接口拒绝。",
		"请核对 HTTP 403 是后端返回还是代理返回。",
		"工单 403 说明是后端接口拒绝。",
		"请求 GET /api/403/details 200。说明是后端接口拒绝。",
		"返回 403 条记录。说明是后端接口拒绝。",
		"截图显示 4030，说明是后端接口拒绝。",
		"工单编号 403，说明是后端接口拒绝。",
		"截图只显示 HTTP 404，说明是后端接口拒绝。",
	} {
		assert.False(t, unsupportedDenialCause(question, draft), draft)
	}
}

// This publication has a menu row but no original confirming the denial route.
// The normal draft checks must still reject unsupported conclusions.
func TestMenuDenialDraftWithoutPublishedRoute(t *testing.T) {
	const question = "NSAG 7.0.29.2 sys 登录，打开链路检测页面看到 403。"
	tools := turnTools{question: question, message: question, evidence: map[string]citation{
		"row": {product: "nsag", role: "current", item: retrieval.Evidence{Excerpt: lookupRow, SourceType: "document", Readable: true, ReviewStatus: "approved", ApplicableTo: "all"}},
	}}
	for _, tc := range []struct{ draft, reason string }{
		{"若只是跳转到无权限页，说明是前端路由守卫拒绝。", "menu_inference"},
		{"若某个接口返回 HTTP 403，则属后端接口拒绝。", "menu_inference"},
		{"其他菜单可见，角色与 License 基本正常。", "menu_inference"},
		{"可以确定是权限不够。", "menu_inference"},
		{"可以确定是账号没有权限。", "menu_inference"},
		{"说明是用户无权限。", "menu_inference"},
		{"403 说明当前账号没有权限。", "menu_inference"},
		{"403，当前账号没有权限。", "menu_inference"},
		{"403 说明当前账户没有权限。", "menu_inference"},
		{"403 说明当前账号没有访问权限。", "menu_inference"},
		{"当前账号缺少权限。", "menu_inference"},
		{"403 说明当前 sys 账号缺少网络诊断权限。", "menu_inference"},
		{"该角色没有网络诊断菜单的访问权限。", "menu_inference"},
		{"当前 sys 用户的菜单权限不足。", "menu_inference"},
		{"请确认当前角色是否缺少网络诊断权限。", ""},
		{"如果该角色没有网络诊断菜单的访问权限，先核对角色。", ""},
		{"仅凭 403 无法确定当前 sys 账号缺少网络诊断权限。", ""},
		{"该角色没有网络诊断菜单的访问权限吗？", ""},
		{"403 确认当前用户无权访问。", "menu_inference"},
		{"后端接口拒绝了这次请求。", "menu_inference"},
		{"请先核对当前用户是否缺少访问权限。", ""},
		{"无法判断当前用户是否无权访问。", ""},
		{"如果当前账号没有访问权限，请核对角色。", ""},
		{"仅建议核对访问权限。", ""},
		{"当前账号缺少权限吗？", ""},
		{"是否由后端接口拒绝了这次请求？", ""},
		{"后端接口拒绝了这次请求吗？", ""},
		{"不能确认当前用户无权访问。", ""},
		{"当前帐号权限不足。", "menu_inference"},
		{"HTTP 403：该用户无权限。", "menu_inference"},
		{"403 不代表角色有误，但当前账户的权限不足。", "menu_inference"},
		{"当前账号权限不足吗？", ""},
		{"当前账户没有权限？请先核实。", ""},
		{"无法确定当前账户权限不足。", ""},
		{"如果当前账号没有权限，先核对角色。", ""},
		{"403 不能说明当前账户没有权限。", ""},
		{"403 表示当前账号权限不足。", "menu_inference"},
		{"403 是因为账号权限不足。", "menu_inference"},
		{"403 代表该账号权限不足。", "menu_inference"},
		{"403 不代表该账号权限不足。", ""},
		{"可能是因为当前账号没有权限。", ""},
		{"不能确定是这个账号权限不足。", ""},
		{"先核对是否是当前账号权限不足。", ""},
		{"403 不代表该账号权限不足，但说明当前用户没有权限。", "menu_inference"},
		{"不能确定是账号没有权限。", ""},
		{"这是前端拦下来的。", "menu_inference"},
		{"说明是后端返回的。", "menu_inference"},
		{"仅凭看到 403 不能确定是账号权限问题。", ""},
		{"可能是前端路由守卫拒绝，先只读核查具体请求。", ""},
		{"需要核实是否属于后端接口拒绝。", ""},
		{"若是权限不够，先核对菜单权限。", ""},
		{"还不能确定是后端返回的。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"row"}, Text: "**请核对启用链路检测。** " + tc.draft})
		assert.Equal(t, tc.reason, reason, tc.draft)
	}
	// Credential wording is checked separately from 403 attribution.
	assert.False(t, unsupportedDenialCause(question, "请确认当前 sys 账号是否缺少网络诊断权限。"))
	assert.False(t, unsupportedDenialCause(question, "请核对当前账号是否有权限。"))
	assert.False(t, unsupportedDenialCause(question, "请先核对当前账号是否缺少访问权限。"))
	for _, observation := range []string{
		question + "F12 需要看什么？",
		"管理台网络面板里有一条请求返回 HTTP 403。",
		"NSAG 管理台 F12 里面 XHR 请求返回了 403。",
		"NSAG 管理台打开链路检测页面报 403。",
		"NSAG 管理台打开链路检测页面返回了 403。",
		"NSAG 7.0.29.2 sys 登录，打开链路检测页面报错：403。",
		"管理台 Network 里请求是 HTTP/1.1 403 Forbidden。",
		"管理台 Network 里请求是 HTTP/2 403。",
		"管理台 Network 里 GET /diagnosis/view 403 Forbidden",
		"管理台 F12 里 POST /diagnosis/test 403。",
		"网络面板有一条请求，状态码：403。",
		"管理台地址栏跳转到了 /403。",
	} {
		tools.question, tools.message = observation, observation
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"row"},
			Text: "**请核对启用链路检测。** 说明是后端接口拒绝。"})
		assert.Equal(t, "menu_inference", reason, observation)
	}
	for _, msg := range []string{"管理台请求返回了 4030。", "工单编号 403。", "查询返回了 403 条记录。",
		"管理台 F12 里 GET /api/403/details 200。", "管理台 F12 里请求返回 403 条记录。", "管理台 F12 里 GET /diagnosis/view 4030。"} {
		assert.False(t, unsupportedDenialCause(msg, "说明是后端接口拒绝。"), msg)
	}
	for _, inputs := range [][]string{
		{"NSAG 管理台 XHR 请求返回了 403。", "7.0.29.2"},
		{"NSAG 管理台页面打不开。", "管理台页面跳转到了 /403。", "7.0.29.2"},
	} {
		tools.question, tools.answers, tools.message = inputs[0], inputs[1:], inputs[len(inputs)-1]
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"row"},
			Text: "**请核对启用链路检测。** 说明是后端接口拒绝。"})
		assert.Equal(t, "menu_inference", reason, inputs)
	}
}
