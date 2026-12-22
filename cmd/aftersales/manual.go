package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
)

// attachManual is a private replay experiment. It can read unpublished text
// from the chosen frozen KB, but never marks any passage approved or changes
// what a live channel can deliver.
func attachManual(ctx context.Context, app *aftersales.Config, product, kb string) error {
	tenant := app.Binding.TenantID
	snap, err := publication.Load(ctx, app.ProductDB, tenant, app.TrialGroup)
	if err != nil {
		return err
	}
	p, ok := catalog.Find(snap.Products, product)
	allowed := false
	if ok {
		for _, b := range p.Resources {
			if b.Kind == "document" && b.Ref == kb && b.Purpose == "answer" && b.Scope.Covers("") {
				allowed = true
			}
		}
	}
	if !allowed {
		return errors.New("未找到启用产品绑定的通用手册")
	}
	draft, err := retrieval.ReadDraft(ctx, app.ProductDB, tenant, kb)
	if err != nil {
		return err
	}
	sanitizeManual(draft.Items)
	sum := sha256.New()
	n := 0
	for i := range draft.Items {
		item := &draft.Items[i]
		if item.Kind != "document" || strings.TrimSpace(item.Content) == "" {
			continue
		}
		n++
		sum.Write([]byte(item.Revision))
	}
	if n == 0 {
		return errors.New("未找到可读的手册正文")
	}
	app.Handbook = &aftersales.Handbook{ProductID: product, KBID: kb, Revision: fmt.Sprintf("%x", sum.Sum(nil)), Index: retrieval.NewManualIndex(draft.Items)}
	app.ProductDB = nil
	app.Products, app.Knowledge, app.Snapshot = snap.Products, snap.Engine, snap.ID
	app.Groups = map[string][]string{"room": {product}}
	return nil
}

// ReadDraft orders paragraphs by document and chunk index. If redacting a
// whole document differs from redacting each chunk separately, a value may
// straddle the boundary. Omit that document rather than expose fragments.
func sanitizeManual(items []retrieval.Item) {
	for i := 0; i < len(items); {
		j := i + 1
		for j < len(items) && items[j].DocumentID == items[i].DocumentID {
			j++
		}
		group := items[i:j]
		var raw, cleaned strings.Builder
		for k := range group {
			item := &group[k]
			raw.WriteString(item.Content)
			item.Title = privacy.ManualText(item.Title)
			item.Content = privacy.ManualText(item.Content)
			cleaned.WriteString(item.Content)
		}
		if len(group) > 1 && privacy.ManualText(raw.String()) != cleaned.String() {
			for k := range group {
				group[k].Content = ""
			}
		}
		i = j
	}
}
