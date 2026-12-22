// Package retrieval searches an immutable, single-tenant publication snapshot.
// The caller owns tenant selection, authoritative fact checks and replacement of
// the engine when a publication or resource binding changes.
package retrieval

import (
	"encoding/json"

	"github.com/firesidefox/asfar/internal/aftersales/gitlinks"
)

// ProductInfo is the model-visible subset of the product catalog.
type ProductInfo struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
}

type Product struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Aliases  []string  `json:"aliases,omitempty"`
	Enabled  bool      `json:"enabled"`
	Bindings []Binding `json:"bindings"`
}

type Scope struct {
	All     bool     `json:"all,omitempty"`
	Series  []string `json:"series,omitempty"`
	Include []string `json:"include,omitempty"`
	From    string   `json:"from,omitempty"`  // inclusive numeric release
	Until   string   `json:"until,omitempty"` // exclusive numeric release
	Exclude []string `json:"exclude,omitempty"`
}

type Binding struct {
	KBID    string `json:"kb_id"`
	Purpose string `json:"purpose,omitempty"` // answer (default) or identify
	// Replicas use the same publication identity. An absent list selects
	// the default local index or NewWithModels' single embedding model.
	VectorSpaces     []string `json:"vector_spaces,omitempty"`
	EmbeddingModelID string   `json:"embedding_model_id,omitempty"`
	Scope            Scope    `json:"scope"`
	Items            []Item   `json:"items"`
	// Sanitized, non-citable reference files from this Git publication only.
	GitReferences map[string]string `json:"git_references,omitempty"`
	GitCommit     string            `json:"git_commit,omitempty"`
}

func (b Binding) spaces() []string {
	if len(b.VectorSpaces) == 0 {
		return []string{"default"}
	}
	return b.VectorSpaces
}

type Source struct {
	ID       string `json:"id"` // exact document item ID within the same binding
	Revision string `json:"revision"`
}

// WikiPassage maps a reviewed paragraph, not a whole page, to a source
// chunk in the page's complete Sources set. Text must match a unique line.
type WikiPassage struct {
	Ref      string `json:"passage_ref"`
	Text     string `json:"text"`
	SourceID string `json:"source_id"`
}

// Item is a document passage, a Wiki entry or a FAQ entry. An approved
// publication belongs to the binding that contains it. For a FAQ snapshot,
// Title is the standard question, Content the approved answer, and an empty
// negative list must be explicit. A nil list means the metadata was not read.
type Item struct {
	ID         string `json:"id"`
	Kind       string `json:"kind,omitempty"` // document (default), wiki, faq
	DocumentID string `json:"document_id,omitempty"`
	// Only a full Git publication provides these. Original omits overlapping
	// context and table headers inserted by the chunker.
	GitPath    string          `json:"git_path,omitempty"`
	GitPart    int             `json:"git_part,omitempty"`
	GitLinks   []gitlinks.Link `json:"git_links,omitempty"`
	Original   string          `json:"original,omitempty"`
	Title      string          `json:"title"`
	Content    string          `json:"content"`
	Revision   string          `json:"revision"`
	Scope      Scope           `json:"scope"`
	Approved   bool            `json:"approved"`
	Aliases    []string        `json:"aliases,omitempty"`
	Negatives  []string        `json:"negatives"`
	Sources    []Source        `json:"sources,omitempty"` // full Wiki source set
	PassageRef string          `json:"passage_ref,omitempty"`
	SourceID   string          `json:"source_id,omitempty"` // optional Wiki passage → exact source
	Passages   []WikiPassage   `json:"passages,omitempty"`
}

// Query is assembled by the caller. OriginalQuestion is the redacted user
// question, not a model-controlled tool argument. Only pass a confirmed
// version for the requested object and role.
type Query struct {
	ProductID        string   `json:"product_id"`
	Query            string   `json:"query"`
	OriginalQuestion string   `json:"-"`
	AllowedKBs       []string `json:"-"` // nil allows all matching bindings; [] allows none
	RequiredKBs      []string `json:"-"` // platform policy, never model arguments
	Version          string   `json:"version,omitempty"`
	VersionRole      string   `json:"version_role,omitempty"`
	Purpose          string   `json:"purpose,omitempty"`
	ObjectRef        string   `json:"object_ref,omitempty"`
}

// OriginalSpan locates a returned passage in a single authorized, sanitized
// original. Unread text is for checking boundaries only, never for citation.
type OriginalSpan struct {
	Source           string `json:"-"`
	Text             string `json:"-"`
	Start, End, Part int    `json:"-"` // byte range [Start, End), one-based part
}

type Evidence struct {
	ID             string   `json:"evidence_id,omitempty"`
	SourceType     string   `json:"source_type"`
	Title          string   `json:"title"`
	Excerpt        string   `json:"excerpt,omitempty"`
	DocumentID     string   `json:"document_id,omitempty"`
	Readable       bool     `json:"readable,omitempty"`
	MatchStart     int      `json:"match_start,omitempty"`
	SourceRef      string   `json:"source_ref"`
	SourceRevision string   `json:"source_revision"`
	ApplicableTo   string   `json:"applicable_to"`
	ReviewStatus   string   `json:"review_status"`
	MatchedBy      []string `json:"matched_by"`
	PageRef        string   `json:"page_ref,omitempty"`
	PassageRef     string   `json:"passage_ref,omitempty"`
	PublicationRef string   `json:"publication_ref,omitempty"`
	ItemID         string   `json:"item_id,omitempty"`
	IndexRevision  string   `json:"index_revision,omitempty"`
	ContentHash    string   `json:"content_hash,omitempty"`

	OriginalSpan *OriginalSpan `json:"-"`
}

// GroupAudit is for operator diagnostics. Model responses contain only the
// route summaries and sanitized gaps, never provider identifiers or errors.
type GroupAudit struct {
	Route, Space, Status string
	KBIDs                []string
	Required             bool
	ElapsedMS            int64
	Ranks                map[string]int
	Selected             int
}

type Result struct {
	// Scope and route filters can exclude every source before ranking.
	// This is diagnostic only, not a claim that the product has no documents.
	NoEligibleSources bool              `json:"-"`
	Groups            []GroupAudit      `json:"-"`
	Status            string            `json:"status"`
	ProductID         string            `json:"product_id"`
	Version           string            `json:"version"`
	VersionRole       string            `json:"version_role"`
	Routes            map[string]string `json:"routes"`
	Verification      string            `json:"verification"`
	// Ordinary retrieval never mints authoritative fact references. These
	// arrays are empty until the caller has independently verified a claim.
	Facts    []json.RawMessage `json:"facts"`
	MustKeep []Evidence        `json:"must_keep"`
	Rerank   string            `json:"rerank"`
	Evidence []Evidence        `json:"evidence"`
	Leads    []Evidence        `json:"leads"`
	Gaps     []string          `json:"gaps"`
}
