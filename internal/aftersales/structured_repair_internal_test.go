package aftersales

import (
	"fmt"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestRecoveryCitationsIgnoreEphemeralHandlesOnTies(t *testing.T) {
	// Seven equally relevant passages compete for six positions. The one
	// explicitly opened after retrieval should survive every relabelling.
	var expected []string
	for offset := range 7 {
		tools := turnTools{message: "UKey", evidence: map[string]citation{}, evidenceRefs: map[string]string{}}
		q := retrieval.Query{ProductID: "nsag", VersionRole: "current", Purpose: "answer"}
		for i := range 7 {
			e := retrieval.Evidence{ID: fmt.Sprintf("part-%d", i), DocumentID: fmt.Sprintf("doc-%d", i),
				Title: fmt.Sprintf("文档%d", i), Readable: true, ApplicableTo: "all", ReviewStatus: "approved",
				SourceType: "document", Excerpt: "请核对 UKey 证书。", MatchedBy: []string{"keyword"}}
			tools.evidenceRefs[e.ID+"\x00"+e.Excerpt] = fmt.Sprintf("ev_%015d", (i+offset)%7)
			hit := e
			tools.retainEvidence(q, &hit)
			if i == 6 {
				e.MatchedBy = nil
				tools.retainEvidence(q, &e)
				require.Equal(t, hit.ID, e.ID)
			}
		}
		var selected []string
		for _, id := range tools.recoveryCitations() {
			selected = append(selected, tools.evidence[id].item.DocumentID)
		}
		require.Len(t, selected, 6)
		require.Equal(t, "doc-6", selected[0])
		if offset == 0 {
			expected = selected
		}
		require.Equal(t, expected, selected)
		tools.message = "许可到期"
		require.Empty(t, tools.recoveryCitations(), "opening a passage cannot make it relevant")
		_, reason := tools.recoverySelection(false, nil)
		require.Equal(t, "no_ranked_match", reason)
	}
}

func TestRecoveryCitationsStayWithinOneReviewedScope(t *testing.T) {
	base := citation{product: "a", role: "current", object: "gateway", item: retrieval.Evidence{
		Readable: true, SourceType: "document", ReviewStatus: "approved", ApplicableTo: "2.x",
		Title: "远程维护", Excerpt: "核对管理通道。",
	}}
	tools := turnTools{message: "管理通道", evidence: map[string]citation{"A": base}}
	require.Equal(t, []string{"A"}, tools.recoveryCitations())
	tools.site = catalog.Observations{{ProductID: "a", ObjectRef: "gateway"}}
	require.Equal(t, []string{"A"}, tools.recoveryCitations())
	for _, other := range []catalog.Observation{
		{ProductID: "b", ObjectRef: "gateway", Role: "current"},
		{ProductID: "a", ObjectRef: "other", Role: "current"},
		{ProductID: "a", ObjectRef: "gateway", Role: "target"},
		{ProductID: "a", ObjectRef: "gateway", Role: "current", VersionStatus: "conflict"},
	} {
		tools.site = catalog.Observations{{ProductID: "a", ObjectRef: "gateway", Role: "current"}, other}
		require.Empty(t, tools.recoveryCitations())
		tools.site = catalog.Observations{other}
		require.Empty(t, tools.recoveryCitations())
	}
	tools.site = nil
	for name, change := range map[string]func(*citation){
		"product": func(c *citation) { c.product = "b" },
		"role":    func(c *citation) { c.role = "target" },
		"object":  func(c *citation) { c.object = "client" },
		"release": func(c *citation) { c.item.ApplicableTo = "1.x" },
		"lead":    func(c *citation) { c.item.Readable = false },
		"pending": func(c *citation) { c.item.ReviewStatus = "pending" },
		"faq":     func(c *citation) { c.item.SourceType = "faq" },
		"empty":   func(c *citation) { c.item.Excerpt = "" },
	} {
		other := base
		change(&other)
		tools.evidence["B"] = other
		_, reason := tools.recoverySelection(false, nil)
		require.Contains(t, []string{"mixed_scope", "ineligible_source"}, reason)
		require.Empty(t, tools.recoveryCitations(), name)
	}
	for i := range 9 {
		item := base
		item.item.Title = fmt.Sprintf("文档%d", i)
		tools.evidence[item.item.Title] = item
	}
	delete(tools.evidence, "B")
	require.Len(t, tools.recoveryCitations(), 6)
	tools.otherCall = true
	require.Empty(t, tools.recoveryCitations())
	tools.otherCall = false
	tools.message = "许可证过期"
	require.Empty(t, tools.recoveryCitations())
}

func TestRecoveryWithOrdinaryDocumentUsesOnlyRelevantOriginals(t *testing.T) {
	// In the management follow-up, a published Markdown FAQ about exporting
	// logs accompanied both a Git search hit and a page opened this turn.
	q := retrieval.Query{ProductID: "nsag", VersionRole: "current", ObjectRef: "nsag-1", Purpose: "answer"}
	tools := turnTools{
		site:     catalog.Observations{{ProductID: q.ProductID, ObjectRef: q.ObjectRef, Role: q.VersionRole}},
		message:  "外地实施人员临时维护本机管理台，用 UKey 登录，应该优先用什么接入方式？",
		evidence: map[string]citation{},
	}
	doc := retrieval.Evidence{ID: "log-export", DocumentID: "faq-md", Title: "导出用户访问日志.md",
		SourceType: "document", ReviewStatus: "approved", ApplicableTo: "all",
		Excerpt: "从页面导出用户访问日志。", MatchedBy: []string{"keyword", "vector"}}
	hit := retrieval.Evidence{ID: "hit", DocumentID: "git", Readable: true,
		SourceType: "document", ReviewStatus: "approved", ApplicableTo: "all",
		Excerpt: tools.message, MatchedBy: []string{"keyword"}}
	original := hit
	original.ID, original.Excerpt, original.MatchedBy = "page", "核对本机管理台的 UKey 登录。", nil
	tools.retainEvidence(q, &doc)
	tools.retainEvidence(q, &hit)
	tools.retainOriginal(q, &original)
	for _, onlyOriginals := range []bool{false, true} {
		ids, reason := tools.recoverySelection(onlyOriginals, nil)
		require.Empty(t, reason)
		require.Equal(t, []string{original.ID}, ids)
	}
	require.False(t, tools.evidence[doc.ID].item.Readable)
	require.Len(t, tools.evidence, 3)

	plain := tools.evidence[doc.ID]
	for name, change := range map[string]func(*citation){
		"product":             func(c *citation) { c.product = "aisg" },
		"role":                func(c *citation) { c.role = "target" },
		"object":              func(c *citation) { c.object = "nsag-2" },
		"release":             func(c *citation) { c.item.ApplicableTo = "7.0.29.2" },
		"pending":             func(c *citation) { c.item.ReviewStatus = "pending" },
		"native FAQ":          func(c *citation) { c.item.SourceType = "faq" },
		"client":              func(c *citation) { c.item.SourceType = "client" },
		"wiki":                func(c *citation) { c.item.PageRef = "wiki" },
		"mixed routes":        func(c *citation) { c.item.MatchedBy = []string{"keyword", "wiki"} },
		"not a search":        func(c *citation) { c.item.MatchedBy = nil },
		"missing document":    func(c *citation) { c.item.DocumentID = "" },
		"empty":               func(c *citation) { c.item.Excerpt = "" },
		"unreadable original": func(c *citation) { c.original = true },
	} {
		other := plain
		change(&other)
		tools.evidence[doc.ID] = other
		require.Empty(t, tools.recoveryCitations(), name)
	}
	tools.evidence[doc.ID] = plain
	unrelated := tools.evidence[original.ID]
	unrelated.item.Excerpt = "许可证到期。"
	tools.evidence[original.ID] = unrelated
	require.Empty(t, tools.recoveryCitations(), "a relevant search hit cannot substitute for an unrelated original")
	delete(tools.evidence, original.ID)
	require.Empty(t, tools.recoveryCitations(), "no opened original")
}

func TestFieldTimeoutRecoveryUsesOnlyOpenedCurrentOriginals(t *testing.T) {
	tools := turnTools{fieldWorkflow: true, message: "验证码 Host 请求头", evidence: map[string]citation{},
		site: catalog.Observations{{ProductID: "nsag", ObjectRef: "gateway", Role: "current"}}}
	page := citation{product: "nsag", role: "current", object: "gateway", original: true, item: retrieval.Evidence{
		Title: "反向代理", SourceType: "document", ReviewStatus: "approved", Readable: true,
		ApplicableTo: "all", Excerpt: "检查验证码请求头 Host。",
	}}
	tools.evidence["original"] = page
	lead := page
	lead.original = false
	lead.item.Readable = false
	lead.item.SourceType = "wiki"
	tools.evidence["lead"] = lead
	p := modelInput{Guide: "售后工作流"}
	ids, reason := tools.fieldRecoverySelection(p)
	require.Empty(t, reason)
	require.Equal(t, []string{"original"}, ids)
	page.object = "other"
	tools.evidence["mixed"] = page
	ids, _ = tools.fieldRecoverySelection(p)
	require.Empty(t, ids)
	delete(tools.evidence, "mixed")
	implementation := tools.evidence["original"]
	implementation.item.SourceType = "source"
	implementation.item.ReviewStatus = "source_verified"
	implementation.item.SourceRevision = "commit"
	implementation.item.ApplicableTo = "7.0.29.2"
	implementation.item.Excerpt = "验证码 Host 请求头的标准实现。"
	implementation.standardReference = true
	tools.evidence["implementation"] = implementation
	ids, reason = tools.fieldRecoverySelection(p)
	require.Empty(t, reason)
	require.ElementsMatch(t, []string{"original", "implementation"}, ids)
	implementation.item.ApplicableTo = "7.0.29.3"
	tools.evidence["other-release"] = implementation
	ids, _ = tools.fieldRecoverySelection(p)
	require.Empty(t, ids)
	delete(tools.evidence, "other-release")
	tools.otherCall = true
	ids, _ = tools.fieldRecoverySelection(p)
	require.Empty(t, ids)
}
