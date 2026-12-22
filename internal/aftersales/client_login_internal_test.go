package aftersales

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestClientExclusionRestrictsLoginFromSharedManual(t *testing.T) {
	const answer = "OneConnect 登录。短信验证码可作为主要认证，也可作为二次认证。"
	tools := turnTools{question: "OneConnect 和 SSLClient 如何登录？", evidence: map[string]citation{
		"manual": {product: "nsag", role: "current", original: true, item: retrieval.Evidence{
			SourceType: "document", ReviewStatus: "approved", Readable: true, Excerpt: answer,
		}},
	}}
	tools.answers = []string{"先不要查 SSLClient。"}
	require.True(t, tools.loginScope(answer, []string{"manual"}))
	tools.answers = append(tools.answers, "OneConnect 也先别查。")
	require.False(t, tools.loginScope(answer, []string{"manual"}))
}

func TestClientLoginCheck(t *testing.T) {
	const question = "OneConnect 能用手机号加短信验证码直接登录吗？还是必须先输入账号密码？"
	const roles = "短信验证码可作为主要认证（手机号加短信验证码登录），也可作为二次认证。"
	const page = "#### OneConnect 短信认证\n\n据 2026-11-23 产品侧确认，OneConnect 新版支持短信认证。" + roles + "新版同时支持口令、证书和扫码认证。\n\n当前知识库尚未接入 OneConnect 客户端源码。开始支持的具体版本号和客户端界面配置项，以目标平台实际发布包或客户端研发确认为准。旧版（如 2.1.7"
	original := citation{product: "nsag", role: "current", original: true, sourceHash: "hash1", item: retrieval.Evidence{
		SourceType: "document", Title: "客户端体系与运行主线", Readable: true, ReviewStatus: "approved", ApplicableTo: "all", Excerpt: page,
	}}
	p := modelInput{Defaults: []string{"nsag"}}
	item := codex.AnswerItem{Kind: "guidance", Text: "**OneConnect 新版登录。** 短信验证码可作为主要认证，也可作为二次认证。请按目标平台实际发布包核实。", EvidenceIDs: []string{"selected"}}
	var events []Diagnostic
	tools := turnTools{service: &Service{}, question: question, message: question, clientLookup: true, evidence: map[string]citation{"selected": original}}
	tools.service.cfg.Observe = func(d Diagnostic) { events = append(events, d) }
	_, reason := tools.publishedGuidance(codex.AnswerItem{Text: "**OneConnect 新版支持短信认证。** " + roles, EvidenceIDs: item.EvidenceIDs})
	require.Equal(t, "unverified_claim", reason)
	_, reason = tools.publishedGuidance(item)
	require.Equal(t, "login_scope", reason)
	got, link, images := tools.composePublished(t.Context(), p, codex.Input{Repair: true}, []codex.AnswerItem{item})
	require.Zero(t, link)
	require.Empty(t, images)
	for _, s := range []string{"OneConnect", "新版", roles, "用手机号加短信验证码直接登录", "先通过原有的身份验证，再输入短信验证码", "目标平台实际发布包", "客户端体系与运行主线"} {
		require.Contains(t, got, s)
	}
	require.NotContains(t, got, "2.1.7")
	require.NotContains(t, got, "源码")
	last := events[len(events)-1]
	require.Equal(t, "client_login", last.Stage)
	require.Equal(t, "accepted", last.Outcome)
	require.Equal(t, []string{"hash1"}, last.Sources)
	t.Run("a quoted sentence cannot excuse unconditional login advice", func(t *testing.T) {
		for _, answer := range []string{
			"**新版 OneConnect 短信验证码登录时必须先输入账号密码。** 再输入手机号和短信验证码。具体起始版本按目标平台实际发布包核实。",
			"**新版 OneConnect 用手机号加短信验证码直接登录。** 不用先输入账号密码。具体起始版本按目标平台实际发布包核实。",
			"**新版 OneConnect 登录时必须先输入账号密码。** " + roles + "具体起始版本按目标平台实际发布包核实。",
			"**新版 OneConnect 登录顺序。** " + roles + "前者先输入账号密码，后者直接登录。按目标平台实际发布包核实。",
			"**新版 OneConnect 可以直接登录。**",
			"**新版 OneConnect 必须先完成原认证。**",
			"**新版 OneConnect 先用证书登录。** 再扫码登录。",
		} {
			draft := item
			draft.Text = answer
			for _, repair := range []bool{true, false} {
				body, _, images := tools.composePublished(t.Context(), p, codex.Input{Repair: repair}, []codex.AnswerItem{draft})
				require.Equal(t, got, body, "%s %s/%s", answer, events[len(events)-1].Stage, events[len(events)-1].Outcome)
				require.Empty(t, images)
				require.Equal(t, "client_login", events[len(events)-1].Stage)
			}
			unread := original
			unread.original = false
			tools.evidence["hit"] = unread
			draft.EvidenceIDs = []string{"hit"}
			body, _, _ := tools.composePublished(t.Context(), p, codex.Input{Repair: true}, []codex.AnswerItem{draft})
			require.Empty(t, body)
		}
	})
	t.Run("other client guidance with a different login procedure", func(t *testing.T) {
		c := original
		c.item.Excerpt = "SSLClient 请填写邮箱和邮件验证码后直接登录。"
		tt := turnTools{question: "SSLClient 能用邮箱和邮件验证码直接登录吗？", evidence: map[string]citation{"other": c}}
		d := codex.AnswerItem{Kind: "guidance", Text: "**SSLClient 请填写邮箱和邮件验证码后直接登录。**", EvidenceIDs: []string{"other"}}
		body, failure := tt.draftGuidance(d)
		require.Empty(t, failure)
		require.Contains(t, body, d.Text)
	})
	t.Run("search and read of the same approved part", func(t *testing.T) {
		base := original.item
		base.ID, base.DocumentID, base.MatchStart = "part", "manual", 21
		base.SourceRef, base.SourceRevision = "kb/chunk", "revision"
		q := retrieval.Query{ProductID: "nsag", VersionRole: "current", Purpose: "answer"}
		run := func(t *testing.T, changes ...func(*retrieval.Evidence)) (string, []Diagnostic) {
			var trace []Diagnostic
			tt := turnTools{service: &Service{}, message: question, question: question, clientLookup: true, evidence: map[string]citation{}}
			tt.service.cfg.Observe = func(d Diagnostic) { trace = append(trace, d) }
			h := base
			h.Excerpt = "上一段的重叠内容。\n" + base.Excerpt
			h.MatchedBy = []string{"keyword"}
			first := h
			tt.retainEvidence(q, &first)
			for _, change := range changes {
				o := base
				change(&o)
				tt.retainOriginal(q, &o)
				require.NotEqual(t, first.ID, o.ID)
			}
			tt.retainEvidence(q, &h)
			require.Equal(t, first.ID, h.ID)
			draft := codex.AnswerItem{Kind: "guidance", Text: "**OneConnect 新版支持短信认证。**", EvidenceIDs: []string{h.ID}}
			body, _, _ := tt.composePublished(t.Context(), p, codex.Input{Repair: true}, []codex.AnswerItem{draft})
			require.False(t, tt.evidence[h.ID].original)
			require.Equal(t, []string{h.ID}, draft.EvidenceIDs)
			return body, trace
		}
		asRead := func(*retrieval.Evidence) {}
		body, trace := run(t, asRead)
		require.Contains(t, body, roles)
		require.NotContains(t, body, "上一段")
		require.Equal(t, "accepted", trace[len(trace)-1].Outcome)
		require.Equal(t, "client_login", trace[len(trace)-1].Stage)
		require.Equal(t, "opened_overlap", trace[len(trace)-2].Outcome)
		body, trace = run(t)
		require.Empty(t, body)
		require.Equal(t, "client_login_scope", trace[len(trace)-1].Stage)
		require.Equal(t, "not_opened", trace[len(trace)-1].Outcome)
		body, trace = run(t, asRead, func(e *retrieval.Evidence) { e.Excerpt = "\n" + e.Excerpt })
		require.Empty(t, body)
		require.Equal(t, "ambiguous", trace[len(trace)-1].Outcome)
		for _, change := range []func(*retrieval.Evidence){
			func(e *retrieval.Evidence) { e.SourceRef = "other/chunk" },
			func(e *retrieval.Evidence) { e.SourceRevision = "other" },
			func(e *retrieval.Evidence) { e.MatchStart++ },
			func(e *retrieval.Evidence) { e.ApplicableTo = "7.0.29.2" },
			func(e *retrieval.Evidence) { e.DocumentID = "other" },
			func(e *retrieval.Evidence) { e.ID = "other" },
			func(e *retrieval.Evidence) { e.Excerpt = "其他内容。\n" + e.Excerpt },
			func(e *retrieval.Evidence) { e.Title = "other" },
			func(e *retrieval.Evidence) { e.ReviewStatus = "draft" },
		} {
			body, _ = run(t, change)
			require.Empty(t, body)
		}
	})
	t.Run("adjacent Git originals", func(t *testing.T) {
		first, second := original, original
		first.item.DocumentID, second.item.DocumentID = "doc", "doc"
		first.item.MatchStart, second.item.MatchStart = 21, 22
		first.item.SourceRef, second.item.SourceRef = "kb/a", "kb/b"
		first.item.SourceRevision, second.item.SourceRevision = "revA", "revB"
		second.sourceHash = "hash2"
		second.item.Excerpt = "）是否支持及显示哪个入口，需要单独核对对应发布包。网关侧机制见[短信验证码登录与重置【已隐藏】。\n\n### 正向代理"
		tools.evidence["first"], tools.evidence["second"] = first, second
		draft := codex.AnswerItem{Kind: "guidance", Text: "**草稿称所有版本都支持此功能。**", EvidenceIDs: []string{"first", "second"}}
		_, failure := tools.publishedGuidance(draft)
		require.Equal(t, "unverified_claim", failure)
		require.Contains(t, tools.checkedAfterRepair(p, draft, failure), roles)
		for _, r := range []string{failure, "login_scope"} {
			body := tools.clientLoginCheck(p, draft, r)
			require.Contains(t, body, roles)
			require.Contains(t, body, "单独核对对应发布包")
			for _, term := range []string{"草稿", "2.1.7", "已隐藏", "所有版本"} {
				require.NotContains(t, body, term)
			}
			require.Equal(t, []string{"hash1", "hash2"}, events[len(events)-1].Sources)
		}
		require.Empty(t, tools.clientLoginCheck(p, draft, "private_or_invalid"))
		for _, ids := range [][]string{{"second", "first"}, {"first", "first"}, {"first", "second", "second"}} {
			d := draft
			d.EvidenceIDs = ids
			require.Empty(t, tools.clientLoginCheck(p, d, failure))
		}
		t.Run("verified adjacent originals cited backwards", func(t *testing.T) {
			defer func() { tools.evidence["first"], tools.evidence["second"] = first, second }()
			x, y := first, second
			body := x.item.Excerpt + y.item.Excerpt
			split := len(x.item.Excerpt)
			x.item.OriginalSpan = &retrieval.OriginalSpan{Text: body, Source: "kb/doc", Part: 21, End: split}
			y.item.OriginalSpan = &retrieval.OriginalSpan{Text: body, Source: "kb/doc", Part: 22, Start: split, End: len(body)}
			tools.evidence["first"], tools.evidence["second"] = x, y
			d := draft
			d.EvidenceIDs = []string{"second", "first"}
			require.Contains(t, tools.clientLoginCheck(p, d, failure), "单独核对对应发布包")
			require.Equal(t, []string{"hash1", "hash2"}, events[len(events)-1].Sources)
			require.Equal(t, []string{"second", "first"}, d.EvidenceIDs)
			y.item.OriginalSpan.Start++
			require.Empty(t, tools.clientLoginCheck(p, d, failure))
		})
		for i, mutate := range []func(*citation){
			func(c *citation) { c.original = false },
			func(c *citation) { c.role = "target" },
			func(c *citation) { c.object = "other" },
			func(c *citation) { c.item.DocumentID = "other" },
			func(c *citation) { c.item.ApplicableTo = "7.0.29.2" },
			func(c *citation) { c.item.SourceRef = "other/b" },
			func(c *citation) { c.item.SourceRef = "kb/a" },
			func(c *citation) { c.item.MatchStart++ },
			func(c *citation) { c.item.Excerpt += " SSLClient" },
			func(c *citation) { c.item.Excerpt += "。短信验证码只能作为二次认证。" },
			func(c *citation) { c.item.Excerpt += "。新版不支持短信认证。" },
			func(c *citation) { c.item.Excerpt = page },
		} {
			c := second
			mutate(&c)
			tools.evidence["second"] = c
			require.Empty(t, tools.clientLoginCheck(p, draft, failure), i)
		}
	})
	for _, q := range []string{
		"请问 OneConnect 能否通过手机号+短信验证码直接登录？", "OneConnect 短信验证码是主认证还是二次认证？",
		"OneConnect 能直接用手机号和短信验证码登录吗？",
		"OneConnect 可以只用手机号+短信验证码登录吗？",
		"OneConnect 短信验证码能直接登录吗？",
	} {
		tools.question, tools.message = q, q
		require.Equal(t, got, tools.clientLoginCheck(p, item, reason), q)
	}
	tools.question, tools.message = question, question

	// The approved page remains open but is not necessarily cited.
	tools.evidence["unselected"] = original
	for _, ids := range [][]string{nil, {"missing"}, {"selected", "missing"}, {"selected", "unselected"}} {
		draft := item
		draft.EvidenceIDs = ids
		require.Empty(t, tools.clientLoginCheck(p, draft, reason))
	}
	for _, mutate := range []func(*citation){
		func(c *citation) { c.original = false },
		func(c *citation) { c.item.Readable = false },
		func(c *citation) { c.item.ReviewStatus = "reference_only" },
		func(c *citation) { c.item.ApplicableTo = "7.0.29.2" },
		func(c *citation) { c.item.Title = "SSLClient" },
		func(c *citation) { c.item.SourceType = "faq" },
		func(c *citation) { c.object = "other" },
		func(c *citation) { c.role = "target" },
		func(c *citation) { c.product = "other" },
	} {
		c := original
		mutate(&c)
		tools.evidence["selected"] = c
		require.Empty(t, tools.clientLoginCheck(p, item, reason))
	}
	for _, text := range []string{
		strings.ReplaceAll(page, "OneConnect", "SSLClient"),
		strings.ReplaceAll(page, "新版支持短信", "旧版支持短信"),
		strings.ReplaceAll(page, "新版支持短信", "新版不支持短信"),
		strings.ReplaceAll(page, "可作为", "不可作为"),
		strings.ReplaceAll(page, "（手机号加短信验证码登录）", ""),
		strings.ReplaceAll(page, "目标平台实际发布包", "现场策略"),
		strings.Split(page, "为准。")[0],
		page + "。短信验证码仅可作为二次认证。",
		page + "。新版不支持短信认证。",
	} {
		c := original
		c.item.Excerpt = text
		tools.evidence["selected"] = c
		require.Empty(t, tools.clientLoginCheck(p, item, reason), text)
	}
	tools.evidence["selected"] = original
	for _, q := range []string{
		"SSLClient " + question,
		"OneConnect 旧版能用短信验证码直接登录吗？",
		"OneConnect 2.1.7 能用短信验证码直接登录吗？",
		"OneConnect 能用邮箱加邮件验证码直接登录吗？",
		"OneConnect 能用邮箱加短信验证码直接登录吗？",
		"OneConnect 短信验证码直接登录失败怎么排查？",
		"OneConnect 短信验证码登录入口在哪里？",
		"OneConnect 目标版本能直接用手机号和短信验证码登录吗？",
		"OneConnect 安卓版短信验证码能直接登录吗？",
		"OneConnect 可以只用邮箱+短信验证码登录吗？",
		"OneConnect 能直接用手机号和短信验证码登录吗？现场报超时。",
		"OneConnect 可以只用短信验证码登录吗？",
	} {
		tools.question, tools.message = q, q
		require.Empty(t, tools.clientLoginCheck(p, item, reason), q)
	}
	tools.question, tools.message = question, question
	require.Empty(t, tools.clientLoginCheck(p, item, "private_or_invalid"))
	require.Empty(t, tools.clientLoginCheck(modelInput{}, item, reason))
	tools.site = catalog.Observations{{ObjectRef: "gw", ProductID: "nsag"}}
	require.Empty(t, tools.clientLoginCheck(p, item, reason))

	// A different client, credential pair and publication type must derive
	// their own wording from their own formal page.
	replace := strings.NewReplacer("OneConnect", "SSLClient", "手机号", "邮箱", "短信", "邮件")
	c := original
	c.object = "gw"
	c.item.SourceType, c.item.ReviewStatus = "client", "client_guidance"
	c.item.ApplicableTo = "client:sslclient"
	c.item.Excerpt = replace.Replace(page)
	tools.question, tools.message = replace.Replace(question), replace.Replace(question)
	tools.evidence["selected"] = c
	got = tools.clientLoginCheck(p, item, reason)
	require.Contains(t, got, replace.Replace(roles))
	require.NotContains(t, got, "OneConnect")
	require.NotContains(t, got, "短信")
	c.item.ApplicableTo = "client:oneconnect"
	tools.evidence["selected"] = c
	require.Empty(t, tools.clientLoginCheck(p, item, reason))
}
