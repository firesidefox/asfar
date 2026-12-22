// Package publication overlays reviewed applicability on live WeKnora
// documents, Wiki pages and FAQs. A fingerprint never authorizes changed text.
package publication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	errInvalid = errors.New("请核对产品、绑定、资料来源和适用范围")
	errChanged = errors.New("资料、产品配置或审核记录已更新，请刷新后重新核对")
)

type request struct {
	KBID        string      `json:"kb_id"`
	Purpose     string      `json:"purpose"`
	Revision    int64       `json:"revision"`
	Fingerprint string      `json:"fingerprint"`
	Items       []selection `json:"items"`
}
type selection struct {
	ID         string          `json:"id"`
	Excerpt    string          `json:"excerpt,omitempty"`
	Scope      retrieval.Scope `json:"scope"`
	SourceID   string          `json:"source_id,omitempty"`
	PassageRef string          `json:"passage_ref,omitempty"`
}
type entry struct {
	selection
	Kind            string             `json:"kind"`
	Title           string             `json:"title"`
	Content         string             `json:"content"`
	Approved        bool               `json:"approved"`
	Changed         bool               `json:"changed"`
	Sources         []retrieval.Source `json:"sources,omitempty"`
	SourceDocuments []string           `json:"source_documents,omitempty"`
	Aliases         []string           `json:"aliases,omitempty"`
	Negatives       []string           `json:"negatives,omitempty"`
}
type review struct {
	Revision    int64    `json:"revision"`
	Fingerprint string   `json:"fingerprint"`
	Items       []*entry `json:"items"`
}
type stamp struct {
	selection
	Hash string `json:"hash"`
}
type sheet struct {
	review
	entries map[string]*entry
	hashes  map[string]string
	binding retrieval.Binding
}

func digest(x any) string {
	b, _ := json.Marshal(x)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func approvalHash(binding catalog.Resource, revisions []string) string {
	return digest([]any{binding, revisions})
}

func key(item retrieval.Item) string {
	if item.Kind == "document" {
		return "document:" + item.DocumentID
	}
	return item.Kind + ":" + item.ID
}

// Revisions already cover every original chunk. For an approved excerpt,
// only a matching chunk can be rendered. Check the redacted text again
// before releasing it, including excerpts containing a redaction marker.
func redact(ctx context.Context, items []retrieval.Item, prior map[string]stamp, publishedOnly bool) error {
	return redactItems(ctx, items, func(item *retrieval.Item) {
		excerpt := prior[key(*item)].Excerpt
		if publishedOnly && item.Kind == "document" && excerpt != "" &&
			!strings.Contains(excerpt, types.RedactedMemoryPlaceholder) && !strings.Contains(item.Content, excerpt) {
			item.Content = ""
		} else {
			item.Content = privacy.Text(item.Content)
		}
		item.Title = privacy.Text(item.Title)
	})
}

func redactItems(ctx context.Context, items []retrieval.Item, apply func(*retrieval.Item)) error {
	workers := min(runtime.GOMAXPROCS(0), 6, 1+len(items)/128)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := w; i < len(items) && ctx.Err() == nil; i += workers {
				apply(&items[i])
			}
		})
	}
	wg.Wait()
	return ctx.Err()
}

func readStamps(ctx context.Context, db *gorm.DB, tenant uint64, productID string, r catalog.Resource) (map[string]stamp, int64, error) {
	var row struct {
		Revision int64
		Body     string
	}
	err := db.WithContext(ctx).Table("support_publication_sets").Where("tenant_id=? AND product_id=? AND kb_id=? AND purpose=?", tenant, productID, r.Ref, r.Purpose).Take(&row).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, 0, err
	}
	prior := map[string]stamp{}
	if row.Body != "" {
		if err = json.Unmarshal([]byte(row.Body), &prior); err != nil {
			return nil, 0, err
		}
	}
	return prior, row.Revision, nil
}

func load(ctx context.Context, db *gorm.DB, tenant uint64, p catalog.Product, r catalog.Resource, publishedOnly bool) (sheet, error) {
	prior, revision, err := readStamps(ctx, db, tenant, p.ID, r)
	if err != nil {
		return sheet{}, err
	}
	var docsToRead []string
	if publishedOnly {
		docsToRead = []string{}
		for id := range prior {
			if docID, ok := strings.CutPrefix(id, "document:"); ok {
				docsToRead = append(docsToRead, docID)
			}
		}
	}
	draft, err := retrieval.ReadDraftForDocuments(ctx, db, tenant, r.Ref, docsToRead)
	if err != nil {
		return sheet{}, err
	}
	draft.Scope, draft.Purpose = r.Scope, r.Purpose
	if err := redact(ctx, draft.Items, prior, publishedOnly); err != nil {
		return sheet{}, err
	}
	s := sheet{review: review{Revision: revision, Items: []*entry{}}, entries: map[string]*entry{}, binding: draft, hashes: map[string]string{}}
	revisions := map[string][]string{}
	for i := range draft.Items {
		item := &draft.Items[i]
		for _, list := range [][]string{item.Aliases, item.Negatives} {
			for j, v := range list {
				list[j] = privacy.Text(v)
			}
		}
		k := key(*item)
		revisions[k] = append(revisions[k], item.Revision)
		e := s.entries[k]
		if e == nil {
			e = &entry{selection: selection{ID: k}, Kind: item.Kind, Title: item.Title, Aliases: item.Aliases, Negatives: item.Negatives, Sources: item.Sources}
			s.entries[k] = e
			s.Items = append(s.Items, e)
		}
		if !publishedOnly {
			if e.Content != "" {
				e.Content += "\n"
			}
			e.Content += item.Content
		}
	}
	docs := map[string]string{}
	for _, item := range draft.Items {
		if item.Kind == "document" {
			docs[item.ID] = key(item)
		}
	}
	for id, e := range s.entries {
		for _, src := range e.Sources {
			if k := docs[src.ID]; k != "" && !slices.Contains(e.SourceDocuments, k) {
				e.SourceDocuments = append(e.SourceDocuments, k)
			}
		}
		hash := approvalHash(r, revisions[id])
		s.hashes[id] = hash
		if old, ok := prior[id]; ok {
			e.Changed = hash != old.Hash
			if !e.Changed {
				e.selection = old.selection
				e.Approved = true
			}
		}
	}
	emitted := map[string]bool{}
	for i := range draft.Items {
		item := &draft.Items[i]
		e := s.entries[key(*item)]
		item.Approved, item.Scope, item.SourceID, item.PassageRef = e.Approved, e.Scope, e.SourceID, e.PassageRef
		if publishedOnly && e.Excerpt != "" {
			// Never expose adjacent paragraphs or a second overlapping chunk.
			item.Approved = e.Approved && !emitted[e.ID] && strings.Contains(item.Content, e.Excerpt)
			if item.Approved {
				item.Content = e.Excerpt
				emitted[e.ID] = true
			} else {
				item.Content = ""
			}
		}
	}
	if publishedOnly {
		s.binding.Items = slices.DeleteFunc(s.binding.Items, func(i retrieval.Item) bool {
			return i.Kind == "document" && !i.Approved
		})
	}
	s.Fingerprint = digest([]any{tenant, p.ID, p.Revision, r, s.hashes})
	return s, nil
}

func (s sheet) approvals(items []selection) (map[string]stamp, error) {
	if items == nil {
		return nil, errInvalid
	}
	out := map[string]stamp{}
	for _, choice := range items {
		e := s.entries[choice.ID]
		if e == nil || choice.Scope.Validate() != nil || out[choice.ID].Hash != "" {
			return nil, errInvalid
		}
		if choice.Excerpt != "" {
			if e.Kind != "document" || strings.TrimSpace(choice.Excerpt) == "" || len(choice.Excerpt) > 4096 ||
				!slices.ContainsFunc(s.binding.Items, func(i retrieval.Item) bool {
					return key(i) == choice.ID && strings.Contains(i.Content, choice.Excerpt)
				}) {
				return nil, errInvalid
			}
		}
		if choice.SourceID != "" || choice.PassageRef != "" {
			if e.Kind != "wiki" || len(e.Sources) != 1 || strings.ContainsAny(strings.TrimSpace(e.Content), "\n\r") || strings.TrimSpace(choice.PassageRef) == "" || len(choice.PassageRef) > 128 ||
				!slices.ContainsFunc(e.Sources, func(src retrieval.Source) bool { return src.ID == choice.SourceID }) {
				return nil, errInvalid
			}
		}
		out[choice.ID] = stamp{choice, s.hashes[choice.ID]}
	}
	// Wiki approval never independently approves its source documents.
	for _, item := range s.binding.Items {
		if item.Kind != "wiki" || out[key(item)].Hash == "" {
			continue
		}
		for _, source := range item.Sources {
			if !slices.ContainsFunc(s.binding.Items, func(doc retrieval.Item) bool {
				return doc.Kind == "document" && doc.ID == source.ID && out[key(doc)].Hash != ""
			}) {
				return nil, errInvalid
			}
		}
	}
	return out, nil
}

// PublishReviewedDocuments initializes a publication for an explicit, pre-reviewed
// set of documents in a new KB. It cannot replace a review or include extra items.
func PublishReviewedDocuments(ctx context.Context, db *gorm.DB, productID string, binding catalog.Resource, documentIDs []string) error {
	tenant, ok := types.TenantIDFromContext(ctx)
	if !ok || tenant == 0 || len(documentIDs) == 0 || binding.Kind != types.KnowledgeBaseTypeDocument {
		return errInvalid
	}
	in := request{KBID: binding.Ref, Purpose: binding.Purpose}
	current, err := edit(ctx, db, tenant, productID, in, false)
	if err != nil {
		return err
	}
	if current.Revision != 0 || len(current.Items) != len(documentIDs) {
		return errChanged
	}
	in.Fingerprint = current.Fingerprint
	for _, id := range documentIDs {
		in.Items = append(in.Items, selection{ID: "document:" + id, Scope: binding.Scope})
	}
	_, err = edit(ctx, db, tenant, productID, in, true)
	return err
}

func saveStamps(ctx context.Context, tx *gorm.DB, tenant uint64, id string, r catalog.Resource, revision int64, stamps map[string]stamp) error {
	body, err := json.Marshal(stamps)
	if err != nil {
		return err
	}
	actor, _ := types.UserIDFromContext(ctx)
	w := tx.Exec(`INSERT INTO support_publication_sets(tenant_id,product_id,kb_id,purpose,revision,body,reviewed_by,reviewed_ms)
 VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(tenant_id,product_id,kb_id,purpose)
 DO UPDATE SET revision=excluded.revision,body=excluded.body,reviewed_by=excluded.reviewed_by,reviewed_ms=excluded.reviewed_ms
 WHERE support_publication_sets.revision=?`, tenant, id, r.Ref, r.Purpose, revision+1, string(body), actor, time.Now().UnixMilli(), revision)
	if w.Error != nil {
		return w.Error
	}
	if w.RowsAffected != 1 {
		return errChanged
	}
	return nil
}

func edit(ctx context.Context, db *gorm.DB, tenant uint64, id string, in request, write bool) (review, error) {
	var result review
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if write {
			var head struct{ ID string }
			if err := tx.Table("support_products").Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("tenant_id=? AND id=?", tenant, id).Take(&head).Error; err != nil {
				return err
			}
		}
		products, err := center.List(ctx, tx, tenant)
		if err != nil {
			return err
		}
		for _, p := range products {
			if p.ID != id {
				continue
			}
			for _, r := range p.Resources {
				if r.Ref != in.KBID || r.Purpose != in.Purpose || r.Kind != "document" && r.Kind != "faq" {
					continue
				}
				s, err := load(ctx, tx, tenant, p, r, false)
				if err != nil {
					return err
				}
				result = s.review
				if !write {
					return nil
				}
				if s.Fingerprint != in.Fingerprint || s.Revision != in.Revision {
					return errChanged
				}
				stamps, err := s.approvals(in.Items)
				if err != nil {
					return err
				}
				if err := saveStamps(ctx, tx, tenant, id, r, in.Revision, stamps); err != nil {
					return err
				}
				result.Revision++
				for _, e := range result.Items {
					st, ok := stamps[e.ID]
					e.Approved = ok
					e.Changed = false
					e.selection = selection{ID: e.ID}
					if ok {
						e.selection = st.selection
					}
				}
				return nil
			}
		}
		return errInvalid
	})
	return result, err
}
