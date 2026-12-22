package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestSourceNodeRequiresAnObservedRole(t *testing.T) {
	p := catalog.Product{ID: "nsag", Enabled: true}
	observe := func(text string) catalog.Observations {
		site := catalog.Observe([]catalog.Product{p}, text, "first", 100)
		site.Annotate([]catalog.Product{p})
		return site
	}
	const v = "7.0.29.2"
	// The ordering here is intentional. Neither order nor version identifies a device.
	site := observe("NSAG 备机 7.0.29.2，主机 7.0.29.2。")
	require.Len(t, site, 2)
	tools := turnTools{site: site, question: "请只查备机的 console 源码。"}
	require.True(t, tools.nodeAllowed("nsag", v, "nsag-2"))
	require.False(t, tools.nodeAllowed("nsag", v, "nsag-1"))
	require.False(t, tools.nodeAllowed("nsag", "7.0.29.1", "nsag-2"))
	require.False(t, tools.snapshotAllowed(false))
	require.True(t, tools.moduleAllowed(p, "console"))
	require.False(t, tools.moduleAllowed(p, "trp"))
	tools.answers = []string{"只查主机的 console 源码。", "定位 LoginCheck。"}
	require.True(t, tools.nodeAllowed("nsag", v, "nsag-1"))
	require.False(t, tools.nodeAllowed("nsag", v, "nsag-2"))
	tools.answers = append(tools.answers, "只查主机源码，不查主机。")
	require.False(t, tools.nodeAllowed("nsag", v, ""))
	tools.answers = nil
	tools.question = "只查主机的源码。"
	for _, text := range []string{"NSAG 7.0.29.2。", "NSAG 主机目标版本 7.0.29.2。", "NSAG 主机 7.0.29.2，主机 7.0.29.1。"} {
		tools.site = observe(text)
		require.NotEmpty(t, tools.site)
		require.False(t, tools.nodeAllowed("nsag", v, ""), text)
	}
	tools.question = "先别查备机的源码。"
	require.False(t, tools.sourceRequested())

	prev := conversation{SourceNodes: true, Site: site, AskedAt: 100}
	var in modelInput
	m := ingress.Message{CreatedAt: 200, Text: "接着只查主机的 console 源码。"}
	require.True(t, in.continuesNodeSource(m, prev))
	for _, text := range []string{"只查主机源码。", "接着只查主机日志。", "接着只查主机的源码，请转研发。", "接着只查主机源码，另外一个问题。"} {
		other := m
		other.Text = text
		require.False(t, in.continuesNodeSource(other, prev), text)
	}
	m.CreatedAt += 600000
	require.False(t, in.continuesNodeSource(m, prev))
}

func TestExplicitSingleDeviceSourceContinuesConfirmedVersion(t *testing.T) {
	p := catalog.Product{ID: "nsag", Code: "NSAG", Enabled: true}
	site := catalog.Observe([]catalog.Product{p}, "NSAG 7.0.28.4 是正式发布版本吗？我们有台设备已经安装的就是 7.0.28.4。", "first", 100)
	site.Annotate([]catalog.Product{p})
	require.Len(t, site, 1)
	require.Equal(t, "confirmed", site[0].VersionStatus)
	prior := conversation{Site: site, AskedAt: 100, LastComposed: true}
	in := modelInput{Products: []retrieval.ProductInfo{{ID: "nsag"}, {ID: "aisg", Name: "AISG"}}}
	m := ingress.Message{CreatedAt: 200, Text: "能不能从这台设备安装版本的 Console 源码里核实网络诊断入口？请给出准确文件和行号。"}
	require.True(t, in.continuesDeviceSource(m, prior))
	for _, text := range []string{"请查 Console 源码", "这台 AISG 设备的 Console 源码怎么查？", "这台设备 7.0.29.2 的源码", "这台设备源码请转研发", "另一个问题，这台设备的 Console 源码"} {
		other := m
		other.Text = text
		require.False(t, in.continuesDeviceSource(other, prior), text)
	}
	prior.LastComposed = false
	require.False(t, in.continuesDeviceSource(m, prior))
}

func TestSourceRestrictionsIgnoreConfigurationExamples(t *testing.T) {
	tools := turnTools{
		question: "只查 console 仓库，只查 admin 模块源码，查 main 分支。只查 7.0.29.2 的源码。",
		answers:  []string{`配置样例：{"text":"只查 gateway 仓库，只查 VPN 模块的 dev 分支源码快照"}`},
	}
	p := catalog.Product{ID: "nsag"}
	repo, limited := tools.repositoryLimit()
	require.True(t, limited)
	require.Equal(t, "console", repo)
	require.True(t, tools.branchAllowed("refs/heads/main"))
	require.False(t, tools.branchAllowed("refs/heads/dev"))
	require.False(t, tools.snapshotAllowed(false))
	require.True(t, tools.moduleAllowed(p, "admin"))
	require.False(t, tools.moduleAllowed(p, "vpn"))
	require.True(t, tools.releaseAllowed("7.0.29.2"))
	require.False(t, tools.releaseAllowed("7.0.28"))
	tools.answers = append(tools.answers, "只查 NSAG v7.0.28 的 admin 源码。", "定位 LoginCheck。")
	require.False(t, tools.releaseAllowed("7.0.29.2"))
	require.True(t, tools.releaseAllowed("7.0.28"))
}

func TestSourceScopeUsesLastNamedBranch(t *testing.T) {
	base := turnTools{question: "查网关 release/dev 分支的源码", answers: []string{"关键词 LoginCheck"}}
	require.True(t, base.branchAllowed("refs/heads/release/dev"))
	for _, ref := range []string{"", "HEAD", "refs/heads/dev", "refs/tags/release/dev", "refs/heads/release/Dev"} {
		require.False(t, base.branchAllowed(ref), ref)
	}
	base.answers = append(base.answers, "改查分支 main")
	require.False(t, base.branchAllowed("refs/heads/release/dev"))
	require.True(t, base.branchAllowed("refs/heads/main"))
	base.answers = append(base.answers, "不要查 main 分支的源码。")
	require.False(t, base.branchAllowed("refs/heads/main"))
}

func TestSourceScopeRejectsUnverifiedOptionsAndKeepsSiteQuestions(t *testing.T) {
	tools := turnTools{question: "NSAG 查源码定位异常"}
	for _, question := range []string{"请发页面显示的报错原文。", "需要核对哪个仓库的哪个分支？", "请给出现场的错误代码。"} {
		require.False(t, tools.sourceClaim(codex.AnswerItem{Question: question}), question)
	}
	for _, claim := range []string{"已查过分支", "文件位于 x.go:52", "匹配 server.cc 第 3 行", "仓库没有找到匹配", "读取源码后确认正常"} {
		require.True(t, tools.sourceClaim(codex.AnswerItem{Question: "请确认？", Options: []codex.Option{{Label: claim}}}), claim)
	}
}

func TestSourceLookupVerbsRespectRestrictions(t *testing.T) {
	p := catalog.Product{ID: "nsag"}
	for _, verb := range []string{"核对", "核实", "分析", "参考", "比对", "对照"} {
		t.Run(verb, func(t *testing.T) {
			tools := turnTools{question: "只" + verb + " console 源码中的 LoginCheck。"}
			require.True(t, tools.sourceRequested())
			require.True(t, tools.moduleAllowed(p, "console"))
			require.False(t, tools.moduleAllowed(p, "trp"))
			tools.answers = []string{"请不要" + verb + "源码中的 LoginCheck。", "补充，现场报错 ERR_RUN。"}
			require.False(t, tools.sourceRequested())
		})
	}
}

func TestSourceLookupVerbsKeepGatewayDNSDiagnostic(t *testing.T) {
	const text = "请只核对 OneConnect 经 L3VPN 使用网关 DNS 的设置。"
	tools := turnTools{
		question: text, message: text,
		site: catalog.Observations{{ProductID: "nsag", ObjectRef: "gateway", Role: "current", Version: "7.0.29.2"}},
	}
	require.False(t, tools.sourceRequested())
	require.Equal(t, clientDNS, tools.clientGatewayTopic(&modelInput{}).query)
}

func TestSourceRequestUsesLatestExplicitIntent(t *testing.T) {
	for _, tc := range []struct {
		question string
		answers  []string
		want     bool
	}{
		{"请定位 ERR_RUN 的源码位置。", nil, true},
		{`登录失败，怎么查？配置样例：{"note":"请查 SPA 源码快照"}`, nil, false},
		{"只看手册。", []string{`配置示例：<rule>请查源码</rule>`}, false},
		{"请查源码。", []string{`配置样例：{"request":"不要查源码"}`}, true},
		{`配置样例：{"request":"不要查源码"}。请查源码定位 ERR_RUN。`, nil, true},
		{"不要查工单，查询代码位置。", nil, true},
		{"请定位代码 ERR_RUN。", nil, true},
		{"Please check the source code for ERR_RUN.", nil, true},
		{"定位源码里的 ERR_RUN，不要修改源码。", nil, true},
		{"不要改客户端源码，只定位 ERR_RUN。", nil, true},
		{"不要看工单，请帮我查网关源码。", nil, true},
		{"请不要修改源码。", nil, false},
		{"源码不要改，先看使用手册。", nil, false},
		{"使用时出现 ERR_RUN。", nil, false},
		{"现场没有源码快照，dispatchLogin 仍报错。", nil, false},
		{"源码由研发保管，请看手册。", nil, false},
		{"我没有源码，请你帮我查 SPA 源码。", nil, true},
		{"请勿访问源码。", nil, false},
		{"请不要核对源码中的 LoginCheck。", nil, false},
		{"请不要核对备机的 admin 源码。", nil, false},
		{"源码暂时不要参考。", nil, false},
		{"仅核实主机日志。", nil, false},
		{`配置样例：{"note":"请只核对备机的 admin 源码"}`, nil, false},
		{"请核实源码。", []string{`配置样例：{"note":"不要核对源码"}`}, true},
		{"请定位源码。", []string{"只按手册排查。", "补充一下，现场没有源码。"}, false},
		{"请定位源码。", []string{"先不查源码。", "我没有源码，只有这个报错。"}, false},
		{"请定位源码。", []string{"只按手册排查。", "现在查一下源码。"}, true},
		{"请查发布版源码，不查源码快照。", nil, true},
		{"请不要查询源码，先说配置。", nil, false},
		{"先不要看源码。", nil, false},
		{"不要读源码。", nil, false},
		{"不需要查网关源码。", nil, false},
		{"无需查看客户端的源码。", nil, false},
		{"别再去看 NSAG 网关的源代码。", nil, false},
		{"不要查阅 OneConnect 客户端源码，先查手册。", nil, false},
		{"网关源码暂时不要看。", nil, false},
		{"源码先不用查了。", nil, false},
		{"别查 VPN 的源代码。", nil, false},
		{"Do not search the source code.", nil, false},
		{"请定位源码。", []string{"不用查源码。", "报错信息是 ERR_RUN。"}, false},
		{"请定位源码。", []string{"先不要看源码。", "报错信息是 ERR_RUN。"}, false},
		{"请定位源码。", []string{"先不要看源码。", "也不要修改源码。"}, false},
		{"请定位源码。", []string{"也不要修改源码。"}, true},
		{"请定位源码。", []string{"先不要看源码。", "现在查一下网关源码。"}, true},
		{"请定位源码。", []string{"别查代码。"}, false},
		{"暂时不必查源码。", []string{"现在查一下源码。"}, true},
	} {
		tools := turnTools{question: tc.question, answers: tc.answers}
		require.Equal(t, tc.want, tools.sourceRequested(), "%s %v", tc.question, tc.answers)
	}
}
