package aftersales

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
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
	query := strings.TrimSpace(req.GetString("query", ""))
	// A compromised tool result must not turn a support chat into a general
	// source search. Limit the literal to the question or its clarifications.
	if query == "" || privacy.Text(query) != query ||
		!strings.Contains(tools.question+"\n"+strings.Join(tools.answers, "\n"), query) {
		return mcp.NewToolResultError("请使用提问中的函数名、错误码或日志原文"), nil
	}
	tools.mu.Lock()
	tools.sourceCalls++
	allowed := tools.sourceCalls <= 4
	tools.mu.Unlock()
	if !allowed {
		return mcp.NewToolResultError("本轮源码查询次数已达上限"), nil
	}
	locations, err := read(ctx, m, query)
	if err != nil || tools.service.current(ctx, tools.turn) != nil {
		return mcp.NewToolResultError("源码不可用"), nil
	}
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if tools.sources == nil {
		tools.sources = make(map[string]sourceEvidence)
	}
	evidence := make([]sourceEvidence, 0, len(locations))
	for _, loc := range locations {
		if !loc.Valid() {
			continue
		}
		e := sourceEvidence{ID: uuid.NewString(), Product: product.ID, Version: q.Version,
			Module: m.ModuleID, Commit: m.CommitSHA[:12], Location: loc}
		tools.sources[e.ID] = e
		evidence = append(evidence, e)
	}
	return toolJSON(map[string]any{"evidence": evidence})
}
