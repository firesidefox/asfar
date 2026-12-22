package aftersales

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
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
		p.Guide, p.Skills, p.GuideDocuments, p.GuideReferences = tools.productGuide(o)
	}
}

func (tools *turnTools) productGuide(o catalog.Observation) (string, []retrieval.SkillInfo, []retrieval.RelatedDocument, []string) {
	engine := tools.service.cfg.Knowledge
	q := tools.knowledgeQuery(o, "answer", "")
	guide, skills := engine.GitWorkflow(q)
	if len(skills) > 0 {
		tools.activity("skill_catalog", "available")
	}
	if guide == "" {
		return guide, skills, nil, nil
	}
	// The product guide was already supplied in this turn. Resolve its
	// visible links with the same publication and scope checks as an explicit
	// reference read, so the model can open the original directly.
	page, err := engine.ReadGitReference(q, "AGENTS.md", 1, retrieval.ReferencePageLines)
	if err != nil {
		return guide, skills, nil, nil
	}
	tools.mu.Lock()
	tools.allowRelatedDocuments(q, page.Documents)
	tools.mu.Unlock()
	return guide, skills, page.Documents, page.Related
}

var referencePreview = regexp.MustCompile(`:[0-9]+(:|$)`)

// Classify only rejected reads. Never log the supplied path, reconstruct a
// filename from a preview, or retry outside the selected publication.
func referencePathFailure(path string, err error) string {
	switch {
	case errors.Is(err, retrieval.ErrLibraryLineTooLong):
		return "line_too_long"
	case strings.TrimSpace(path) == "":
		return "missing"
	case referencePreview.MatchString(path):
		return "preview"
	case !errors.Is(err, retrieval.ErrLibraryFileUnavailable):
		return "invalid_format"
	case strings.Contains(path, "#"):
		return "fragment"
	default:
		return "unavailable"
	}
}

// Reference text supplies terminology and navigation. Only a verified link
// into the same Git publication can grant a read, never a citation.
func (tools *turnTools) productReference(req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	begin := time.Now()
	search := req.Params.Name == "search_product_references"
	path := req.GetString("path", "")
	d := Diagnostic{Stage: "reference_read", Outcome: "unavailable", Origin: "mcp"}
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
	q := tools.knowledgeQuery(o, "answer", "")
	type result struct {
		ReferenceOnly bool `json:"reference_only"`
		retrieval.ReferenceSearch
		NextStart        int                         `json:"next_start,omitempty"`
		Related          []string                    `json:"related_references,omitempty"`
		Documents        []retrieval.RelatedDocument `json:"related_documents,omitempty"`
		Evidence         []retrieval.Evidence        `json:"evidence,omitempty"`
		ParentEvidenceID string                      `json:"parent_evidence_id,omitempty"`
	}
	out := result{ReferenceOnly: true}
	if search {
		// GetString returns its default on a type error. An invalid scope
		// must not silently become a search of the entire product tree.
		if arg, supplied := req.GetArguments()["path"]; supplied {
			if _, ok := arg.(string); !ok {
				d.Outcome = "invalid_path"
				return mcp.NewToolResultError("path 请传一个相对路径字符串。"), nil
			}
		}
		lib, lookupErr := engine.GitReferences(q)
		if lookupErr != nil {
			return mcp.NewToolResultError("该产品或版本没有可用的查证参考"), nil
		}
		out.ReferenceSearch, err = lib.LookupReferences(path, privacy.PublishedText(strings.TrimSpace(req.GetString("query", ""))), 20)
		if errors.Is(err, retrieval.ErrLibraryFileUnavailable) {
			d.Outcome = "invalid_path"
			return mcp.NewToolResultError("该查证路径不可用，请核对本轮返回的相对路径。"), nil
		}
		if err != nil {
			d.Outcome = "invalid_query"
			return mcp.NewToolResultError("请使用有效的检索词。多个备选词用 | 分隔，最多十个。"), nil
		}
	} else {
		start, valid := readStart(req)
		if !valid || start > 100000 {
			d.Outcome = "invalid_start"
			return mcp.NewToolResultError("起始行须为有效正整数"), nil
		}
		page, readErr := engine.ReadGitReference(q, path, start, retrieval.ReferencePageLines)
		if errors.Is(readErr, retrieval.ErrGitReferences) {
			return mcp.NewToolResultError("该产品或版本没有可用的查证参考"), nil
		}
		out.Text, out.NextStart, out.Related, out.Documents = page.Text, page.NextStart, page.Related, page.Documents
		if page.SkillPath != "" {
			d.Stage = "skill_read"
			hash := sha256.Sum256([]byte(page.SkillPath))
			d.Sources = []string{fmt.Sprintf("%x", hash[:8])}
		} else if readErr != nil {
			d.Outcome = "invalid_path"
			tools.activity("reference_path", referencePathFailure(path, readErr))
			if errors.Is(readErr, retrieval.ErrLibraryLineTooLong) {
				return mcp.NewToolResultError("起始行过长，未返回截断内容。请从搜索结果的 locations 选择其他可读位置。"), nil
			}
			return mcp.NewToolResultError("请保持原产品和设备范围，用 locations 的 path 和 start 分别传参。技能用 product_skills 的 path，手册、模块注册表、事实表用 related_references 返回的完整路径，勿附加行号、预览正文或锚点。"), nil
		} else if out.Text != "" {
			d.Stage = "reference_read"
		}
		if len(out.Documents) > 0 {
			tools.mu.Lock()
			tools.allowRelatedDocuments(q, out.Documents)
			tools.mu.Unlock()
		}
		// Some approved Runbooks directly link verified supporting notes. A
		// note can inform an answer only alongside its already read parent;
		// an arbitrary Skill, draft or historical reference stays navigation.
		if strings.Contains(path, "/_素材/") || strings.Contains(path, "/source-material/") {
			tools.mu.Lock()
			var parents []string
			for id, c := range tools.evidence {
				if c.original && c.product == q.ProductID && c.role == q.VersionRole && c.object == q.ObjectRef && approvedNSAGDocument(c.product, &c.item) {
					parents = append(parents, id)
				}
			}
			slices.Sort(parents)
			for _, id := range parents {
				if ev, ok := engine.LinkedSupportingMaterial(q, path, tools.evidence[id].item.DocumentID, start, page); ok {
					tools.retainOriginal(q, &ev)
					citation := tools.evidence[ev.ID]
					citation.parentOriginal = id
					tools.evidence[ev.ID] = citation
					ev.SourceRef = ""
					out.Evidence, out.ParentEvidenceID = []retrieval.Evidence{ev}, id
					out.ReferenceOnly = false
					break
				}
			}
			tools.mu.Unlock()
		}
	}
	d.Outcome = "ok"
	if out.Text == "" {
		d.Outcome = "empty"
	} else if out.MatchMode == "terms" {
		d.Outcome = "terms"
	} else if out.NextStart > 0 {
		d.Outcome = "partial"
	}
	return toolJSON(out)
}
