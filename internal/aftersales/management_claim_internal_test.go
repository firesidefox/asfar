package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestManagementLoginLabelsRequireApprovedDocument(t *testing.T) {
	const phrase = "请先核对管理员登录方式。"
	const answer = "**请先核对管理员登录方式。** 如果使用密码登录，请核对登录结果。"
	for _, tc := range []struct {
		product, status string
		readable        bool
		want            string
	}{
		{"nsag", "approved", true, ""},
		{"other", "approved", true, "private_or_invalid"},
		{"nsag", "unreviewed", true, "private_or_invalid"},
		{"nsag", "approved", false, "private_or_invalid"},
	} {
		tools := turnTools{question: "管理员登录方式怎么核对？", evidence: map[string]citation{}}
		e := retrieval.Evidence{ID: "sample", DocumentID: "doc", SourceType: "document", ReviewStatus: tc.status, Readable: tc.readable, Excerpt: phrase + "管理员密码登录，口令 vs UKey 证书。密码=VerySecret"}
		tools.retainEvidence(retrieval.Query{ProductID: tc.product}, &e)
		require.NotContains(t, e.Excerpt, "VerySecret")
		if tc.want == "" {
			require.Contains(t, e.Excerpt, "密码登录")
		} else {
			require.NotContains(t, e.Excerpt, "密码登录")
		}
		check := func(text string) string {
			_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: []string{e.ID}})
			return reason
		}
		require.Equal(t, tc.want, check(answer))
		require.Equal(t, tc.want, check(answer+"不能把密码登录示例直接套用到 UKey 认证。"))
		for _, suffix := range []string{
			"密码登录=VerySecret", "密码登录：VerySecret", "密码登录的值是 VerySecret", "密码登录VerySecret",
			"口令登录。", "token=VerySecret", "密码登录，口令=VerySecret",
			"不能把密码登录示例=VerySecret", "将密码登录示例直接套用到 UKey，密码：VerySecret", "将口令登录示例直接套用到 UKey。",
			"将密码登录示例套用=VerySecret",
		} {
			require.Equal(t, "private_or_invalid", check(answer+suffix), suffix)
		}
	}
}

func TestManagementAccessSeparatesNetworkAndAuthentication(t *testing.T) {
	const remote = "外地临时维护本机管理台，用 UKey 登录，应该优先用什么接入方式？"
	const evidence = "远程运维优先受控管理通道。"
	check := func(product, question, text string) string {
		tools := turnTools{question: question, evidence: map[string]citation{
			"a": {product: product, item: retrieval.Evidence{Excerpt: evidence}},
		}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**" + evidence + "**\n" + text, EvidenceIDs: []string{"a"},
		})
		return reason
	}
	for _, text := range []string{
		"用 UKey 就一定是双向 TLS。",
		"管理员使用 UKey 登录就说明已启用双向 TLS。",
		"UKey 登录等同于 mTLS。",
		"HTTPS 反代会自动透传客户端证书。",
		"HTTPS 反代就能透传客户端证书。",
		"普通 HTTPS 反向代理默认会透明传递客户端证书。",
		"VPN 连通就等于已通过管理员登录。",
		"L3VPN 连接成功就代表管理员已登录。",
		"VPN 连通后，无需单独管理员登录。",
		"连上 VPN 后无需单独进行管理员认证。",
		"无须管理员再次登录。",
		"不能假设 HTTPS 反代会自动透传客户端证书，但 VPN 连通就等于已通过管理员登录。",
		"内网访问另一台管理台属于限定来源的内网国密访问场景。",
		"只有给内网访问另一台管理台时，才属于需要评估反代的场景。",
		"只要是内网访问对端管理页面就必须反代。",
	} {
		require.Equal(t, "management_access", check("nsag", remote, text), text)
		require.Empty(t, check("other", remote, text), text)
		require.Empty(t, check("nsag", "管理台上发布资源时保存失败", text), text)
	}
	for _, text := range []string{
		"使用 UKey 不一定是双向 TLS，先区分登录页签名和握手时选证书。",
		"不能认定用 UKey 就一定是双向 TLS。",
		"如果后端要求双向 TLS，再评估怎样保留握手。",
		"不要假定普通 HTTPS 反向代理会自动透传客户端证书。",
		"普通 HTTPS 反向代理会自动透传客户端证书吗？请先核对现场握手。",
		"“HTTPS 反代会自动透传客户端证书”这一说法不成立。",
		"请实测 HTTPS 反代是否透传客户端证书。",
		"若实测确认 HTTPS 反代会透传客户端证书，仍需验证管理员登录。",
		"VPN 连通不等于已通过管理员登录。",
		"VPN 连通后，请单独验证管理员登录。",
		"不能认为无需单独管理员登录。",
		"内网访问另一台管理台不代表有国密访问需求。",
		"内网访问对端管理页面就必须反代吗？",
		"如果是限定来源的内网国密访问，再评估反代。",
		"内网访问另一台管理台时，请确认是否确有国密需求。",
		"只有确认内网来源限制和国密需求后，才评估反代。",
	} {
		require.Empty(t, check("nsag", remote, text), text)
	}
}
