package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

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
		{"仅凭看到 403 不能确定是账号权限问题。", ""},
		{"可能是前端路由守卫拒绝，先只读核查具体请求。", ""},
		{"需要核实是否属于后端接口拒绝。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"row"}, Text: "**请核对启用链路检测。** " + tc.draft})
		require.Equal(t, tc.reason, reason, tc.draft)
	}
	for _, observation := range []string{
		question + "F12 需要看什么？",
		"管理台网络面板里有一条请求返回 HTTP 403。",
		"管理台地址栏跳转到了 /403。",
	} {
		tools.message = observation
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"row"},
			Text: "**请核对启用链路检测。** 说明是后端接口拒绝。"})
		require.Equal(t, "menu_inference", reason, observation)
	}
}
