package aftersales

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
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
		p.Guide, p.Skills = tools.productGuide(o)
	}
}

func (tools *turnTools) productGuide(o catalog.Observation) (string, []retrieval.SkillInfo) {
	guide, skills := tools.service.cfg.Knowledge.GitWorkflow(tools.knowledgeQuery(o, "answer", ""))
	if len(skills) > 0 {
		tools.activity("skill_catalog", "available")
	}
	return guide, skills
}

// Reference text supplies terminology and search directions. It never
// mints a citation, grants a document handle or executes repository files.
func (tools *turnTools) productReference(req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	begin := time.Now()
	search := req.Params.Name == "search_product_references"
	path := req.GetString("path", "")
	d := Diagnostic{Stage: "reference_read", Outcome: "unavailable"}
	if search {
		d.Stage = "reference_search"
	} else if strings.HasSuffix(path, "/SKILL.md") {
		// Log unsuccessful attempts without storing an untrusted path.
		d.Stage = "skill_read"
	}
	defer func() { tools.service.observe(tools.turn, begin, d) }()
	engine := tools.service.cfg.Knowledge
	o, err := tools.site.Resolve(selection(req, ""))
	if !tools.service.cfg.ComposeGuidance || engine == nil || err != nil {
		return mcp.NewToolResultError("请确认产品、设备和版本范围"), nil
	}
	lib, err := engine.GitReferences(tools.knowledgeQuery(o, "answer", ""))
	if err != nil {
		return mcp.NewToolResultError("该产品或版本没有可用的查证参考"), nil
	}
	type result struct {
		ReferenceOnly bool                          `json:"reference_only"`
		Text          string                        `json:"text"`
		Locations     []retrieval.ReferenceLocation `json:"locations,omitempty"`
		NextStart     int                           `json:"next_start,omitempty"`
		Related       []string                      `json:"related_references,omitempty"`
	}
	out := result{ReferenceOnly: true}
	if search {
		out.Text, out.Locations, err = lib.SearchReferences(path, privacy.PublishedText(strings.TrimSpace(req.GetString("query", ""))), 20)
	} else {
		start := 1
		if arg, present := req.GetArguments()["start"]; present {
			n, ok := arg.(float64)
			if !ok || n < 1 || n > 100000 || float64(int(n)) != n {
				d.Outcome = "invalid_start"
				return mcp.NewToolResultError("起始行须为有效正整数"), nil
			}
			start = int(n)
		}
		page, readErr := lib.ReadReference(path, start, 120)
		err = readErr
		out.Text, out.NextStart, out.Related = page.Text, page.NextStart, page.Related
		if page.SkillPath != "" {
			d.Stage = "skill_read"
			hash := sha256.Sum256([]byte(page.SkillPath))
			d.Sources = []string{fmt.Sprintf("%x", hash[:8])}
		} else if err != nil {
			d.Outcome = "invalid_path"
		} else if out.Text != "" {
			d.Stage = "reference_read"
		}
	}
	if err != nil {
		return mcp.NewToolResultError("请使用本产品参考库中的相对路径和有效行号"), nil
	}
	d.Outcome = "ok"
	if out.Text == "" {
		d.Outcome = "empty"
	} else if out.NextStart > 0 {
		d.Outcome = "partial"
	}
	return toolJSON(out)
}
