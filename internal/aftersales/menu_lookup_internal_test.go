package aftersales

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

const lookupQuestion = "我用系统管理员登录后没看到“链路检测”，它在什么位置？"
const lookupRow = "| 3 | `linkTest` | 启用链路检测 | `false` | `sys`「维护 → 链路检测」（`/check/link`） | 共有 |"

func TestEnabledMenuCheckNeedsReportedRoleSwitchAndCurrentEvidence(t *testing.T) {
	const prior = "后台输出里 upgradeVersion 是 7.0.29.2。我确认登录的是 sys，展开“维护”后还是没看到链路检测。"
	const delivered = "请核对“启用链路检测”（linkTest）的实际状态。"
	const feedback = "开关已开启，还是看不到链路检测。"
	const version = "7.0.29.2"
	row := citation{product: "nsag", object: "nsag-1", role: "current", item: retrieval.Evidence{
		Title: "菜单权限矩阵.md", SourceType: "document", ReviewStatus: "approved", Readable: true, ApplicableTo: version, Excerpt: lookupRow}}
	tools := turnTools{service: &Service{}, question: lookupQuestion, message: feedback, evidence: map[string]citation{"x": row},
		site: catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Version: version, VersionStatus: "confirmed"}}}
	check := func(report, last, answer string) string {
		tools.message = answer
		tools.answers = []string{report, answer}
		p := modelInput{Previous: &previousCase{Original: lookupQuestion, Facts: []string{report}}, LastReply: last}
		return tools.enabledMenuCheck(p, []string{"x"})
	}
	require.Contains(t, check(prior, delivered, feedback), "已开启", "the observed value overrides a default of false")
	const fieldFirst = "由 OEM 中的 `linkTest`「启用链路检测」开关控制。请查看「启用链路检测」的当前状态。"
	require.Contains(t, check(prior, fieldFirst, feedback), "菜单权限")
	const nested = "**该入口受“启用链路检测”（`linkTest`）开关控制，默认开启。** 请只读核对开关。"
	require.Contains(t, check(prior, nested, feedback), "菜单权限")
	require.Contains(t, check(prior, nested, "linkTest=true"), "实际显示")
	require.Contains(t, check(prior, nested, "「启用链路检测」开关已经打开了"), "实际显示")
	require.Contains(t, check(prior, nested, "启用链路检测开关已经打开了"), "实际显示")
	require.Contains(t, check(prior, nested, "启用链路检测已开启"), "实际显示")
	for _, answer := range []string{"启用链路检测已开启吗？", "启用链路检测打开", "请启用链路检测", "启用链路检测扩展已开启", "另一台启用链路检测已开启"} {
		_, status := menuSwitchReport(lookupQuestion, nested, answer)
		require.Empty(t, status, answer)
	}
	_, closed := menuSwitchReport(lookupQuestion, nested, "启用链路检测已关闭")
	require.Equal(t, "开关已关闭", closed)
	require.Empty(t, check(prior, nested+"另有启用其他（otherSwitch）", feedback))
	require.Empty(t, check(prior, strings.Replace(nested, "linkTest", "otherSwitch", 1), feedback))
	require.Contains(t, check(prior, fieldFirst, "linkTest=true"), "实际显示")
	for _, last := range []string{"otherSwitch「启用链路检测」", fieldFirst + "启用其他（otherSwitch）", "otherSwitch「启用其他」" + fieldFirst} {
		require.Empty(t, check(prior, last, feedback))
	}
	tools.message = feedback
	tools.answers = []string{prior, feedback}
	p := modelInput{Previous: &previousCase{Original: lookupQuestion, Facts: []string{prior}}, LastReply: fieldFirst}
	for _, draft := range []string{
		"**请再次确认启用链路检测的开关是否已开启。**",
		"**请核对启用链路检测。** 若打开后进入 403 或无权限页，说明被路由守卫拦截。",
	} {
		body, _, _ := tools.composePublished(t.Context(), p, codex.Input{Repair: true}, []codex.AnswerItem{
			{Kind: "guidance", EvidenceIDs: []string{"x"}, Text: draft},
		})
		require.Contains(t, body, "已开启")
		require.Contains(t, body, "菜单权限")
		require.Contains(t, body, "实际显示")
		require.NotContains(t, body, "被路由守卫拦截")
	}
	for _, report := range []string{"", "还是看不到链路检测。", "登录的是 admin，还是看不到链路检测。", "登录的是 sys，还是看不到其他菜单。"} {
		require.Empty(t, check("后台输出里 upgradeVersion 是 7.0.29.2。"+report, delivered, feedback), report)
	}
	for _, last := range []string{"", "请核对启用链路检测。", "启用链路检测（otherSwitch）", "启用链路检测扩展（linkTest）", "请查看状态〔" + delivered + "〕", delivered + "启用其他（otherSwitch）"} {
		require.Empty(t, check(prior, last, feedback), last)
	}
	for _, msg := range []string{
		"开关读取失败", "开关已关闭", "linkTest=false", "otherSwitch=true", "开关已开启，还是看不到其他菜单。", "开关打开了吗？",
		"如果开关已经打开了，还是看不到链路检测。", "另一台设备开关已经打开了。", "开关已经打开了？",
		"“启用链路检测”已关闭了。", "“启用链路检测”已经打开了吗？", "如果“启用链路检测”开关已开启了。",
		"另一台设备“启用链路检测”已打开了。", "“启用链路检测扩展”已打开了。", "“启用其他”已经打开了。",
	} {
		require.Empty(t, check(prior, delivered, msg), msg)
	}
	row.object = "nsag-2"
	tools.evidence["x"] = row
	require.Empty(t, check(prior, delivered, feedback))
}

func TestMenuConfirmationKeepsTheVerifiedFieldInAcceptedGuidance(t *testing.T) {
	const version = "7.0.29.2"
	const report = "后台输出里 upgradeVersion 是 7.0.29.2。我确认登录的是 sys，还是没看到链路检测。"
	p := modelInput{Previous: &previousCase{Original: lookupQuestion}}
	tools := turnTools{service: &Service{}, question: lookupQuestion, message: report, answers: []string{report},
		site: catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Version: version, VersionStatus: "confirmed"}},
		evidence: map[string]citation{"x": {product: "nsag", object: "nsag-1", role: "current", original: true,
			item: retrieval.Evidence{Title: "菜单权限矩阵.md", SourceType: "document", ReviewStatus: "approved", Readable: true, ApplicableTo: version, Excerpt: lookupRow}}}}
	for _, draft := range []string{
		"**标准入口是「维护 → 链路检测」。** 请只读核对“启用链路检测”。",
		"**标准入口是「维护 → 链路检测」。** 请核对“启用链路检测”开关（dms/linkTest）。",
	} {
		item := codex.AnswerItem{Kind: "guidance", Text: draft, EvidenceIDs: []string{"x"}}
		accepted, _ := tools.publishedGuidance(item)
		require.NotEmpty(t, accepted)
		body, _, _ := tools.composePublished(t.Context(), p, codex.Input{}, []codex.AnswerItem{item})
		require.Contains(t, body, "已确认用 sys 登录")
		require.Contains(t, body, "启用链路检测”（linkTest）")
		require.NotContains(t, body, "dms/linkTest")
	}
	// A draft citing only a related child page is insufficient. A unique
	// visibility row actually opened for this object can still be checked.
	matrix := tools.evidence["x"]
	child := matrix
	child.item.Excerpt = "详见「维护 → 链路检测 → 诊断记录」。"
	tools.evidence["child"] = child
	follow := func() string { return tools.menuFollowup(p, []string{"child"}) }
	require.Contains(t, follow(), "启用链路检测")
	for _, change := range []func(*citation){
		func(c *citation) { c.original = false },
		func(c *citation) { c.item.ApplicableTo = "7.0.29.1" },
		func(c *citation) { c.object = "nsag-2" },
	} {
		other := matrix
		change(&other)
		tools.evidence["x"] = other
		require.Empty(t, follow())
	}
	tools.evidence["x"] = matrix
	child.item.Excerpt = "系统管理员不能进入「维护 → 链路检测」。"
	tools.evidence["child"] = child
	require.Empty(t, follow())
	delete(tools.evidence, "child")
	tools.message = report + "另外想知道如何设置超时。"
	require.Empty(t, tools.menuFollowup(p, []string{"x"}))
	tools.message = report
	tools.site[0].VersionStatus = "conflict"
	require.Empty(t, tools.menuFollowup(p, []string{"x"}))
}

func TestMenuDenialAfterAnEnabledSwitchNeedsTheCurrentRoute(t *testing.T) {
	const version = "7.0.29.2"
	const report = "刚才在同一登录会话里打开链路检测，看到了 403。能确定是权限问题吗？我需要回传什么？"
	const last = "你反馈“启用链路检测”（linkTest）已开启。请只读核对「维护 → 链路检测」的菜单权限。"
	const route = "| License / MODE / 角色 403 拦截 | 依次校验，任一不通过即 next({ name: 'no-permission' })（/403）。 |"
	c := citation{product: "nsag", object: "nsag-1", role: "current", original: true, item: retrieval.Evidence{
		Title: "菜单权限矩阵.md", SourceType: "document", ReviewStatus: "approved", Readable: true, ApplicableTo: version, Excerpt: route}}
	p := modelInput{Previous: &previousCase{Original: lookupQuestion, Facts: []string{"开关已开启，还是看不到链路检测。"}}, LastReply: last}
	tools := turnTools{service: &Service{}, question: lookupQuestion, message: report, answers: []string{report},
		site: catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Version: version, VersionStatus: "confirmed"}}}
	check := func(source citation, msg string) string {
		tools.message = msg
		tools.evidence = map[string]citation{"x": source}
		item := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"x"}, Text: "**请进入「维护 → 未核实入口」。** 角色 403 拦截。"}
		body, _, _ := tools.composePublished(t.Context(), p, codex.Input{Repair: true}, []codex.AnswerItem{item})
		return body
	}
	for _, line := range []string{route, "| /403 / /404 | 无权限 / 未找到页面 | 守卫拒绝时跳转 name: 'no-permission'（/403） |"} {
		source := c
		source.item.Excerpt = line
		body := check(source, report)
		first, _, _ := tools.composePublished(t.Context(), p, codex.Input{}, []codex.AnswerItem{
			{Kind: "guidance", EvidenceIDs: []string{"x"}, Text: "**请修改权限。**"},
		})
		require.Equal(t, body, first)
		require.Equal(t, body, tools.menuFollowup(p, []string{"x"}), "a request for evidence needs the same neutral check after a rewrite")
		for _, want := range []string{"不能", "页面跳转", "请求", "脱敏", "时间", "状态码", "菜单权限矩阵.md"} {
			require.Contains(t, body, want)
		}
		require.NotContains(t, body, "未核实入口")
	}
	for _, msg := range []string{"打开其他菜单看到了 403。", "打开链路检测看到了 4030。", "链路检测返回了 500。", "链路检测看到了 403，转研发。",
		"打开链路检测没有看到 403，看到了 500。", "如果打开链路检测看到 403 怎么办？", "另一台网关打开链路检测看到 403。"} {
		require.Empty(t, check(c, msg))
	}
	for _, mutate := range []func(*citation){
		func(x *citation) { x.original = false }, func(x *citation) { x.object = "nsag-2" },
		func(x *citation) { x.item.ApplicableTo = "all" }, func(x *citation) { x.item.Excerpt = "角色 403 拦截待确认。" },
	} {
		source := c
		mutate(&source)
		require.Empty(t, check(source, report))
	}
}

func TestMenuDisplayRetainsMethodWhenDraftOmitsIt(t *testing.T) {
	const method = "右上角展示值可修改，不是版本证据。请核对升级历史，回传成功记录的升级后的版本。"
	granted := func(text string) citation {
		return citation{product: "nsag", role: "current", object: "nsag-1", item: retrieval.Evidence{
			Title: "版本核对.md", SourceType: "document", ReviewStatus: "approved", Readable: true,
			ApplicableTo: "all", Excerpt: text}}
	}
	tools := turnTools{service: &Service{}, question: lookupQuestion, message: "右上角显示的是 7.0。", displayProduct: "nsag",
		evidence: map[string]citation{"other": granted(lookupRow), "method": granted(method)}}
	item := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"other"}, Text: "**请进入「维护 → 未核实入口」。**"}
	check := func() string {
		body, _, _ := tools.composePublished(t.Context(), modelInput{Previous: &previousCase{Original: lookupQuestion}}, codex.Input{Repair: true}, []codex.AnswerItem{item})
		return body
	}
	require.Contains(t, check(), menuBaseCheck)
	tools.evidence["second"] = granted(method)
	require.NotContains(t, check(), menuBaseCheck, "ambiguous method")
	delete(tools.evidence, "second")
	for _, mutate := range []func(*citation){
		func(x *citation) { x.item.ApplicableTo = "7.0.29.2" }, func(x *citation) { x.object = "nsag-2" },
		func(x *citation) { x.item.Readable = false }, func(x *citation) { x.item.ReviewStatus = "pending" },
		func(x *citation) { x.product = "other" }, func(x *citation) { x.role = "previous" },
	} {
		source := granted(method)
		mutate(&source)
		tools.evidence["method"] = source
		require.NotContains(t, check(), menuBaseCheck)
	}
	tools.evidence["method"] = granted(method)
	tools.message = "另一台的右上角显示的是 7.0。"
	require.NotContains(t, check(), menuBaseCheck)
}

func TestMenuDirectRouteDoesNotIdentifyTheCause(t *testing.T) {
	tools := turnTools{question: lookupQuestion, message: "开关已开启，还是看不到链路检测。", evidence: map[string]citation{
		"x": {product: "nsag", role: "current", item: retrieval.Evidence{Excerpt: lookupRow, SourceType: "document", Readable: true, ReviewStatus: "approved", ApplicableTo: "all"}},
	}}
	for _, tc := range []struct{ draft, reason string }{
		{"若打开后进入 403 或无权限页，说明被路由守卫拦截。", "menu_inference"},
		{"若属跳转，是前端路由前置守卫拒绝。", "menu_inference"},
		{"若属跳转，可能是前端路由前置守卫拒绝。", ""},
		{"仅凭跳转无法判断是前端路由前置守卫拒绝。", ""},
		{"若页面能正常打开，说明菜单在渲染层被隐藏。", "menu_inference"},
		{"直接在当前管理台地址后拼接 /check/link。", "menu_route"},
		{"不要在当前管理台地址后拼接 /check/link。", ""},
		{"不要在当前管理台地址后拼接 /check/link。请在页面地址后直接拼接 /check/link。", "menu_route"},
		{"保留当前管理台的协议、主机和端口，将路径和查询参数替换为 /check/link。", ""},
		{"如果显示 403，请先核对是页面跳转还是接口返回。", ""},
		{"仅凭 403 不能说明被路由守卫拦截。", ""},
		{"若页面正常打开，仍需核对菜单权限。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**请核对启用链路检测。** " + tc.draft, EvidenceIDs: []string{"x"}})
		require.Equal(t, tc.reason, reason, tc.draft)
	}
}

func TestMenuLookupRecoversExactRowBeforeCompactionOnce(t *testing.T) {
	all := retrieval.Scope{All: true}
	engine, err := retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{
		KBID: "docs", Scope: all, Items: []retrieval.Item{{
			ID: "row", DocumentID: "matrix", Title: "控制台开关", GitPath: "matrix.md", Content: lookupRow,
			Original: lookupRow, Approved: true, Scope: all, Revision: "1",
		}},
	}}}})
	require.NoError(t, err)
	q := retrieval.Query{ProductID: "nsag", Purpose: "answer", VersionRole: "current", OriginalQuestion: lookupQuestion,
		Query: "系统管理员登录", AllowedKBs: []string{"docs"}}
	overview := retrieval.Evidence{Readable: true, DocumentID: "matrix", Excerpt: "控制台菜单概述"}
	fresh := func() retrieval.Result {
		return retrieval.Result{Status: "ok", Verification: "clear", Evidence: []retrieval.Evidence{overview}}
	}
	tools := turnTools{question: lookupQuestion, message: lookupQuestion, service: &Service{cfg: Config{Knowledge: engine}}}
	result := fresh()
	tools.includeMenuRow(t.Context(), q, &result)
	compactGitHits(&result, unspecified)
	require.Len(t, result.Evidence, 1)
	require.Equal(t, lookupRow, result.Evidence[0].Excerpt)
	require.Empty(t, tools.evidence, "candidate selection must not grant a citation")
	result = fresh()
	tools.includeMenuRow(t.Context(), q, &result)
	require.Equal(t, fresh(), result)
	q.AllowedKBs = []string{}
	other := turnTools{question: lookupQuestion, message: lookupQuestion, service: tools.service}
	other.includeMenuRow(t.Context(), q, &result)
	require.Equal(t, fresh(), result, "the optional lookup must keep the original KB scope")
}

func TestMenuLookupLimitsProductRoleVersionAndMessage(t *testing.T) {
	overview := retrieval.Evidence{Readable: true, DocumentID: "matrix", Excerpt: "控制台菜单概述"}
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"first", true}, {"confirmed", true}, {"conflict", false}, {"display", false}, {"other-feature", false},
		{"role", false}, {"other-product", false}, {"target", false}, {"partial", false},
		{"unreadable", false}, {"unapproved", false}, {"mismatch", false}, {"wrong-label", false},
		{"wrong-role", false}, {"patch-only", false}, {"multiple-devices", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := turnTools{question: lookupQuestion, message: lookupQuestion, service: &Service{}}
			q := retrieval.Query{ProductID: "nsag", Purpose: "answer", VersionRole: "current", Query: "链路检测"}
			row := retrieval.Evidence{Readable: true, DocumentID: "matrix", SourceType: "document", ReviewStatus: "approved", ApplicableTo: "all", Excerpt: lookupRow}
			r := retrieval.Result{Status: "ok", Verification: "clear"}
			switch tc.name {
			case "confirmed":
				tools.message = "后台输出里 upgradeVersion 是 7.0.29.2。我确认登录的是 sys，还是没看到链路检测。"
				q.Version, row.ApplicableTo = "7.0.29.2", "7.0.29.2"
				tools.site = catalog.Observations{{ProductID: "nsag", Version: q.Version, Role: "current", VersionStatus: "confirmed"}}
			case "conflict":
				tools.site = catalog.Observations{{ProductID: "nsag", Role: "current", VersionStatus: "conflict"}}
			case "display":
				tools.message = "右上角显示的是 7.0。"
			case "other-feature":
				tools.message = "我确认登录的是 sys，还是没看到其他工具。"
			case "role":
				tools.question = "安全管理员登录后找不到链路检测"
				tools.message = tools.question
			case "other-product":
				q.ProductID = "other"
			case "target":
				q.VersionRole = "target"
			case "partial":
				r.Status = "partial"
			case "unreadable":
				row.Readable = false
			case "unapproved":
				row.ReviewStatus = "pending"
			case "mismatch":
				row.ApplicableTo = "7.0.29.2"
			case "wrong-label":
				row.Excerpt = strings.Replace(lookupRow, "启用链路检测", "启用诊断", 1)
			case "wrong-role":
				row.Excerpt = strings.Replace(lookupRow, "sys", "admin", 1)
			case "patch-only":
				row.Excerpt = strings.Replace(lookupRow, "共有", "补丁专用", 1)
			case "multiple-devices":
				tools.site = catalog.Observations{{}, {}}
			}
			r.Evidence = []retrieval.Evidence{overview, row}
			tools.includeMenuRow(t.Context(), q, &r)
			compactGitHits(&r, unspecified)
			require.NotEmpty(t, r.Evidence)
			require.Equal(t, tc.want, r.Evidence[0].Excerpt == row.Excerpt)
		})
	}
}
