package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestManagementAccessBoundaries(t *testing.T) {
	tools := turnTools{evidence: map[string]citation{"a": {product: "nsag", item: retrieval.Evidence{Excerpt: "远程运维优先受控管理通道，限定来源的内网可评估反代。"}}}}
	for _, tc := range []struct{ question, text, want string }{
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "可以发布，但先确定用途。", "management_access"},
		{"管理页反代怎么做？", "可以直接发布管理页面。", "management_access"},
		{"能反代管理台吗？", "管理页面可以作为反向代理资源发布。", "management_access"},
		{"远程访问本机管理台，用 UKey 登录。", "使用 UKey 只能改用 TCP 反向代理。", "management_access"},
		{"管理台反代，如何选方案？", "请直接将管理面发布到公网。", "management_access"},
		{"管理台反代，如何选方案？", "先确认用途，不要直接将管理面发布到公网。管理员用 UKey 还是用口令？", ""},
		{"管理台反代，如何选方案？", "在限定来源的内网可以评估反代。握手时选证书再评估 TCP 透传。", ""},
		{"管理台反代，如何选方案？", "并非只能用 TCP 透传。先确认认证阶段。", ""},
		{"管理台反代，如何选方案？", "管理员用口令还是 UKey？", "private_or_invalid"},
		{"管理台反代，如何选方案？", "口令=sample-value", "private_or_invalid"},
		{"管理台上发布资源时保存失败", "可以发布，但先确定用途。", ""},
	} {
		tools.question = tc.question
		_, reason := tools.publishedGuidance(codex.AnswerItem{Text: "**" + tc.text + "** 远程运维优先受控管理通道。", EvidenceIDs: []string{"a"}})
		require.Equal(t, tc.want, reason, tc.question+tc.text)
	}
}

func TestManagementAccessFollowupNeedsDeliveredRequest(t *testing.T) {
	const remote = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const stage = "请确认 UKey 是握手选证书，还是在登录页签名？"
	const feedback = "打开页面前就要选证书。"
	for _, tc := range []struct {
		original, reply, answer string
		keep                    bool
	}{
		{remote, stage, feedback, true},
		{remote, "管理员用 UKey 还是用口令？", "UKey 登录。", true},
		{remote, "管理员用 UKey 还是用口令？", "为什么 UKey 登录失败？", false},
		{remote, stage, "是登录页签名时才用 UKey。", true},
		{remote, "请确认允许的来源、本机还是另一台管理台，管理员用 UKey 还是用口令？", "外地临时维护本机管理台，用 UKey 登录。", true},
		{remote, "访问时可能有 UKey 握手选证书和登录页签名的区别。", feedback, false},
		{remote, "请问当前管理台版本？〔nsag · " + stage + "〕", feedback, false},
		{remote, "管理员用 UKey 还是用口令？", feedback, false},
		{remote, stage, "另一个问题，打开页面前就要选证书。", false},
		{"如何给普通用户申请证书？", stage, feedback, false},
	} {
		prev := conversation{Original: tc.original, LastGuidance: tc.reply, LastComposed: true, AskedAt: 100}
		m := ingress.Message{Text: tc.answer, CreatedAt: 101}
		p := modelInput{}
		require.Equal(t, tc.keep, p.continueGuidance(m, prev) != nil, tc.reply)
		m.CreatedAt = 601000
		require.Nil(t, p.continueGuidance(m, prev))
	}
}

func TestManagementClarificationAcceptsRequestedMethodOnly(t *testing.T) {
	p := modelInput{}
	m := ingress.Message{Text: "用 UKey 登录。", CreatedAt: 101}
	prev := conversation{Original: "如何反代本机管理页面？", AskedAt: 100,
		Question: &codex.AnswerItem{Kind: "clarify", Field: "purpose", Question: "管理员用 UKey 还是用口令？"}}
	require.NotNil(t, p.match(m, prev))
	m.CreatedAt = 601000
	require.Nil(t, p.match(m, prev))
	m.CreatedAt = 101
	prev.Question.Question = "需要从什么网络访问？"
	require.Nil(t, p.match(m, prev))
}
