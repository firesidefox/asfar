package aftersales

import (
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/mark3labs/mcp-go/mcp"
)

// Supply workflow context only for one unambiguous product. In a mixed
// case, get_product and the reference tools resolve the selected site.
func (tools *turnTools) attachGuide(p *modelInput) {
	engine := tools.service.cfg.Knowledge
	if engine == nil {
		return
	}
	var id string
	for _, o := range p.Site {
		if id != "" && id != o.ProductID {
			return
		}
		id = o.ProductID
	}
	if id == "" && len(p.Defaults) == 1 {
		id = p.Defaults[0]
	}
	if o, err := tools.site.Resolve(catalog.Selection{ProductID: id}); err == nil {
		p.Guide, p.Skills = engine.GitGuide(tools.knowledgeQuery(o, "answer", ""))
	}
}

// Reference text supplies terminology and search directions. It never
// mints a citation, grants a document handle or executes repository files.
func (tools *turnTools) productReference(req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	engine := tools.service.cfg.Knowledge
	o, err := tools.site.Resolve(selection(req, ""))
	if !tools.service.cfg.ComposeGuidance || engine == nil || err != nil {
		return mcp.NewToolResultError("请确认产品、设备和版本范围"), nil
	}
	lib, err := engine.GitReferences(tools.knowledgeQuery(o, "answer", ""))
	if err != nil {
		return mcp.NewToolResultError("该产品或版本没有可用的查证参考"), nil
	}
	path := req.GetString("path", "")
	var body string
	if req.Params.Name == "search_product_references" {
		body, err = lib.SearchFiles(path, privacy.PublishedText(strings.TrimSpace(req.GetString("query", ""))), 20)
	} else {
		body, err = lib.ReadCompleteLines(path, req.GetInt("start", 1), 120)
	}
	if err != nil {
		return mcp.NewToolResultError("请使用本产品参考库中的相对路径和有效行号"), nil
	}
	return toolJSON(map[string]any{"reference_only": true, "text": body})
}
