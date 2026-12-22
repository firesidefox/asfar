package aftersales

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestDeploymentResourceGapRequiresPreflight(t *testing.T) {
	const page = "| TableType 枚举（共 21 类） | 业务含义 |\n|---|---|\n| APP / APP_GROUP / APP_GROUP_BIND / APP_NODE_BIND / APP_USER_AUTO_LOGIN | 资源、资源组、绑定、节点绑定、资源自动登录 |"
	const draft = "**同步以主机为源、备机回拉，备机缺的资源会被主机覆盖，不属于要保留的配置。** 资源、资源组、绑定、节点绑定、资源自动登录均会被覆盖。"
	o := catalog.Observation{ProductID: "nsag", ObjectRef: "nsag-1", Version: "7.0.29.2", VersionStatus: "confirmed"}
	tools := turnTools{service: &Service{}, question: "两台 NSAG 7.0.29.2 还没接线，准备首次组热备，怎么留接口和地址？",
		message: "备机上缺少主机的部分业务资源，怎么核对哪些配置会被同步？", site: catalog.Observations{o}}
	c := citation{original: true, product: "nsag", object: o.ObjectRef, role: "current", item: retrieval.Evidence{
		SourceType: "document", Readable: true, ReviewStatus: "approved", Title: "双机同步说明", Excerpt: page, ApplicableTo: o.Version}}
	tools.evidence = map[string]citation{"row": c}
	var accepted []string
	tools.service.cfg.Observe = func(d Diagnostic) {
		if d.Outcome == "accepted" {
			accepted = append(accepted, d.Stage)
		}
	}
	item := codex.AnswerItem{Kind: "guidance", Text: draft, EvidenceIDs: []string{"row"}}
	_, reason := tools.publishedGuidance(item)
	require.Equal(t, "deployment_stage", reason)
	body, _, _ := tools.composePublished(t.Context(), modelInput{}, codex.Input{Repair: true}, []codex.AnswerItem{item})
	for _, term := range []string{"暂停组建", "资源组", "节点绑定", "同步方向", "分别备份", "回退", "复验", "双机同步说明"} {
		require.Contains(t, body, term)
	}
	require.NotContains(t, body, "会被主机覆盖")
	require.Equal(t, []string{"deployment_check"}, accepted)
	// The same check precedes the rewrite for an invalid initial draft.
	direct, _, _ := tools.composePublished(t.Context(), modelInput{}, codex.Input{}, []codex.AnswerItem{item})
	require.Equal(t, body, direct)
	for _, mutate := range []func(*citation){
		func(v *citation) { v.original = false }, func(v *citation) { v.object = "nsag-2" },
		func(v *citation) { v.item.ApplicableTo = "7.0.28.9" }, func(v *citation) { v.item.ReviewStatus = "draft" },
		func(v *citation) { v.item.Excerpt = strings.ReplaceAll(page, "资源组", "不含资源组") },
		func(v *citation) { v.item.Title = "其他对比表" },
	} {
		changed := c
		mutate(&changed)
		tools.evidence["row"] = changed
		tools.evidence["unselected"] = c
		body, _, _ = tools.composePublished(t.Context(), modelInput{}, codex.Input{Repair: true}, []codex.AnswerItem{item})
		require.Empty(t, body)
	}
}

func TestDeploymentComparisonRespectsJoinStage(t *testing.T) {
	const original = "两台 NSAG 7.0.29.2 还没接线，准备首次组热备，怎么留接口和地址？"
	const missing = "备机上缺少主机的部分业务资源，怎么核对哪些配置会被同步？"
	const guide = "系统配置 → 高可用集群。创建集群后有双机同步和配置对比。数据库表按规则参与同步。"
	for _, tc := range []struct{ actual, text, reason string }{
		{missing, "请先在“系统配置 → 高可用集群”的“双机同步”核对同步范围与对比结果。", "deployment_stage"},
		{missing, "请按资料直接核对主备库实际数据。", "deployment_stage"},
		{missing, "请登录数据库比对两台机器的记录。", "deployment_stage"},
		{missing, "进入双机同步查看主备差异。", "deployment_stage"},
		{missing, "组建前分别对照两端业务资源。组建后再进入双机同步查看主备差异。", ""},
		{missing, "组建后可以查看双机同步。请先到双机同步查看对比结果。", "deployment_stage"},
		{missing, "还未组建，不要进入双机同步页面。先分别核对两端资源。", ""},
		{missing, "请分别核对业务资源和依赖。数据库表是否参与同步按规则确认。", ""},
		{"已经组建完成，两端配置有差异，怎么查？", "进入双机同步查看主备差异。", ""},
		{"两台已经组建，主备配置不一致怎么查？", "进入双机同步查看主备差异。", ""},
	} {
		tools := turnTools{question: original, message: tc.actual, answers: []string{"当前承载业务的设备：主机。", "以备机配置为准。", tc.actual},
			evidence: map[string]citation{"a": {product: "nsag", item: retrieval.Evidence{Excerpt: guide}}}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**先暂停组建，保留现网通路。** " + tc.text, EvidenceIDs: []string{"a"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestDeploymentCheckRequiresOriginalsInOneScope(t *testing.T) {
	const q = "两台 NSAG 7.0.28.9 首次组热备，接线和地址怎么安排？"
	const manual = "指向第四部分“部署介绍”中的“2.热备模式”，包含拓扑和首次组建流程。\n页面连通性、同步和配置比对正常不能替代真实故障切换与业务验收。"
	const entry = "NSAG 高可用创建入口按 Console 版本分界：7.0.28.6–7.0.29.3 为「设备配置 → 高可用集群」（路由 /demo）"
	const prep = "1. 两台设备版本一致。\n2. 心跳链路版本分界：7.0.28.2+ 起（已核 gw-cloud-rms 7.0.28.9/7.0.29.3 源码，存在 nicType 独立心跳线网口配置）支持并建议配置独立心跳网卡/独立链路用于主从同步与心跳通信；7.0.28.1 没有独立心跳线。\n3. 业务网卡处于同网段，VIP 不与真实管理口 IP 冲突。\n4. 对端节点的系统管理员账号可用于创建阶段的节点加入。"
	const role = "| 热备 `HOTSPARE` | 一台承载业务，另一台待命 | VRRP + VIP 漂移 |"
	const address = "| 热备 | 心跳 Redis VIP 和业务 VIP 由 VRRP 接管，不建立自负载 LVS |"
	const nic = "| 管理口 | Web 管理 | 否 | 管理口 IP 必须是真实网卡 IP，不应配置为 VRRP VIP |"
	build := func() *turnTools {
		tools := &turnTools{service: &Service{}, question: q, message: q, site: catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Version: "7.0.28.9", VersionStatus: "confirmed"}}, evidence: map[string]citation{}}
		for id, text := range map[string]string{"m": manual, "a": address, "p": prep, "r": role, "i": nic, "e": entry} {
			tools.evidence[id] = citation{product: "nsag", role: "current", object: "nsag-1", original: true, item: retrieval.Evidence{
				ID: id, SourceRef: "approved/" + id, DocumentID: "d", SourceRevision: "rev-" + id, SourceType: "document", Title: "双机部署指南", Excerpt: text, ApplicableTo: "7.0.28.9", Readable: true, ReviewStatus: "approved",
			}}
		}
		return tools
	}
	tools := build()
	t.Run("reserve addresses before scheduling the build", func(t *testing.T) {
		x := build()
		x.question = "两台 NSAG 7.0.28.9 首次组热备，进场前要预留哪些接口和地址？如何保护原有业务？"
		x.message = x.question
		body, _ := x.deploymentCheck(codex.AnswerItem{EvidenceIDs: []string{"a"}}, "unverified_claim")
		for _, want := range []string{"管理口", "业务口", "心跳口", "同网段", "业务 VIP", "心跳 Redis VIP",
			"同步方向", "备份", "维护窗口", "回退", "接管", loadCheck} {
			require.Contains(t, body, want)
		}
		require.NotContains(t, body, "加入对端节点")
		require.True(t, siteFeedback(x.question, body, "主机还在跑业务，备机未接线。"))
		delete(x.evidence, "i")
		body, _ = x.deploymentCheck(codex.AnswerItem{EvidenceIDs: []string{"a"}}, "unverified_claim")
		require.Empty(t, body)
	})
	t.Run("failed plan asks only for the missing site fact", func(t *testing.T) {
		x := build()
		require.Equal(t, loadCheck, x.failedSiteQuestion(modelInput{}))
		c := x.evidence["r"]
		c.original = false
		x.evidence["r"] = c
		require.Empty(t, x.failedSiteQuestion(modelInput{}))
		require.Empty(t, tools.failedSiteQuestion(modelInput{Previous: &previousCase{Original: q}}))
	})
	t.Run("planning refusal records only the category", func(t *testing.T) {
		for _, tc := range []struct {
			set    func(*turnTools)
			reason string
		}{
			{func(x *turnTools) { x.otherCall = true }, "other_tool"},
			{func(x *turnTools) { x.site[0].VersionStatus = "conflict" }, "site"},
			{func(x *turnTools) { delete(x.evidence, "p") }, "missing_rows"},
			{func(x *turnTools) { delete(x.evidence, "i") }, "missing_interface"},
		} {
			x := build()
			tc.set(x)
			var got []string
			x.service.cfg.Observe = func(d Diagnostic) {
				if d.Stage == "deployment_scope" {
					got = append(got, d.Outcome)
				}
			}
			body, _ := x.deploymentCheck(codex.AnswerItem{EvidenceIDs: []string{"a"}}, "unverified_claim")
			require.Empty(t, body)
			require.Equal(t, []string{tc.reason}, got)
		}
	})
	var accepted []string
	tools.service.cfg.Observe = func(d Diagnostic) {
		if d.Outcome == "accepted" {
			accepted = append(accepted, d.Stage)
		}
	}
	for _, draft := range []string{"**所有版本都支持。** 请删除现有业务。", "**热备配置需确认业务 VIP。**"} {
		body, idx, imageRefs := tools.composePublished(t.Context(), modelInput{}, codex.Input{}, []codex.AnswerItem{{Kind: "guidance", Text: draft, EvidenceIDs: []string{"a"}}})
		require.Empty(t, imageRefs)
		require.Zero(t, idx)
		for _, word := range []string{"7.0.28.9", "一台承载业务", "另一台待命", "业务网卡", "同网段", "心跳 Redis VIP", "业务 VIP", "真实网卡 IP", "独立心跳", "实地址", "同步方向", "回退", "维护窗口", "接管", "业务验收", "「设备配置 → 高可用集群」", "“2.热备模式”", "〔nsag · 双机部署指南〕"} {
			require.Contains(t, body, word)
		}
		require.NotContains(t, body, "删除")
		require.NotContains(t, body, "LVS")
		require.True(t, siteFeedback(q, body, "主机还在跑业务，备机未接线。"))
	}
	require.Equal(t, []string{"deployment_check", "deployment_check"}, accepted)
	for _, question := range []string{
		"NSAG 7.0.28.9 首次组热备，只有两张网卡，心跳接口必须独立吗？",
		"主机在跑业务，以主机配置为准，首次组热备，怎么接线和留地址？",
		"NSAG 主机 7.0.28.9，备机版本待确认，首次组热备，怎么接线和留地址？",
		"两台 NSAG 7.0.28.9 首次组热备，怎么接线，需要外部交换机吗？",
		"上次首次组热备后，现有接口连不上，怎么接线？",
	} {
		x := build()
		x.question, x.message = question, question
		const focused = "**建议配置独立心跳网卡。**"
		body, _, imageRefs := x.composePublished(t.Context(), modelInput{}, codex.Input{}, []codex.AnswerItem{{Kind: "guidance", Text: focused, EvidenceIDs: []string{"p"}}})
		require.Equal(t, []string{"p"}, imageRefs)
		require.Equal(t, focused+"〔nsag · 双机部署指南〕", body, question)
	}
	for name, change := range map[string]func(*citation){
		"summary":              func(c *citation) { c.original = false },
		"retired":              func(c *citation) { c.item.ReviewStatus = "pending" },
		"other document":       func(c *citation) { c.item.DocumentID = "other" },
		"other knowledge base": func(c *citation) { c.item.SourceRef = "other/p" },
		"unverified build":     func(c *citation) { c.item.Excerpt = strings.ReplaceAll(prep, "7.0.28.9", "7.0.28.8") },
		"reversed condition":   func(c *citation) { c.item.Excerpt = strings.Replace(prep, "业务网卡", "无需业务网卡", 1) },
		"lower bound":          func(c *citation) { c.item.Excerpt = strings.Replace(prep, "7.0.28.2+", "7.0.28.10+", 1) },
		"scope":                func(c *citation) { c.item.ApplicableTo = "all" },
		"object":               func(c *citation) { c.object = "nsag-2" },
		"target":               func(c *citation) { c.role = "target" },
		"foreign":              func(c *citation) { c.product = "gateway" },
	} {
		x := build()
		c := x.evidence["p"]
		change(&c)
		x.evidence["p"] = c
		body, _ := x.deploymentCheck(codex.AnswerItem{EvidenceIDs: []string{"a"}}, "unverified_claim")
		require.Empty(t, body, name)
	}
	for name, change := range map[string]func(*turnTools){
		"no role":          func(x *turnTools) { delete(x.evidence, "r") },
		"build":            func(x *turnTools) { x.site[0].Build = "custom" },
		"branch":           func(x *turnTools) { x.site[0].Branch = "preview" },
		"withdrawn manual": func(x *turnTools) { c := x.evidence["m"]; c.item.Excerpt = "不要" + manual; x.evidence["m"] = c },
		"other management role": func(x *turnTools) {
			c := x.evidence["i"]
			c.item.Excerpt = "| 管理口 | 允许配置业务 VIP |"
			x.evidence["z"] = c
		},
		"conflict": func(x *turnTools) { x.site[0].VersionStatus = "conflict" },
		"another role": func(x *turnTools) {
			c := x.evidence["r"]
			c.item.Excerpt = "| 热备 `HOTSPARE` | 两台承载业务 | VRRP |"
			x.evidence["z"] = c
		},
		"page out of range": func(x *turnTools) {
			c := x.evidence["e"]
			c.item.Excerpt = strings.ReplaceAll(entry, "7.0.28.6", "7.0.28.10")
			x.evidence["e"] = c
		},
		"unknown version": func(x *turnTools) { x.site = nil },
		"followup":        func(x *turnTools) { x.message = "备机没有业务" },
		"negated":         func(x *turnTools) { x.question = "不做热备，尚未接线"; x.message = x.question },
		"incident":        func(x *turnTools) { x.question = "之前首次组热备后接口故障"; x.message = x.question },
		"mixed modes": func(x *turnTools) {
			x.question = "首次组热备或自负载，要预留哪些接口？"
			x.message = x.question
		},
	} {
		x := build()
		change(x)
		body, _ := x.deploymentCheck(codex.AnswerItem{EvidenceIDs: []string{"a"}}, "unverified_claim")
		require.Empty(t, body, name)
	}
}
