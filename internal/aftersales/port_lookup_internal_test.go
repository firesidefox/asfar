package aftersales

import (
	"fmt"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestCommandPortSurvivesStructureRecovery(t *testing.T) {
	const question = "网关 9.2.7.3 执行 podman exec sample 查管理面路由和 54123 端口，提示没有 sample 容器。"
	const row = "| 本机端口 54123 | API 网关管理端口 | old/new |"
	q := retrieval.Query{ProductID: "nsag", VersionRole: "current", ObjectRef: "gateway", Version: "9.2.7.3"}
	o := catalog.Observation{ProductID: q.ProductID, Role: q.VersionRole, ObjectRef: q.ObjectRef, Version: q.Version, VersionStatus: "confirmed"}
	tools := turnTools{site: catalog.Observations{o}, message: question, question: question, evidence: map[string]citation{}}
	// The table matches the port exactly, but the component passages
	// outrank it for the whole question. They have no listener definition.
	for i := range 10 {
		name := fmt.Sprintf("manual-%d", i)
		e := retrieval.Evidence{ID: name, DocumentID: name, Title: name, Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: q.Version, Excerpt: question}
		tools.retainOriginal(q, &e)
	}
	table := retrieval.Evidence{ID: "row", DocumentID: "mapping", Title: "端口映射表", Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: q.Version, Excerpt: row}
	tools.retainEvidence(q, &table)
	ids := tools.recoveryCitations()
	require.Len(t, ids, maxRepairPassages)
	require.Contains(t, ids, table.ID)
	require.NotContains(t, tools.rankRecoveryCitations(true), table.ID)
	for _, msg := range []string{question + "还有 54234 端口。", "业务访问正常，只有这条命令报错。", "怎么查询端口 54123？"} {
		tools.message = msg
		require.Empty(t, tools.recoveryPort(tools.evidence[table.ID]), msg)
	}
	tools.message = question
	for _, status := range []string{"candidate", "conflict"} {
		tools.site[0].VersionStatus = status
		require.NotContains(t, tools.recoveryCitations(), table.ID, status)
	}
	tools.site[0] = o
	c := tools.evidence[table.ID]
	c.item.Excerpt = "| 本机端口 5412 | 另一条映射 | 54123 |"
	tools.evidence[table.ID] = c
	require.NotContains(t, tools.recoveryCitations(), table.ID)
	c.item.Excerpt = row
	tools.evidence[table.ID] = c
	// No second search or direct insertion of an unranked row.
	for i := range 15 {
		name := fmt.Sprintf("extra-%d", i)
		e := retrieval.Evidence{ID: name, DocumentID: name, Title: name, Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: q.Version, Excerpt: question}
		tools.retainOriginal(q, &e)
	}
	require.NotContains(t, tools.recoveryCitations(), table.ID)
}

func TestCommandPortWildcardListenerIsNotReachability(t *testing.T) {
	const table = "| 通配监听端口 54124 | 管理 HTTPS 入口 |"
	row := retrieval.Evidence{Readable: true, SourceType: "document", ReviewStatus: "approved", Excerpt: table}
	require.True(t, hasPortRow(row, "54124"))
	require.False(t, hasPortRow(row, "5412"))
	require.True(t, listenerInference("54124 默认对外开放。", table))
	require.True(t, listenerInference("54124 已对外开放。", table))
	require.False(t, listenerInference("无法据此认定 54124 默认对外开放。", table))
	require.False(t, listenerInference("请确认 54124 是否对外开放。", table))
	require.False(t, listenerInference("5412 默认对外开放。", table))
}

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
