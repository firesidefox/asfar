package aftersales

import (
	"fmt"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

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
