package aftersales

import (
	"context"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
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
	expectedQuery := "LoginCheck"
	cfg := Config{Products: []catalog.Product{product}, ReadSource: func(context.Context, catalog.Module, string) ([]source.Location, error) { return nil, nil }, ReadSourceContext: func(_ context.Context, m catalog.Module, q string) ([]source.ContextLocation, error) {
		calls++
		require.Equal(t, module, m)
		require.Equal(t, expectedQuery, q)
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
	// The selected module is already scoped to the observed release. A
	// related implementation identifier need not be in the operator's words.
	tools.fieldWorkflow, tools.fieldProduct = true, product.ID
	expectedQuery = "advanced_configuration"
	req.Params.Arguments = map[string]any{"module_id": module.ModuleID, "query": expectedQuery}
	res, err = tools.verifySource(t.Context(), req, product, q)
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Equal(t, 2, calls)
	req.Params.Arguments = map[string]any{"module_id": "unknown", "query": expectedQuery}
	res, err = tools.verifySource(t.Context(), req, product, q)
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Equal(t, 2, calls)
	req.Params.Arguments = map[string]any{"module_id": module.ModuleID, "query": expectedQuery}
	q.Version = "7.0.29.1"
	res, err = tools.verifySource(t.Context(), req, product, q)
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Equal(t, 2, calls)
}

func TestMissingSourceTermIsCandidateUntilOriginalConfirms(t *testing.T) {
	tools := turnTools{question: "是否支持 X-Probe-742？"}
	tools.recordProductSearch(retrieval.Query{ProductID: "nsag", VersionRole: "current", Purpose: "answer"}, true)
	tools.rememberSourceMiss("X-Probe-742")
	require.Equal(t, "X-Probe-742", tools.unresolvedSourceTerm())
	require.True(t, unverifiedAbsence.MatchString("正式资料中没有名为 X-Probe-742 的字段。因此不存在此开关。"))
	require.False(t, unverifiedAbsence.MatchString("本轮没有核实 X-Probe-742 的适用范围。"))
}

func TestSourceVerificationAllowsQualifiedStandardReferenceWithoutInstalledVersion(t *testing.T) {
	version := "7.0.29.2"
	m := catalog.Module{ModuleID: "rms", RepositoryRef: "rms", CommitSHA: strings.Repeat("a", 40)}
	product := catalog.Product{ID: "nsag", Enabled: true, Versions: []catalog.Version{{ID: "release", Version: version, Status: "released", Modules: []catalog.Module{m}}}, Resources: []catalog.Resource{{Kind: "repository", Ref: "rms", Scope: catalog.Scope{All: true}}}}
	site := catalog.Observations{{ProductID: "nsag", Role: "current", ObjectRef: "device", Source: "message"}}
	site.Annotate([]catalog.Product{product})
	reads := 0
	cfg := Config{Products: []catalog.Product{product}, ReadSource: func(context.Context, catalog.Module, string) ([]source.Location, error) { return nil, nil }, ReadSourceContext: func(_ context.Context, module catalog.Module, query string) ([]source.ContextLocation, error) {
		reads++
		require.Equal(t, m, module)
		if query != "maxFileSize" {
			return nil, nil
		}
		return []source.ContextLocation{{Location: source.Location{File: "application.yml", Line: 10}, Excerpt: "maxFileSize: 10"}}, nil
	}}
	tools := turnTools{site: site, fieldWorkflow: true, fieldProduct: "nsag", question: "NSAG 上传 maxFileSize 限制", fieldImageReview: true, service: &Service{cfg: cfg}, evidence: map[string]citation{}}
	require.True(t, tools.offerSourceVerification())
	var req mcp.CallToolRequest
	req.Params.Arguments = map[string]any{"module_id": "rms", "query": "maxFileSize 文件太大", "standard_reference": true}
	q := catalog.Selection{ProductID: "nsag", Role: "current", Version: version}
	res, err := tools.verifySource(t.Context(), req, product, q)
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Equal(t, 2, reads)
	require.Empty(t, tools.site[0].Version)
	for id, c := range tools.evidence {
		require.True(t, c.standardReference)
		require.Equal(t, version, c.item.ApplicableTo)
		item := codex.AnswerItem{Text: "上传限制为 10。", EvidenceIDs: []string{id}}
		require.False(t, tools.qualifiedReference(item))
		note, ok := tools.fieldReferenceNote(item)
		require.True(t, ok)
		require.Contains(t, note, "标准参考版本 7.0.29.2")
		require.Contains(t, note, "现场安装版本及补丁状态以实际为准")
		item.Text = "7.0.29.2 标准版上传限制为 10，现场版本尚未确认。"
		require.True(t, tools.qualifiedReference(item))
		item.Text = "拦截逻辑已在标准参考版本 7.0.29.2 源码核实；截图只显示大版本 7.0，现场小版本未确认。"
		require.True(t, tools.qualifiedReference(item))
		item.Text = "参考版本 7.0.29.2，现场小版本及实际配置值尚未确认。"
		require.True(t, tools.qualifiedReference(item))
		item.Text = "参考版本 7.0.29.2，现场小版本已确认。"
		require.False(t, tools.qualifiedReference(item))
		_, ok = tools.fieldReferenceNote(item)
		require.False(t, ok)
		item.Text = "升级历史显示升级后版本为 7.0.29.2，与本次核对的标准实现版本一致（标准源码不等同于现场配置）。"
		note, ok = tools.fieldReferenceNote(item)
		require.True(t, ok)
		require.Contains(t, note, "标准参考版本 7.0.29.2")
		require.Contains(t, note, "现场安装版本及补丁状态以实际为准")
		item.Text = "升级历史显示现场版本已是 7.0.29.2，现场补丁状态及实际配置尚未核实。"
		note, ok = tools.fieldReferenceNote(item)
		require.True(t, ok)
		require.Contains(t, note, "标准参考版本 7.0.29.2")
		item.Text += "现场补丁版本已确认。"
		_, ok = tools.fieldReferenceNote(item)
		require.False(t, ok)
		item.Text = "标准实现中可以修改对应 Host 配置，先记录原值再发布。"
		note, ok = tools.fieldReferenceNote(item)
		require.True(t, ok)
		require.Contains(t, note, "标准参考版本 7.0.29.2")
	}
	tools.site[0].Version = "7.0.29.3"
	res, err = tools.verifySource(t.Context(), req, product, q)
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Equal(t, 2, reads)
}

func TestReferenceSourceComposesOnlyWithCoveringSeries(t *testing.T) {
	release := retrieval.Evidence{ApplicableTo: "7.0.29.2", ReviewStatus: "source_verified"}
	require.True(t, composableScope(release, retrieval.Evidence{ApplicableTo: "7.0.x", ReviewStatus: "approved"}))
	require.False(t, composableScope(release, retrieval.Evidence{ApplicableTo: "7.1.x", ReviewStatus: "approved"}))
	require.False(t, composableScope(release, retrieval.Evidence{ApplicableTo: "7.0.29.3", ReviewStatus: "source_verified"}))
}

func TestSourceVerificationCanFindFixedRuntimeAlert(t *testing.T) {
	require.Equal(t, "上传的文件超过了最大限制", fixedSourceTerm("上传的文件超过了最大限制：10485760字节"))
	require.Equal(t, "maxFileSize", fixedSourceTerm("maxFileSize"))
	require.Equal(t, "端口:60700", fixedSourceTerm("端口:60700"))
	require.Equal(t, []string{"上传的文件超过了最大限制 文件太大", "上传的文件超过了最大限制", "文件太大"}, referenceSourceTerms("上传的文件超过了最大限制 文件太大"))
}

func TestSourceVerificationFindsLiteralAlertAcrossReleaseModules(t *testing.T) {
	version := "7.0.29.2"
	console := catalog.Module{ModuleID: "console", RepositoryRef: "console", CommitSHA: strings.Repeat("a", 40)}
	dms := catalog.Module{ModuleID: "dms", RepositoryRef: "dms", CommitSHA: strings.Repeat("b", 40)}
	product := catalog.Product{ID: "nsag", Enabled: true, Versions: []catalog.Version{{ID: "r", Version: version, Status: "released", Modules: []catalog.Module{console, dms}}}, Resources: []catalog.Resource{
		{Kind: "repository", Ref: "console", Scope: catalog.Scope{All: true}}, {Kind: "repository", Ref: "dms", Scope: catalog.Scope{All: true}},
	}}
	const alert = "服务日志容量已超过阈值80%"
	question := "NSAG 7.0.29.2 出现" + alert + "，原因是什么？"
	site := catalog.Observe([]catalog.Product{product}, question, "question", 100)
	site.Annotate([]catalog.Product{product})
	var calls []string
	cfg := Config{Products: []catalog.Product{product}, ReadSource: func(context.Context, catalog.Module, string) ([]source.Location, error) { return nil, nil }, ReadSourceContext: func(_ context.Context, m catalog.Module, q string) ([]source.ContextLocation, error) {
		calls = append(calls, m.ModuleID)
		require.Equal(t, alert, q)
		if m.ModuleID == "dms" {
			return []source.ContextLocation{{Location: source.Location{File: "main.go", Line: 12}, Excerpt: alert}}, nil
		}
		return nil, nil
	}}
	tools := turnTools{site: site, question: question, service: &Service{cfg: cfg}, evidence: map[string]citation{}}
	var req mcp.CallToolRequest
	req.Params.Arguments = map[string]any{"query": alert}
	res, err := tools.verifySource(t.Context(), req, product, catalog.Selection{ProductID: "nsag", Role: "current", Version: version})
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Equal(t, []string{"console", "dms"}, calls)
	require.Len(t, tools.evidence, 1)
	for _, c := range tools.evidence {
		require.Equal(t, dms.CommitSHA, c.item.SourceRevision)
		require.Equal(t, "source_verified", c.item.ReviewStatus)
	}
}

func TestSourceVerificationPrefersInterfaceForNamedConfiguration(t *testing.T) {
	version := "7.0.21.14"
	backend := catalog.Module{ModuleID: "gateway", RepositoryRef: "gateway", CommitSHA: strings.Repeat("a", 40)}
	ui := catalog.Module{ModuleID: "console", RepositoryRef: "console", CommitSHA: strings.Repeat("b", 40)}
	product := catalog.Product{ID: "nsag", Enabled: true, Versions: []catalog.Version{{ID: "r", Version: version, Status: "released", Modules: []catalog.Module{backend, ui}}}, Resources: []catalog.Resource{
		{Kind: "repository", Ref: "gateway", Scope: catalog.Scope{All: true}}, {Kind: "repository", Ref: "console", Scope: catalog.Scope{All: true}},
	}}
	question := "NSAG 7.0.21.14 如何配置 X‑Forwarded‑Proto？"
	site := catalog.Observe([]catalog.Product{product}, question, "question", 100)
	site.Annotate([]catalog.Product{product})
	var calls []string
	cfg := Config{Products: []catalog.Product{product}, ReadSource: func(context.Context, catalog.Module, string) ([]source.Location, error) { return nil, nil }, ReadSourceContext: func(_ context.Context, m catalog.Module, q string) ([]source.ContextLocation, error) {
		calls = append(calls, m.ModuleID)
		require.Equal(t, "x_forwarded_proto", q)
		if m.ModuleID == "console" {
			return []source.ContextLocation{{Location: source.Location{File: "HttpReverse.vue", Line: 12}, Excerpt: "<el-form-item label=\"启用x_forwarded_proto\">"}}, nil
		}
		return nil, nil
	}}
	tools := turnTools{site: site, question: question, service: &Service{cfg: cfg}, evidence: map[string]citation{}}
	var req mcp.CallToolRequest
	req.Params.Arguments = map[string]any{"query": "x_forwarded_proto"}
	res, err := tools.verifySource(t.Context(), req, product, catalog.Selection{ProductID: "nsag", Role: "current", Version: version})
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Equal(t, []string{"console", "gateway"}, calls)
	for _, c := range tools.evidence {
		require.Contains(t, c.item.Excerpt, "HttpReverse.vue")
	}
}
