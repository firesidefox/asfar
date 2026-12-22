package aftersales

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/mark3labs/mcp-go/mcp"
)

// Resolve the product binding again, never fall back to a same-named
// local mirror after an online repository has been configured.
func (tools *turnTools) readProductSource(ctx context.Context, product catalog.Product, m catalog.Module, query string) ([]source.Location, error) {
	cfg := tools.service.cfg
	for _, r := range product.Resources {
		if r.Kind != "repository" || r.SourceDisabled || r.Ref != m.RepositoryRef {
			continue
		}
		if r.GitURL != "" {
			if cfg.ProductSource == nil {
				return nil, catalog.ErrSource
			}
			sha, hits, err := cfg.ProductSource(ctx, product.ID, r, m, query)
			if (err == nil || errors.Is(err, source.ErrNoSourceFiles)) && !strings.EqualFold(sha, m.CommitSHA) {
				return nil, catalog.ErrSource
			}
			return hits, err
		}
		if cfg.ReadSource != nil {
			return cfg.ReadSource(ctx, m, query)
		}
	}
	return nil, catalog.ErrSource
}

// The same checks govern tool discovery, the product card and actual access.
// Resolve alone can return an empty observation for an unmentioned product.
func (tools *turnTools) sourceRepositories(product catalog.Product) []catalog.Resource {
	if !product.Enabled || tools.service.cfg.ProductSource == nil || !tools.sourceRequested() || !tools.snapshotAllowed(false) || !tools.moduleAllowed(product, "") {
		return nil
	}
	o, err := tools.site.Resolve(catalog.Selection{ProductID: product.ID})
	if err != nil || o.Source == "" || o.Version != "" || slices.ContainsFunc(tools.site, func(v catalog.Observation) bool {
		return v.ProductID == product.ID && v.Version != ""
	}) {
		return nil
	}
	var repos []catalog.Resource
	only, limited := tools.repositoryLimit()
	for _, r := range product.Resources {
		if r.Kind == "repository" && !r.SourceDisabled && r.GitURL != "" && r.Scope.Covers("") &&
			(!limited || strings.EqualFold(only, r.Ref)) && tools.branchAllowed(r.GitRef) {
			repos = append(repos, r)
		}
	}
	return repos
}

func (tools *turnTools) queryRepository(ctx context.Context, req mcp.CallToolRequest, product catalog.Product) (*mcp.CallToolResult, error) {
	for key := range req.GetArguments() {
		switch key {
		case "product_id", "repository_ref", "query":
		default:
			return mcp.NewToolResultError("不支持的仓库查询字段"), nil
		}
	}
	ref := req.GetString("repository_ref", "")
	repos := tools.sourceRepositories(product)
	i := slices.IndexFunc(repos, func(r catalog.Resource) bool { return r.Ref == ref })
	if i < 0 {
		return mcp.NewToolResultError("请选择本轮产品可查的仓库"), nil
	}
	query, failure := tools.sourceTerm(req)
	if failure != nil {
		return failure, nil
	}
	sha, locations, err := tools.service.cfg.ProductSource(ctx, product.ID, repos[i], catalog.Module{RepositoryRef: ref}, query)
	sha = strings.ToLower(sha)
	const label = "仓库快照（未关联发布版）"
	subject := strings.ToUpper(product.ID) + " " + label + " · " + ref
	if !source.ValidCommit(sha) || tools.service.current(ctx, tools.turn) != nil || err != nil && !errors.Is(err, source.ErrNoSourceFiles) {
		tools.activity("source", "unavailable")
		return mcp.NewToolResultError("本次未能读取仓库快照"), nil
	}
	if err != nil {
		return tools.emptySource(subject)
	}
	var hits []sourceEvidence
	for _, loc := range locations {
		hits = append(hits, sourceEvidence{Product: product.ID, Version: label, Module: ref, Commit: sha[:12], Scope: "branch", Location: loc})
	}
	return tools.sourceLocations(hits, nil, subject)
}
