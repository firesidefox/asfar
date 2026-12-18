package aftersales

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/clientsource"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/aftersales/source"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
)

type sourceEvidence struct {
	ID      string `json:"evidence_id"`
	Product string `json:"product_id"`
	Version string `json:"version"`
	Module  string `json:"module_id"`
	Commit  string `json:"commit"`
	source.Location
}

func (e sourceEvidence) label() string {
	return fmt.Sprintf("%s %s · %s · 提交 %s · %s 第 %d 行", strings.ToUpper(e.Product), e.Version, e.Module, e.Commit, e.File, e.Line)
}

var sourceRequest = regexp.MustCompile(`(?i)源码|源代码|代码(?:里|中|位置|定位|行号|文件|仓库|路径)|(?:查找|定位|查询|检索)代码|\bsource code\b`)

func (tools *turnTools) sourceRequested() bool {
	return sourceRequest.MatchString(tools.question) || sourceRequest.MatchString(strings.Join(tools.answers, " "))
}

func (tools *turnTools) querySource(ctx context.Context, req mcp.CallToolRequest, product catalog.Product, q catalog.Selection) (*mcp.CallToolResult, error) {
	for k := range req.GetArguments() {
		switch k {
		case "product_id", "version", "version_role", "module_id", "query", "object_ref", "evidence_refs":
		default:
			return mcp.NewToolResultError("不支持的源码查询字段"), nil
		}
	}
	read := tools.service.cfg.ReadSource
	module := req.GetString("module_id", "")
	m, err := tools.site.Source(product, q, module)
	if read == nil || !tools.sourceRequested() || err != nil || q.Version == "" || module == "" {
		return mcp.NewToolResultError("没有可读取的唯一现场源码快照"), nil
	}
	query, failure := tools.sourceTerm(req)
	if failure != nil {
		return failure, nil
	}
	locations, err := read(ctx, m, query)
	if err != nil || tools.service.current(ctx, tools.turn) != nil {
		return mcp.NewToolResultError("源码不可用"), nil
	}
	var hits []sourceEvidence
	for _, loc := range locations {
		hits = append(hits, sourceEvidence{Product: product.ID, Version: q.Version, Module: m.ModuleID, Commit: m.CommitSHA[:12], Location: loc})
	}
	return tools.sourceLocations(hits, nil)
}

func (tools *turnTools) sourceTerm(req mcp.CallToolRequest) (string, *mcp.CallToolResult) {
	query := strings.TrimSpace(req.GetString("query", ""))
	// Restrict both readers to literal terms supplied by the user.
	if query == "" || privacy.Text(query) != query || !strings.Contains(tools.question+"\n"+strings.Join(tools.answers, "\n"), query) {
		return "", mcp.NewToolResultError("请使用提问中的函数名、错误码或日志原文")
	}
	tools.mu.Lock()
	defer tools.mu.Unlock()
	tools.sourceCalls++
	if tools.sourceCalls > 4 {
		return "", mcp.NewToolResultError("本轮源码查询次数已达上限")
	}
	return query, nil
}

func (tools *turnTools) snapshotSource(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	cfg := tools.service.cfg
	o, err := tools.site.Resolve(selection(req, ""))
	if err != nil || !cfg.ComposeGuidance || cfg.Knowledge == nil || !tools.sourceRequested() {
		return mcp.NewToolResultError("请明确要定位源码的产品范围"), nil
	}
	if _, err := cfg.Knowledge.GitReferences(tools.knowledgeQuery(o, "answer", "")); err != nil {
		return mcp.NewToolResultError("没有可用的关联快照"), nil
	}
	read, name := cfg.ClientSource, req.GetString("client", "")
	inventory := cfg.ClientCoverage
	if req.Params.Name == "query_module_source" {
		read, name = cfg.ModuleSource, req.GetString("module", "")
		inventory = cfg.ModuleCoverage
		if o.Version != "" && !strings.Contains(tools.question, "快照") {
			return mcp.NewToolResultError("指定版本请查该发布版登记的模块"), nil
		}
	}
	if read == nil || name == "" || !strings.Contains(strings.ToLower(tools.question+" "+strings.Join(tools.answers, " ")), name) {
		return mcp.NewToolResultError("请明确要定位源码的模块或客户端名称"), nil
	}
	term, failure := tools.sourceTerm(req)
	if failure != nil {
		return failure, nil
	}
	var coverage *clientsource.Coverage
	if inventory != nil {
		info, err := inventory(name)
		if err != nil {
			return mcp.NewToolResultError("未识别该快照范围"), nil
		}
		coverage = &info
		if len(info.Available) == 0 {
			tools.activity("source", "missing_snapshot")
			return tools.sourceLocations(nil, coverage)
		}
	}
	hits, err := read(ctx, name, term)
	if err != nil {
		return mcp.NewToolResultError("未取得该源码快照"), nil
	}
	label := "源码快照（未关联发布版）"
	if coverage != nil && coverage.PrimaryMissing {
		label = "部分组件快照（缺少主仓，未关联发布版）"
	}
	var entries []sourceEvidence
	for _, h := range hits {
		entries = append(entries, sourceEvidence{Product: name, Version: label, Module: h.Repo, Commit: h.Commit, Location: source.Location{File: h.File, Line: h.Line}})
	}
	return tools.sourceLocations(entries, coverage)
}

func (tools *turnTools) sourceLocations(hits []sourceEvidence, coverage *clientsource.Coverage) (*mcp.CallToolResult, error) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if tools.sources == nil {
		tools.sources = make(map[string]sourceEvidence)
	}
	evidence := make([]sourceEvidence, 0, len(hits))
	for _, e := range hits {
		if !e.Location.Valid() {
			continue
		}
		e.ID = uuid.NewString()
		tools.sources[e.ID] = e
		evidence = append(evidence, e)
	}
	return toolJSON(struct {
		Evidence []sourceEvidence       `json:"evidence"`
		Coverage *clientsource.Coverage `json:"coverage,omitempty"`
	}{evidence, coverage})
}
