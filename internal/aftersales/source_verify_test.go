package aftersales

import (
	"context"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/aftersales/source"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"
)

func TestProactiveSourceVerificationUsesObservedRelease(t *testing.T) {
	version := "7.0.29.2"
	module := catalog.Module{ModuleID: "console", RepositoryRef: "console", CommitSHA: strings.Repeat("a", 40)}
	product := catalog.Product{ID: "nsag", Enabled: true, Versions: []catalog.Version{{ID: "r", Version: version, Status: "released", Modules: []catalog.Module{module}}}, Resources: []catalog.Resource{{Kind: "repository", Ref: "console", Scope: catalog.Scope{All: true}}}}
	question := "NSAG 7.0.29.2 的 LoginCheck 默认行为是什么？"
	site := catalog.Observe([]catalog.Product{product}, question, "question", 100)
	site.Annotate([]catalog.Product{product})
	require.Len(t, site, 1)
	calls := 0
	cfg := Config{Products: []catalog.Product{product}, ReadSource: func(context.Context, catalog.Module, string) ([]source.Location, error) { return nil, nil }, ReadSourceContext: func(_ context.Context, m catalog.Module, q string) ([]source.ContextLocation, error) {
		calls++
		require.Equal(t, module, m)
		require.Equal(t, "LoginCheck", q)
		return []source.ContextLocation{{Location: source.Location{File: "login.go", Line: 12}, Excerpt: "func LoginCheck() bool { return true }"}}, nil
	}}
	tools := turnTools{site: site, question: question, service: &Service{cfg: cfg}, evidence: map[string]citation{}}
	require.False(t, tools.sourceRequested())
	require.True(t, tools.offerSourceVerification())
	var req mcp.CallToolRequest
	req.Params.Name = "verify_release_source"
	req.Params.Arguments = map[string]any{"module_id": "console", "query": "LoginCheck"}
	q := catalog.Selection{ProductID: "nsag", Role: "current", Version: version}
	res, err := tools.verifySource(t.Context(), req, product, q)
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Equal(t, 1, calls)
	for id, c := range tools.evidence {
		require.Regexp(t, `^ev_[0-9]{15}$`, id)
		require.Equal(t, site[0].ObjectRef, c.object)
		require.True(t, c.original)
		require.Equal(t, "source_verified", c.item.ReviewStatus)
	}
	q.Version = "7.0.29.1"
	res, err = tools.verifySource(t.Context(), req, product, q)
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Equal(t, 1, calls)
}

func TestMissingSourceTermIsCandidateUntilOriginalConfirms(t *testing.T) {
	tools := turnTools{question: "是否支持 X-Probe-742？"}
	tools.recordProductSearch(retrieval.Query{ProductID: "nsag", VersionRole: "current", Purpose: "answer"}, true)
	tools.rememberSourceMiss("X-Probe-742")
	require.Equal(t, "X-Probe-742", tools.unresolvedSourceTerm())
	require.True(t, unverifiedAbsence.MatchString("正式资料中没有名为 X-Probe-742 的字段。因此不存在此开关。"))
	require.False(t, unverifiedAbsence.MatchString("本轮没有核实 X-Probe-742 的适用范围。"))
}
