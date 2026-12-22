package aftersales

import (
	"fmt"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

const accessRemote = "NSAG 管理页面反代。外地实施临时维护本机管理台，用 UKey 登录。"

func TestManagementInstallationReplyRequiresCurrentDeliveredField(t *testing.T) {
	for _, name := range []string{"asked", "purpose", "options", "other-slot", "stale", "unverified-quote", "different-device", "previous", "conflict", "another", "image"} {
		t.Run(name, func(t *testing.T) {
			old := catalog.Observation{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Source: "first", At: 10}
			prev := conversation{Original: accessRemote, Site: catalog.Observations{old}, AskedAt: 12, Question: &codex.AnswerItem{Kind: "clarify", Field: "version", Question: accessVersionAsk}}
			m := ingress.Message{Text: "这台 NSAG 当前安装的完整版本号是 7.0.29.2。", CreatedAt: 13}
			o := old
			o.At, o.Source = 13, "reply"
			switch name {
			case "purpose":
				prev.Question.Field = "purpose"
			case "options":
				prev.Question.Options = []codex.Option{{Label: "另一个版本"}}
			case "other-slot":
				prev.PendingVersion = &catalog.Selection{ProductID: "nsag", Role: "target"}
			case "stale":
				m.CreatedAt = 700000
				o.At = m.CreatedAt
			case "unverified-quote":
				m.Quoted = true
			case "different-device":
				o.ObjectRef = "nsag-2"
			case "previous":
				o.Role = "previous"
			case "conflict":
				o.VersionStatus = "conflict"
			case "another":
				m.Text = "另一台 NSAG 当前安装的完整版本号是 7.0.29.2。"
			case "image":
				m.Images = []ingress.Image{{Number: 1}}
			}
			p := modelInput{MessageRef: "reply", Products: []retrieval.ProductInfo{{ID: "nsag"}}, Site: catalog.Observations{o}}
			require.Equal(t, name == "asked", p.bindInstalledAccessVersion(m, prev))
			if name == "asked" {
				require.Equal(t, "7.0.29.2", p.Site[0].Version)
			} else {
				require.Equal(t, o, p.Site[0])
			}
		})
	}
}

func TestManagementProcedureFollowsScopedAnchorOnly(t *testing.T) {
	const version = "7.0.29.2"
	const index = "管理端页面 | [管理入口](vpn.md#管理页面作为-l3vpn-资源) | 区分远程运维与受控内网国密访问"
	const route = "登录 OneConnect、建立 L3VPN 后使用原管理地址。"
	const verify = "验证管理员登录。验证未通过且既有业务未受影响时，按原值恢复本次新增资源或授权。"
	all := retrieval.Scope{All: true}
	for _, name := range []string{"linked", "restricted", "unreviewed", "foreign", "wrong-heading", "unrelated-section", "tampered", "stale", "no-acceptance"} {
		t.Run(name, func(t *testing.T) {
			heading := "## 管理页面作为 L3VPN 资源\n"
			beforeVerify := "保留原管理通道。\n"
			if name == "wrong-heading" {
				heading = "## 另一种管理方式\n"
			}
			if name == "unrelated-section" {
				beforeVerify = "## 业务资源\n"
			}
			items := []retrieval.Item{{ID: "i", DocumentID: "index", GitPath: "index.md", GitPart: 1, Scope: all, Title: "导航", Content: index, Original: index, Approved: true, Revision: "1"}}
			for i, text := range []string{heading, route + "\n", beforeVerify, verify} {
				item := retrieval.Item{ID: fmt.Sprint(i), DocumentID: "vpn", Title: "运维", GitPath: "vpn.md", GitPart: i + 1, Content: "摘要", Original: text, Approved: true, Revision: "1", Scope: retrieval.Scope{Include: []string{version}}}
				if name == "unreviewed" && text == verify {
					item.Approved = false
				}
				if name == "foreign" {
					item.Scope.Include = []string{"7.0.21.27"}
				}
				items = append(items, item)
			}
			engine, err := retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: items}}}})
			require.NoError(t, err)
			q := retrieval.Query{ProductID: "nsag", VersionRole: "current", ObjectRef: "nsag-1", Version: version, Purpose: "answer", Query: "管理端页面"}
			page, err := engine.ReadGitDocument(t.Context(), q, "index", 1)
			require.NoError(t, err)
			hit := page.Passages[0]
			if name == "tampered" {
				hit.ID = "not-issued"
			}
			if name == "restricted" {
				q.AllowedKBs = []string{}
			}
			o := catalog.Observation{ProductID: q.ProductID, Role: q.VersionRole, ObjectRef: q.ObjectRef, Version: version, VersionStatus: "confirmed"}
			if name == "stale" {
				o.VersionStatus = "conflict"
			}
			question := accessRemote + "开通后如何验收？"
			if name == "no-acceptance" {
				question = accessRemote
			}
			tools := turnTools{service: &Service{cfg: Config{Knowledge: engine}}, site: catalog.Observations{o}, question: question}
			r := retrieval.Result{Status: "ok", Verification: "clear", Evidence: []retrieval.Evidence{hit}}
			tools.service.cfg.Observe = func(d Diagnostic) {
				if d.Stage == "management_procedure" || d.Stage == "management_direction" || d.Stage == "management_authentication" {
					require.Equal(t, "host", d.Origin, "%s/%s", d.Stage, d.Outcome)
				}
			}
			steps := tools.includeManagementRoute(t.Context(), q, &r)
			if name != "linked" {
				require.Empty(t, steps)
				return
			}
			require.Len(t, steps, 2)
			require.Equal(t, route+"\n", steps[0].Excerpt)
			require.Equal(t, verify, steps[1].Excerpt)
			require.Empty(t, tools.includeManagementRoute(t.Context(), q, &r))
		})
	}
}

func TestManagementRecoveryKeepsRelevantOpenedHit(t *testing.T) {
	tools := turnTools{question: accessRemote, message: "UKey 登录", evidence: map[string]citation{}}
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "opened", "unrelated"} {
		text := accessRemote
		if id == "opened" {
			text = "要求浏览器提交 UKey 证书"
		}
		if id == "unrelated" {
			text = "主备链路地址"
		}
		tools.evidence[id] = citation{product: "nsag", role: "current", openedHit: len(id) > 1, item: retrieval.Evidence{
			Title: id, SourceType: "document", Readable: true, ReviewStatus: "approved", ApplicableTo: "all", Excerpt: text}}
	}
	ids := tools.recoveryCitations()
	require.Len(t, ids, maxRepairPassages)
	require.Contains(t, ids, "opened")
	require.NotContains(t, ids, "unrelated")
}

func TestManagementRoutePreservesScope(t *testing.T) {
	const route = "管理页面作为资源。远程运维优先受控管理通道，限定来源的内网访问再评估反代。"
	all := retrieval.Scope{All: true}
	engine, err := retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{
		KBID: "docs", Scope: all, Items: []retrieval.Item{{ID: "one", DocumentID: "manual", GitPath: "manual.md", Revision: "1", Title: "运维", Content: route, Original: route, Scope: all, Approved: true}},
	}}}})
	require.NoError(t, err)
	q := retrieval.Query{ProductID: "nsag", Purpose: "answer", VersionRole: "current", OriginalQuestion: accessRemote, Query: accessRemote, AllowedKBs: []string{"docs"}}
	fresh := func() retrieval.Result { return retrieval.Result{Status: "empty", Verification: "clear"} }
	for _, name := range []string{"empty", "preserve", "other", "target", "restricted", "none", "unverified", "conflict", "unrelated", "wrongpurpose"} {
		t.Run(name, func(t *testing.T) {
			tools := turnTools{question: accessRemote, service: &Service{cfg: Config{Knowledge: engine}}}
			query, r := q, fresh()
			switch name {
			case "preserve":
				r.Status = "ok"
				r.Evidence = []retrieval.Evidence{{DocumentID: "auth", Excerpt: "签名"}}
			case "other":
				query.ProductID = "other"
			case "target":
				query.VersionRole = "target"
			case "restricted":
				query.AllowedKBs = []string{}
			case "none":
				r.NoEligibleSources = true
			case "unverified":
				r.Verification = "pending"
			case "conflict":
				tools.site = catalog.Observations{{ProductID: "nsag", VersionStatus: "conflict"}}
			case "unrelated":
				tools.question = "其他页面无法打开"
			case "wrongpurpose":
				query.Purpose = "identify"
			}
			before := r
			tools.includeManagementRoute(t.Context(), query, &r)
			if name != "empty" && name != "preserve" {
				require.Equal(t, before, r)
				return
			}
			require.Equal(t, "ok", r.Status)
			require.Len(t, r.Evidence, len(before.Evidence)+1)
			require.Equal(t, route, r.Evidence[0].Excerpt)
			if name == "preserve" {
				require.Equal(t, before.Evidence, r.Evidence[1:])
			}
			require.Empty(t, tools.evidence)
			r = fresh()
			tools.includeManagementRoute(t.Context(), query, &r)
			require.Equal(t, fresh(), r)
		})
	}
}

func TestManagementRoutePrioritizesConfirmedRemoteMaintenance(t *testing.T) {
	const version = "7.0.29.2"
	general := retrieval.Evidence{DocumentID: "general", SourceType: "document", Readable: true, ReviewStatus: "approved",
		ApplicableTo: version, Excerpt: "远程运维优先受控管理通道，限定来源的内网访问再评估反代。"}
	specific := general
	specific.DocumentID, specific.Excerpt = "vpn", "登录 OneConnect、建立 L3VPN 后使用原管理地址。"
	q := retrieval.Query{ProductID: "nsag", ObjectRef: "nsag-1", Version: version, VersionRole: "current", Purpose: "answer", Query: "管理页面"}
	for _, tc := range []struct {
		name, question, feedback, want string
	}{
		{"remote", accessRemote, "", "vpn"},
		{"followup", "NSAG 管理端页面能否反代？", "外地临时维护本机管理台，用 UKey 登录。", "vpn"},
		{"intranet", "只在内网访问另一台管理台，想用反代解决证书问题。", "", "general"},
		{"unconfirmed-purpose", "NSAG 管理页面是否可以反代？", "", "general"},
		{"negated", "管理页面反代。不是远程运维，只在内网使用。", "", "general"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := turnTools{service: &Service{}, question: tc.question, answers: []string{tc.feedback},
				site: catalog.Observations{{ProductID: q.ProductID, ObjectRef: q.ObjectRef, Role: q.VersionRole, Version: q.Version, VersionStatus: "confirmed"}}}
			r := retrieval.Result{Status: "ok", Verification: "clear", Evidence: []retrieval.Evidence{general, specific}}
			tools.includeManagementRoute(t.Context(), q, &r)
			compactGitHits(&r, unspecified)
			require.Len(t, r.Evidence, 2)
			require.Equal(t, tc.want, r.Evidence[0].DocumentID)
			require.Contains(t, r.Evidence, general)
		})
	}
}

func TestManagementRouteSupplementsGeneralHitInCurrentScope(t *testing.T) {
	const version = "7.0.29.2"
	const detail = "远程运维访问管理页面，登录 OneConnect、建立 L3VPN 后使用原管理地址。"
	const summary = "远程运维优先受控管理通道，限定来源的内网访问再评估反代。"
	for _, name := range []string{"confirmed", "unknown", "unapproved", "excluded", "other-object", "restricted", "unconfirmed", "intranet"} {
		t.Run(name, func(t *testing.T) {
			entry := retrieval.Item{ID: "route", DocumentID: "vpn", Title: "远程运维", Content: detail, Original: detail,
				GitPath: "vpn.md", Revision: "1", Scope: retrieval.Scope{Include: []string{version}}, Approved: name != "unapproved"}
			engine, err := retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{
				KBID: "docs", Scope: retrieval.Scope{All: true}, Items: []retrieval.Item{entry},
			}}}})
			require.NoError(t, err)
			o := catalog.Observation{ProductID: "nsag", ObjectRef: "nsag-1", Version: version, Role: "current", VersionStatus: "confirmed"}
			q := retrieval.Query{ProductID: o.ProductID, VersionRole: o.Role, ObjectRef: o.ObjectRef, Version: o.Version,
				Purpose: "answer", Query: "管理页面", AllowedKBs: []string{"docs"}}
			question := accessRemote
			scope, want := version, "general"
			switch name {
			case "confirmed":
				want = "vpn"
			case "unknown":
				o.Version, q.Version, scope, o.VersionStatus = "", "", "all", ""
			case "excluded":
				o.Version, q.Version, scope = "7.0.29.3", "7.0.29.3", "7.0.29.3"
			case "other-object":
				q.ObjectRef, want = "nsag-2", "prior"
			case "restricted":
				q.AllowedKBs = []string{"public"}
			case "unconfirmed":
				o.VersionStatus, want = "pending", "prior"
			case "intranet":
				question = "内网访问本机管理台，需要反代吗？"
			}
			tools := turnTools{service: &Service{cfg: Config{Knowledge: engine}}, question: question, site: catalog.Observations{o}}
			general := retrieval.Evidence{DocumentID: "general", Readable: true, SourceType: "document", ReviewStatus: "approved", ApplicableTo: scope, Excerpt: summary}
			r := retrieval.Result{Status: "ok", Verification: "clear", Evidence: []retrieval.Evidence{{DocumentID: "prior"}, general}}
			tools.includeManagementRoute(t.Context(), q, &r)
			compactGitHits(&r, unspecified)
			require.Equal(t, want, r.Evidence[0].DocumentID)
			require.Contains(t, r.Evidence, general)
			if want == "vpn" {
				require.Equal(t, detail, r.Evidence[0].Excerpt)
				require.Len(t, r.Evidence, 3)
			} else {
				require.Len(t, r.Evidence, 2)
			}
		})
	}
}

func TestManagementStageFactsAndRequestedVersion(t *testing.T) {
	one := catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Source: "first"}}
	p := modelInput{Site: one, MessageRef: "follow"}
	const base = "NSAG 管理台反代，异地临时维护本机管理台。"
	require.Equal(t, accessLoginCheck, p.accessRequest(base))
	require.Equal(t, accessScopeCheck, p.accessRequest("NSAG 管理台反代。用口令。"))
	require.Equal(t, accessVersionCheck, p.accessRequest("从内网访问另一台 NSAG 的管理台，管理员用口令。反代前要查什么？"))
	require.Equal(t, accessVersionCheck, p.accessRequest("内网对端nsag管理台反代，管理员用口令。"))
	require.Equal(t, accessScopeCheck, p.accessRequest("从内网访问另一台服务器。NSAG 管理台反代，用口令。"))
	require.Equal(t, accessVersionCheck, p.accessRequest(base+"用口令。"))
	require.Equal(t, accessVersionCheck, p.accessRequest(base+"不用 UKey；口令。"))
	require.Equal(t, accessLoginCheck, p.accessRequest(base+"不用口令。"))
	require.Equal(t, keyCheck, p.accessRequest(accessRemote))
	for _, stage := range []string{"登录页才用 UKey。", "TLS 握手时就要选择证书。", "打开页面前就弹出证书选择框。", "是登录页签名时才用 UKey。"} {
		require.True(t, keyStage.MatchString(stage), stage)
		require.Equal(t, accessVersionCheck, p.accessRequest(accessRemote+"\n"+stage))
	}
	for _, bad := range []string{"登录页才用 UKey 吗？", "握手时没有选证书。", "登录页签名失败。", "内网访问另一台管理台失败。", "外地访问本机管理台改密码怎么操作？"} {
		require.False(t, siteChecks[keyCheck](bad))
		require.False(t, siteChecks[accessCheck](bad))
	}
	clarify := codex.AnswerItem{Kind: "clarify", Field: "purpose", Question: "UKey 是打开页面前就要选证书，还是到了登录页才用 UKey 签名？"}
	_, reason := p.checkedClarification(clarify, accessRemote)
	require.Empty(t, reason)
	_, reason = p.checkedClarification(clarify, accessRemote+"\n登录页才用 UKey。")
	require.Equal(t, "already_given", reason)
	clarify.Question = "请打开页面，点击证书。" + clarify.Question
	_, reason = p.checkedClarification(clarify, accessRemote)
	require.Equal(t, "instruction", reason)
	prev := conversation{Original: accessRemote, Site: one, ProbeRequest: accessVersionCheck, AskedAt: 100}
	p.Site = nil
	for _, bad := range []string{"7.0", "7.0.29.x", "目标版本 7.0.29.2", "7.0.29.2 和 7.0.21.27", "请转研发"} {
		require.Nil(t, p.continueGuidance(ingress.Message{Text: bad, CreatedAt: 101}, prev))
	}
	require.Nil(t, p.continueGuidance(ingress.Message{Text: "7.0.29.2", CreatedAt: 700000}, prev))
	require.NotNil(t, p.continueGuidance(ingress.Message{Text: "7.0.29.2", CreatedAt: 101}, prev))
	p.Site = catalog.Observations{{ProductID: "nsag", Role: "current", ObjectRef: "nsag-1", Source: "follow", Version: "7.0.29.2"}}
	p.Products = []retrieval.ProductInfo{{ID: "nsag"}}
	p.Site[0].At = 101
	require.NotNil(t, p.continueGuidance(ingress.Message{Text: "NSAG 7.0.29.2", CreatedAt: 101}, prev))
	p.Site[0].Role = "target"
	require.Nil(t, p.continueGuidance(ingress.Message{Text: "NSAG 目标 7.0.29.2", CreatedAt: 101}, prev))
	p.Site[0].Role = "current"
	require.Empty(t, p.accessRequest(accessRemote+"\n登录页才用 UKey。"))
}

func TestManagementScopeBeforeVersion(t *testing.T) {
	const original = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const scope = "外地临时维护本机管理台，用 UKey 登录。"
	const route = "远程运维优先受控管理通道，限定来源的内网国密访问再评估反代，见管理页面作为 L3VPN 资源。"
	item := codex.AnswerItem{Kind: "clarify", Field: "version", Question: "请补充这台 NSAG 当前安装的完整版本号，以便确认「远程维护」白名单的准确菜单路径。"}
	for _, test := range []struct {
		reply string
		want  string
	}{
		{"", "登录页出现前"},
		{"打开页面前就要选证书。", "握手"},
		{"登录页才用 UKey。", "登录页"},
	} {
		var events []Diagnostic
		service := &Service{cfg: Config{Observe: func(d Diagnostic) { events = append(events, d) }}}
		tools := turnTools{service: service, question: original, message: scope, answers: []string{scope},
			site:     catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Source: "first"}},
			evidence: map[string]citation{}}
		if test.reply != "" {
			tools.message = test.reply
			tools.answers = append(tools.answers, test.reply)
		}
		c := citation{original: true, product: "nsag", role: "current", object: "nsag-1", item: retrieval.Evidence{Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: "all", Excerpt: route, DocumentID: "index"}}
		tools.evidence["route"] = c
		answer, ok := tools.accessBeforeVersion(modelInput{}, []codex.AnswerItem{item})
		require.True(t, ok)
		require.Equal(t, "guidance", answer.Kind)
		require.Equal(t, []string{"route"}, answer.EvidenceIDs)
		body, reason := tools.publishedGuidance(answer)
		require.Empty(t, reason)
		for _, want := range []string{"本机", "L3VPN", "独立管理通道", "管理员登录", "收回临时权限", test.want} {
			require.Contains(t, body, want)
		}
		require.NotContains(t, body, "白名单")
		if test.reply == "" {
			require.True(t, accessFeedback(original, body, "打开页面前就要选证书。"))
		} else {
			require.NotContains(t, body, "还是")
		}
		for _, question := range []string{"另一台网关的版本？", "OneConnect 客户端版本？"} {
			other := item
			other.Question = question
			_, ok = tools.accessBeforeVersion(modelInput{}, []codex.AnswerItem{other})
			require.False(t, ok)
		}
		c.original = false
		tools.evidence["route"] = c
		answer, _ = tools.accessBeforeVersion(modelInput{}, []codex.AnswerItem{item})
		require.NotEqual(t, "guidance", answer.Kind)
		require.Len(t, events, 4)
		for i, reason := range []string{"selected", "different_subject", "different_subject", "no_eligible_direction"} {
			require.Equal(t, Diagnostic{Stage: "access_planning", Outcome: reason, Turn: events[0].Turn}, events[i])
		}
	}
}

func TestManagementFinalRepairKeepsOnlyCitedDirection(t *testing.T) {
	const input = "NSAG 管理页面反代。外地临时维护本机管理台，用 UKey 登录，优先用什么接入方式？与内网访问另一台管理台有何区别？"
	const direction = "远程运维优先受控管理通道，限定来源的内网国密访问再评估反代，见管理页面作为 L3VPN 资源。"
	for _, test := range []string{"retained", "not-cited", "search-only", "other-device", "not-current", "unchecked", "escalation", "ask-to-configure", "menu", "versioned", "empty-selection"} {
		t.Run(test, func(t *testing.T) {
			var events []Diagnostic
			s := &Service{cfg: Config{Observe: func(d Diagnostic) { events = append(events, d) }}}
			tools := turnTools{service: s, question: input, message: input, site: catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Source: "first"}}}
			c := citation{original: true, product: "nsag", role: "current", object: "nsag-1", item: retrieval.Evidence{Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: "all", Excerpt: direction, DocumentID: "index", Title: "接入原则"}}
			other := c
			other.item.Title, other.item.Excerpt = "其他资料", "远程维护白名单。"
			r := codex.AnswerItem{Kind: "guidance", Text: "**远程运维优先受控管理通道。** 管理员可以直接登录。", EvidenceIDs: []string{"route", "other"}}
			switch test {
			case "not-cited":
				r.EvidenceIDs = []string{"other"}
			case "search-only":
				c.original = false
			case "other-device":
				c.object = "nsag-2"
			case "not-current":
				c.role = "previous"
			case "unchecked":
				c.item.ReviewStatus = "draft"
			case "escalation":
				tools.message = "转研"
			case "ask-to-configure":
				tools.question += "已确定使用 TCP 反代。"
			case "menu":
				tools.question = "外地临时维护本机管理台，白名单开关在哪里？"
			case "versioned":
				tools.site[0].Version = "7.0.29.2"
			case "empty-selection":
				r.EvidenceIDs = nil
			}
			tools.evidence = map[string]citation{"route": c, "other": other}
			body, _, refs := tools.composePublished(t.Context(), modelInput{}, codex.Input{Repair: true}, []codex.AnswerItem{r})
			require.Empty(t, refs)
			if test != "retained" {
				require.Empty(t, body)
				return
			}
			require.Contains(t, body, "本机管理台")
			require.Contains(t, body, "优先评估 L3VPN")
			require.Contains(t, body, "收回临时权限")
			require.Contains(t, body, "请观察 UKey")
			require.Contains(t, body, "接入原则")
			require.NotContains(t, body, "其他资料")
			require.NotContains(t, body, "可以直接登录")
			require.Equal(t, "access_verification", events[len(events)-1].Stage)
			require.Equal(t, "accepted", events[len(events)-1].Outcome)
			for _, question := range []string{
				"外地临时维护本机管理台，不用 UKey，优先用什么接入方式？与内网访问另一台管理台有何区别？",
				"外地临时维护本机管理台，优先用什么接入方式？与内网访问另一台管理台用 UKey 登录有何区别？",
			} {
				tools.question, tools.message = question, question
				answer, ok := tools.accessDirection([]string{"route"}, "")
				require.True(t, ok)
				require.NotContains(t, answer.Text, "用原 UKey 实测管理员登录")
			}
		})
	}
}

func TestManagementMixedClarificationRequiresCitedAccessDirection(t *testing.T) {
	const input = "外地临时维护本机管理台，优先用哪种接入方式？"
	const route = "远程运维优先受控管理通道，限定来源的内网国密访问再评估反代，见管理页面作为 L3VPN 资源。"
	tools := turnTools{service: &Service{}, question: input, message: input, site: catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Source: "first"}}}
	c := citation{original: true, product: "nsag", role: "current", object: "nsag-1", item: retrieval.Evidence{Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: "all", Excerpt: route, DocumentID: "guide", Title: "管理台接入"}}
	other := c
	other.item.Title, other.item.Excerpt = "运维处置", "远程运维访问时请确认维护窗口，按漏洞处置清单检查。"
	tools.evidence = map[string]citation{"other": other, "route": c}
	version := codex.AnswerItem{Kind: "clarify", Field: "version", Question: accessVersionAsk}
	part := codex.AnswerItem{Kind: "guidance", Text: "**远程运维访问时优先评估 L3VPN。**", EvidenceIDs: []string{"other"}}
	_, reason := tools.publishedGuidance(part)
	require.Equal(t, "passage_not_used", reason)
	for _, ids := range [][]string{{"other"}, {"unknown", "route"}, {"route"}} {
		part.EvidenceIDs = ids
		answer, ok := tools.accessBeforeVersion(modelInput{}, []codex.AnswerItem{version, part})
		require.Equal(t, len(ids) == 1 && ids[0] == "route", ok)
		if ok {
			require.Equal(t, ids, answer.EvidenceIDs)
			require.Contains(t, answer.Text, "L3VPN")
		}
	}
	for _, extra := range []codex.AnswerItem{version, {Kind: "fact"}, {Kind: "clarify", Field: "product"}} {
		_, ok := tools.accessBeforeVersion(modelInput{}, []codex.AnswerItem{version, part, extra})
		require.False(t, ok)
	}
}

func TestManagementAccessAskOnlyMissingScope(t *testing.T) {
	const first = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const passage = "远程运维优先受控管理通道，限定来源的内网国密访问再评估反代。"
	tools := turnTools{question: first, site: catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Source: "q"}}}
	const text = "**请避免把管理台暴露在公网。** 远程运维优先走受控管理通道。"
	answer := tools.requestAccessFacts(text, first, passage)
	require.Contains(t, answer, "本机还是另一台")
	require.Contains(t, answer, "访问来源")
	require.Contains(t, answer, "管理员用 UKey 还是用口令？")
	require.True(t, accessFeedback(first, answer, "外地临时维护本机管理台，用 UKey 登录。"))
	require.True(t, accessFeedback(first, "**发布前请先确认用途、允许的访问来源，以及目标是本机管理台还是另一台管理台。**", "外地临时维护本机管理台，用 UKey 登录。"))
	require.Equal(t, answer, tools.requestAccessFacts(answer, first, passage))
	partial := text + "请确认用途、目标设备和允许访问的网络范围。"
	require.Equal(t, partial+"\n\n目标是本机还是另一台管理台？管理员用 UKey 还是用口令？", tools.requestAccessFacts(partial, first, passage))
	require.Equal(t, text, tools.requestAccessFacts(text, first, "内网反代案例"))
	require.Equal(t, text, tools.requestAccessFacts(text, first+"\n外地临时维护本机管理台，用 UKey 登录。", passage))
	const advice = "**外地临时维护本机管理台时，优先评估 L3VPN 这类受控管理通道。** 用 UKey 完成管理员登录。"
	inputs := first + "\n外地临时维护本机管理台，用 UKey 登录。"
	withStage := tools.requestAccessFacts(advice, inputs, passage)
	require.True(t, accessFeedback(first, withStage, "打开页面前就要选证书。"))
	require.Equal(t, withStage, tools.requestAccessFacts(withStage, inputs, passage))
	for _, extra := range []string{"\n打开页面前就要选证书。", "\n登录页才用 UKey。", "\n已确定使用 TCP 反代。"} {
		require.Equal(t, advice, tools.requestAccessFacts(advice, inputs+extra, passage))
	}
	require.Equal(t, advice, tools.requestAccessFacts(advice, first+"\n内网访问另一台管理台，用 UKey 登录。", passage))
	tools.question = "管理页面反代出现证书告警，怎么办？"
	require.Equal(t, text, tools.requestAccessFacts(text, tools.question, passage))
}
