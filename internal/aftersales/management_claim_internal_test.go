package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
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

func TestManagementPriorityStaysWithRemoteTarget(t *testing.T) {
	const choice = "外地临时维护本机管理台，优先用什么接入方式？和内网访问另一台管理台有何区别？"
	const misplaced = "本机管理台走受控管理通道。\n2. 内网里另一台的管理台：先确认访问条件，再评估是否用 L3VPN 承载。"
	for _, tc := range []struct{ question, answer, reason string }{
		{choice, misplaced, "route_target"},
		{choice, "本机需走受控通道。对端管理台优先评估 L3VPN。", "route_target"},
		{choice, "本机优先评估 L3VPN。另一台另核来源和认证。", ""},
		{choice, "内网访问另一台管理台不优先评估 L3VPN。远程运维本机时应优先评估 L3VPN。", ""},
		{"外地临时维护另一台管理台，优先用什么接入方式？和内网访问本机管理台有何区别？", misplaced, ""},
		{choice, "内网访问另一台的管理台需要核实来源。本机远程运维优先评估 L3VPN。", ""},
		{choice, "两台管理台要区分。远程维护优先评估 L3VPN，内网按需评估反代。", ""},
		{"内网访问另一台管理台时，应该优先用什么接入方式？", misplaced, ""},
		{"外地临时维护本机管理台。远程维护白名单开关在哪个菜单？", misplaced, ""},
	} {
		require.Equal(t, tc.reason, managementRejection(tc.question, tc.answer), tc.answer)
	}
}

func TestManagementAccessDoesNotPromoteExamplesToSiteFacts(t *testing.T) {
	const remote = "外地临时维护本机管理台，用 UKey 登录，还没发布业务资源，应该如何选择接入方式？"
	for _, tc := range []struct{ inputs, text, reason string }{
		{remote, "在受控管理通道内访问这台 NSAG 的 60443 管理页。", "unconfirmed_port"},
		{remote, "请访问本机的 HTTPS 55443 管理入口。", "unconfirmed_port"},
		{remote, "管理端口以目标实际监听为准，常见值为 60443。", ""},
		{remote, "例如访问本机的 HTTPS 55443 管理入口，实际端口请核实。", ""},
		{remote + "现场管理端口是 60443。", "访问这台 NSAG 的 60443 管理页。", ""},
		{remote + "现场管理端口是 16044。", "访问这台 NSAG 的 6044 管理页。", "unconfirmed_port"},
		{remote, "请确认这台 NSAG 的 60443 管理页能否访问？", ""},
		{remote, "请同时实测业务访问。", "unpublished_resource"},
		{remote, "未发布资源时不需要实测业务访问。", ""},
		{remote, "若后续发布资源，再实测业务访问。", ""},
		{"外地临时维护本机管理台，已有业务资源。", "请同时实测业务访问。", ""},
		{remote, "内网受控范围内确有国密访问需求时才评估反代。", "intranet_inference"},
		{remote, "只有限定来源的内网国密访问场景，才评估反向代理入口。", "intranet_inference"},
		{remote, "只有在限定来源的内网国密访问场景下，才评估新增一个反向代理入口。", "intranet_inference"},
		{remote, "只有确认是限定来源的内网国密访问后，再评估新增一个反向代理入口。", "intranet_inference"},
		{remote, "限定来源的内网国密访问场景下，可以评估新增反向代理入口。", ""},
		{remote, "只有确认实际来源后，才评估反代。国密仅为一种场景。", ""},
		{remote, "只有限定来源的内网访问才再评估反代。", "intranet_inference"},
		{remote, "只有访问来源受限的内网场景，才再评估反向代理。", "intranet_inference"},
		{remote, "不能说只有内网访问才可评估反代。", ""},
		{remote, "限定来源的内网访问可以按需评估反代。", ""},
		{remote, "只有内网访问才能评估反代吗？", ""},
		{remote, "仅当属于限定来源的内网访问、确有需求时，才评估反代。", ""},
		{remote, "若有国密访问需求，再评估反代。", ""},
		{remote, "UKey 证书登录优先评估 TCP 反代。", "authentication_inference"},
		{remote + "打开页面前就要选证书。", "打开页面前就选证书，说明这次选择发生在 TLS 握手阶段。", "authentication_inference"},
		{remote + "打开页面前就要选证书。", "打开页面前就弹出选择证书提示，说明这张客户端证书是管理入口在 TLS 握手阶段要求的。", "authentication_inference"},
		{remote + "打开页面前就要选证书。", "请核实管理入口是否在 TLS 握手时请求客户端证书。", ""},
		{remote, "选证书不代表本次一定进行了双向 TLS。", ""},
		{remote, "若握手时需保留客户端认证，再评估 TCP 反代。", ""},
		{remote + "打开页面前就要选证书。", "请在「资源发布 → TCP 反向代理」新建并启用资源。", "unrequested_proxy"},
		{remote + "打开页面前就要选证书。", "已确认：这台管理台在打开登录页之前，也就是 TLS 握手阶段，就要求浏览器提交客户端证书。", "authentication_inference"},
		{remote + "打开页面前就要选证书。", "打开页面前就弹出证书选择，只说明选证书发生在 TLS 握手阶段。", "authentication_inference"},
		{remote + "打开页面前就要选证书。", "请核实原管理地址是否在 TLS 握手时请求客户端证书。", ""},
		{remote + "打开页面前就要选证书。", "若已确认原入口在 TLS 握手阶段要求提交客户端证书，请保留原认证。", ""},
		{remote + "打开页面前就要选证书。", "UKey 证书登录优先评估 TCP 反代。", "authentication_inference"},
		{remote + "TLS 握手时就要选择证书。", "已确认登录时在 TLS 握手阶段选择证书。", ""},
		{remote + "已确定要配 TCP 反代，配置步骤是什么？", "请在「资源发布 → TCP 反向代理」新建并启用资源。", ""},
		{remote + "打开页面前就要选证书。", "不要在「资源发布 → TCP 反向代理」新建并启用资源。", ""},
		{remote + "TLS 握手时就要选择证书。", "UKey 证书登录优先评估 TCP 反代。", ""},
		{remote + "打开页面前就要选证书吗？登录页才用 UKey。", "UKey 证书登录优先评估 TCP 反代。", "authentication_inference"},
		{remote + "打开页面前就要选证书。更正，登录页才用 UKey。", "UKey 证书登录优先评估 TCP 反代。", "authentication_inference"},
		{"内网访问另一台管理台，需国密浏览器，UKey 证书登录。", "UKey 证书登录优先评估 TCP 反代。", ""},
		{"配置业务代理的资源端口。", "访问本机的 60443 管理页。", ""},
	} {
		require.Equal(t, tc.reason, managementRejection(tc.inputs, tc.text), tc.text)
	}
}
