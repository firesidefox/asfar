package aftersales

import (
	"fmt"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestCommandPortListenerNeedsSameScopedAdjacentOriginal(t *testing.T) {
	const question = "检索管理面路由，在 54123 端口执行 docker exec demo 提示没有容器。"
	const local = "| 本机端口 54123 | API 网关管理端口 | old/new | admin | | |\n"
	const entry = "| 通配监听端口 54234 | 管理 Web/API HTTPS 入口 | old/new | web | | |\n"
	require.True(t, pairedManagementListeners(local, entry, "54123"))
	for _, tc := range []struct{ a, b string }{
		{local, entry + entry},
		{local + local, entry},
		{strings.Replace(local, "old/new", "-", 1), strings.Replace(entry, "old/new", "-", 1)},
		{local, "| 本机端口 abc | API 网关管理端口 | old/new | admin | | |\n" + entry},
		{local, strings.Replace(entry, "old/new", "other", 1)},
		{local, strings.Replace(entry, "HTTPS", "HTTP", 1)},
		{local, strings.Replace(entry, "54234", "90000", 1)},
		{local, strings.Replace(entry, "54234", "54123", 1)},
		{local, strings.Replace(entry, "管理 Web/API", "业务", 1)},
		{local, "## 其他表\n" + entry},
		{local, "\n" + entry},
		{local, entry + "| 本机端口 54345 | 业务端口 | other | | | |\n"},
		{strings.Replace(local, "本机", "通配监听", 1), entry},
		{strings.Replace(local, "网关管理", "网关业务", 1), entry},
	} {
		require.False(t, pairedManagementListeners(tc.a, tc.b, "54123"), tc)
	}
	for _, mode := range []string{"ok", "gap", "draft", "other-release", "other-doc", "overlap", "other-object", "target", "unknown", "business", "unbound"} {
		t.Run(mode, func(t *testing.T) {
			all := retrieval.Scope{All: true}
			first := retrieval.Item{ID: "admin", Title: "ports", DocumentID: "d", GitPath: "ports.md", GitPart: 1,
				Scope: all, Revision: "r1", Content: local, Original: local, Approved: true}
			next := first
			next.ID, next.GitPart, next.Revision, next.Content, next.Original = "web", 2, "r2", entry, entry
			q := retrieval.Query{ProductID: "nsag", Query: "54123", Purpose: "answer", VersionRole: "current", Version: "7.0.29.2", ObjectRef: "obj"}
			o := catalog.Observation{ProductID: q.ProductID, Version: q.Version, Role: "current", ObjectRef: "obj", VersionStatus: "confirmed"}
			text := question
			switch mode {
			case "gap":
				next.GitPart = 3
			case "draft":
				next.Approved = false
			case "other-release":
				next.Scope = retrieval.Scope{Include: []string{"7.1.0"}}
			case "other-doc":
				next.DocumentID = "other"
			case "overlap":
				first.Original = strings.Replace(local, "54123", "54124", 1)
			case "other-object":
				o.ObjectRef = "peer"
			case "target":
				o.Role = "target"
			case "unknown":
				o.VersionStatus = "candidate"
			case "business":
				text = strings.Replace(question, "管理面", "业务", 1)
			}
			engine, err := retrieval.New([]retrieval.Product{{ID: q.ProductID, Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
				{KBID: "kb", Scope: all, Items: []retrieval.Item{first, next}},
			}}})
			require.NoError(t, err)
			result, err := engine.Search(t.Context(), q)
			require.NoError(t, err)
			if mode == "unbound" {
				q.AllowedKBs = []string{"elsewhere"}
			}
			tools := turnTools{message: text, site: catalog.Observations{o}, service: &Service{cfg: Config{Knowledge: engine}}}
			added := tools.includeCommandPort(t.Context(), q, &result)
			require.Equal(t, mode == "ok", added != nil)
			require.NotNil(t, portRow(result.Evidence, "54123"))
		})
	}
}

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

func TestCommandPortSharedRowLimitsOwnershipClaims(t *testing.T) {
	const question = "NSAG 9.2.7.3 执行 podman exec sample 查管理面路由和 51323 端口，提示没有容器。"
	const local = "| 本机端口 51323 | API 网关管理端口 | proxyA/proxyB | admin | | |\n| 本机端口 51324 | API 网关管理端口 | proxyA | old | | |\n"
	const entry = "| 通配监听端口 51325 | 管理 Web/API HTTPS 入口 | proxyA/proxyB | web | | |\n"
	q := retrieval.Query{ProductID: "nsag", VersionRole: "current", ObjectRef: "gateway", Version: "9.2.7.3"}
	o := catalog.Observation{ProductID: q.ProductID, Role: q.VersionRole, ObjectRef: q.ObjectRef, Version: q.Version, VersionStatus: "confirmed"}
	tools := turnTools{site: catalog.Observations{o}, message: question, question: question, evidence: map[string]citation{}}
	for i, text := range []string{local, entry} {
		e := retrieval.Evidence{ID: fmt.Sprint(i), DocumentID: "ports", MatchStart: i + 1, Title: "端口表", Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: q.Version, Excerpt: text}
		tools.retainOriginal(q, &e)
		tools.listenerPair[i] = e.ID
	}
	for i := range 25 {
		name := fmt.Sprintf("manual-%d", i)
		e := retrieval.Evidence{ID: name, DocumentID: name, Title: name, Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: q.Version, Excerpt: strings.ReplaceAll(question, "51323", "其他")}
		tools.retainOriginal(q, &e)
	}
	for _, onlyOriginals := range []bool{true, false} {
		ids := tools.rankRecoveryCitations(onlyOriginals)
		require.Len(t, ids, maxRepairPassages)
		require.Equal(t, tools.listenerPair[:], ids[:2])
		require.NotContains(t, ids[2:], ids[0])
		require.NotContains(t, ids[2:], ids[1])
	}
	for _, tc := range []struct{ text, reason string }{
		{"51323 为 PROXYB 的 Admin API，属 proxyB 版本线。", "port_inference"},
		{"本机端口 51323 仅属于 proxyB。", "port_inference"},
		{"本机端口 51323 仅属于 proxyB，不能据此判断服务状态。", "port_inference"},
		{"51323 是 proxyA 专属端口。", "port_inference"},
		{"本机端口 51323 在当前版本对应 proxyA。", "port_inference"},
		{"请核对本机端口 51323 在当前版本是否对应 proxyA。", ""},
		{"51323 为 proxyA/proxyB 共同使用，51324 仅属于 proxyA。", ""},
		{"不能说 51323 仅属于 proxyA。", ""},
		{"本机端口 51323 仅在管理面本机使用。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**请先核对 API 网关管理端口。** " + tc.text, EvidenceIDs: []string{tools.listenerPair[0]}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
	component := retrieval.Evidence{ID: "component", DocumentID: "components", Title: "组件分界",
		Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: q.Version,
		Excerpt: "标准部署 9.2.7.3 使用 proxyA。"}
	tools.retainOriginal(q, &component)
	supported := codex.AnswerItem{Kind: "guidance",
		Text:        "**请先核对 API 网关管理端口。** 标准部署 9.2.7.3 使用 proxyA。本机端口 51323 在当前版本对应 proxyA。",
		EvidenceIDs: []string{tools.listenerPair[0], component.ID}}
	_, reason := tools.publishedGuidance(supported)
	require.Empty(t, reason)
	supported.Text = strings.ReplaceAll(supported.Text, "proxyA", "proxyB")
	_, reason = tools.publishedGuidance(supported)
	require.Equal(t, "port_inference", reason)
}

func TestCommandPortDataPlaneScope(t *testing.T) {
	tools := turnTools{message: "管理入口怎么查？", listenerPair: [2]string{"local", "entry"},
		evidence: map[string]citation{"entry": {item: retrieval.Evidence{
			Excerpt: "| 本机端口 53456 | API 网关本机管理数据面端口 | old/new | svc | | |",
		}}}}
	const text = "本机管理数据面端口为 53456。"
	require.True(t, tools.unsupportedListenerDetail(text, nil))
	require.False(t, tools.unsupportedListenerDetail("当前版本 9.1.53456.0。", nil))
	tools.message += "也请解释 53456 的用途。"
	require.False(t, tools.unsupportedListenerDetail(text, nil))
	tools.message = "请一并说明管理数据面。"
	require.False(t, tools.unsupportedListenerDetail(text, nil))
}

func TestCommandPortPageSuccessOnlyVerifiesOneRequest(t *testing.T) {
	for _, text := range []string{
		"管理页面 54234 能正常打开并登录，即说明管理面链路正常。",
		"管理页面能打开，说明整个管理面正常。",
		"管理台登录成功即可证明全部管理路由正常。",
		"管理页面打开正常，所有管理面路由都正常。",
		"登录成功说明管理面所有路由都没问题。",
		"正常打开管理页面，就说明管理链路是正常的。",
	} {
		require.True(t, routeVerdict.MatchString(text), text)
	}
	for _, text := range []string{
		"管理页面能正常打开并登录，只说明本次登录请求成功。",
		"登录成功也不能证明管理面链路正常。",
		"页面能打开，请核对目标管理路由是否正常。",
		"登录成功，说明本次登录经过的路由正常。",
	} {
		require.False(t, routeVerdict.MatchString(text), text)
	}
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
