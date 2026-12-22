package publication

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type searchInput struct {
	retrieval.Query
	Group    string `json:"group"`
	Original string `json:"original"`
}

func (in *searchInput) search(c *gin.Context, db *gorm.DB, cache *Cache, tenant uint64, expected string) (Snapshot, retrieval.Result, error) {
	if in.ProductID != "" && in.ProductID != c.Param("id") || len(in.Query.Query) > 4096 || len(in.Original) > 4096 || strings.TrimSpace(in.Query.Query) == "" ||
		(in.Group != "" && (len(in.Group) != 1 || !strings.Contains("ABCD", in.Group))) {
		return Snapshot{}, retrieval.Result{}, errInvalid
	}
	in.ProductID = c.Param("id")
	in.Purpose = cmp.Or(in.Purpose, "answer")
	in.VersionRole = cmp.Or(in.VersionRole, "current")
	if in.ProductID == "nsag" && in.Purpose == "answer" {
		in.Query.Query = privacy.PublishedText(in.Query.Query)
	} else {
		in.Query.Query = privacy.Text(in.Query.Query)
	}
	in.OriginalQuestion = cmp.Or(privacy.Text(in.Original), in.Query.Query)
	ctx := c.Request.Context()
	snap, err := cache.Load(ctx, db, tenant, cmp.Or(in.Group, "D"))
	if err != nil {
		return Snapshot{}, retrieval.Result{}, err
	}
	if expected != "" && expected != snap.ID {
		return Snapshot{}, retrieval.Result{}, errChanged
	}
	result, err := snap.Engine.Search(ctx, in.Query)
	if err != nil {
		return Snapshot{}, retrieval.Result{}, errInvalid
	}
	return snap, result, nil
}

type documentInput struct {
	searchInput
	SnapshotID string `json:"snapshot_id"`
	EvidenceID string `json:"evidence_id"`
	RelatedID  string `json:"related_document_id"`
	Start      int    `json:"start"`
}

type passage struct {
	Start int    `json:"start"`
	Text  string `json:"text"`
}

type preview struct {
	Title    string                      `json:"title"`
	Passages []passage                   `json:"passages"`
	Sections []retrieval.DocumentSection `json:"section_links,omitempty"`
	Related  []retrieval.RelatedDocument `json:"related_documents,omitempty"`
	Next     int                         `json:"next_start,omitempty"`
}

// Resolve the hit again in the same publication and scope. A document ID
// alone cannot open an original. Only direct approved links are navigable.
func (in documentInput) read(ctx context.Context, engine *retrieval.Engine, result retrieval.Result) (preview, error) {
	var hit retrieval.Evidence
	for _, items := range [][]retrieval.Evidence{result.Evidence, result.Leads} {
		for _, item := range items {
			if item.ID == in.EvidenceID && item.Readable {
				hit = item
				break
			}
		}
	}
	if hit.DocumentID == "" {
		return preview{}, errInvalid
	}
	start := cmp.Or(in.Start, hit.MatchStart)
	id := hit.DocumentID
	if in.RelatedID != "" {
		root, err := engine.ReadGitDocument(ctx, in.Query, id, hit.MatchStart)
		if err != nil {
			return preview{}, errInvalid
		}
		n := slices.IndexFunc(root.Related, func(link retrieval.RelatedDocument) bool { return link.DocumentID == in.RelatedID })
		if n < 0 {
			return preview{}, errInvalid
		}
		id = in.RelatedID
		start = cmp.Or(in.Start, root.Related[n].Start, 1)
	}
	page, err := engine.ReadGitDocument(ctx, in.Query, id, start)
	if err != nil {
		return preview{}, errInvalid
	}
	out := preview{Title: page.Title, Next: page.Next, Sections: page.Sections}
	if in.RelatedID == "" {
		out.Related = page.Related
	}
	for _, p := range page.Passages {
		out.Passages = append(out.Passages, passage{p.MatchStart, p.Excerpt})
	}
	return out, nil
}
