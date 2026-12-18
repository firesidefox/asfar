package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

const accessRemote = "NSAG 管理页面反代。外地实施临时维护本机管理台，用 UKey 登录。"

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

func TestManagementStageFactsAndRequestedVersion(t *testing.T) {
	one := catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Source: "first"}}
	p := modelInput{Site: one, MessageRef: "follow"}
	const base = "NSAG 管理台反代，异地临时维护本机管理台。"
	require.Equal(t, accessLoginCheck, p.accessRequest(base))
	require.Equal(t, accessScopeCheck, p.accessRequest("NSAG 管理台反代。用口令。"))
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
