package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestCommandPortOnlyExplicitUnambiguousNumber(t *testing.T) {
	for _, tc := range []struct{ field, port string }{
		{"60000 端口", "60000"}, {"端口：54123", "54123"}, {"端口 65535", "65535"},
		{"端口 65536", ""}, {"70000 端口", ""}, {"版本 7.0.21.27 端口", ""}, {"端口 10.20.30.40", ""},
		{"端口 0", ""}, {"端口 8443 和 80 端口", ""}, {"端口 8080-8090", ""}, {"80、443 端口", ""},
		{"端口 80 或 443", ""}, {"端口 123456", ""}, {"端口 4433x", ""}, {"端口 443.5", ""},
	} {
		require.Equal(t, tc.port, commandPort("执行 docker exec demo 提示没有容器。另查"+tc.field+"。"), tc.field)
	}
	require.Empty(t, commandPort("如何访问 443 端口？"))
}

func TestPortRowRequiresExactReviewedGitMapping(t *testing.T) {
	row := retrieval.Evidence{Readable: true, SourceType: "document", ReviewStatus: "approved", Excerpt: "| 本机端口 54123 | 管理接口 |"}
	require.NotNil(t, portRow([]retrieval.Evidence{row}, "54123"))
	require.Nil(t, portRow([]retrieval.Evidence{row}, "5412"))
	for _, change := range []func(*retrieval.Evidence){
		func(e *retrieval.Evidence) { e.Readable = false },
		func(e *retrieval.Evidence) { e.SourceType = "faq" },
		func(e *retrieval.Evidence) { e.ReviewStatus = "draft" },
		func(e *retrieval.Evidence) { e.Excerpt = "| 其他 | 本机端口 54123 |" },
	} {
		other := row
		change(&other)
		require.Nil(t, portRow([]retrieval.Evidence{other}, "54123"))
	}
	overview := retrieval.Evidence{Readable: true, DocumentID: "table", Excerpt: "overview"}
	row.DocumentID = "table"
	for _, tc := range []struct {
		status, role, version string
		selected              bool
	}{
		{"ok", "current", "7.0.29.2", true},
		{"partial", "current", "7.0.29.2", false},
		{"ok", "target", "7.0.29.2", false},
		{"ok", "previous", "7.0.29.2", false},
		{"ok", "current", "", false},
		{"ok", "current", "7.0.x", false},
	} {
		tools := turnTools{message: "执行 docker exec demo 提示没有容器。另查端口 54123。",
			site: catalog.Observations{{ProductID: "nsag", Version: tc.version, Role: tc.role}}, service: &Service{}}
		q := retrieval.Query{ProductID: "nsag", Purpose: "answer", VersionRole: tc.role, Version: tc.version, Query: "controlplane"}
		r := retrieval.Result{Status: tc.status, Verification: "clear", Evidence: []retrieval.Evidence{overview, row}}
		tools.includeCommandPort(t.Context(), q, &r)
		compactGitHits(&r, unspecified)
		want := overview
		if tc.selected {
			want = row
		}
		require.Equal(t, []retrieval.Evidence{want}, r.Evidence, tc)
	}
}
