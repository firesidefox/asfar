package publication

import (
	"context"
	"errors"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type GeneratedWiki struct {
	PageID      string `gorm:"primaryKey"`
	Fingerprint string
}

func (GeneratedWiki) TableName() string { return "support_generated_wiki" }
func WikiPageID(topic retrieval.WikiTopic) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("aftersales-wiki/"+topic.Key)).String()
}

// PublishWikiNavigation approves only the navigation page, never a mapping
// claiming that its synthesized wording is original evidence. Source document
// grants and exact revisions are rechecked atomically before publication.
func PublishWikiNavigation(ctx context.Context, db *gorm.DB, tenant uint64, topic retrieval.WikiTopic, title, summary string) error {
	if title == "" || summary == "" || len(topic.Documents) == 0 || topic.Scope.Validate() != nil {
		return errInvalid
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ps, err := center.List(ctx, tx, tenant)
		if err != nil {
			return err
		}
		p, ok := catalog.Find(ps, topic.ProductID)
		if !ok || !p.Enabled {
			return errInvalid
		}
		var binding catalog.Resource
		for _, r := range p.Resources {
			if r.Kind == "document" && r.Purpose == "answer" && r.Ref == topic.KBID {
				binding = r
				break
			}
		}
		if binding.Ref == "" {
			return errInvalid
		}
		old, rev, err := readStamps(ctx, tx, tenant, p.ID, binding)
		if err != nil {
			return err
		}
		id := WikiPageID(topic)
		var existing types.WikiPage
		err = tx.Where("tenant_id=? AND knowledge_base_id=? AND id=?", tenant, topic.KBID, id).Take(&existing).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && existing.LastEditSource != types.WikiEditSourcePipeline {
			return errors.New("Wiki page was edited by an operator")
		}
		var sourceRefs types.StringArray
		var links []string
		sources := map[string]string{}
		for _, d := range topic.Documents {
			sourceRefs = append(sourceRefs, d.ID+"|"+strings.ReplaceAll(d.Title, "|", " "))
			links = append(links, "- "+d.Title)
			for _, s := range d.Sources {
				sources[s.ID] = s.Revision
			}
		}
		page := types.WikiPage{ID: id, TenantID: tenant, KnowledgeBaseID: topic.KBID, Slug: "index/aftersales-" + topic.Key[:24], Title: title, PageType: types.WikiPageTypeIndex, Status: types.WikiPageStatusPublished, Summary: summary, Content: summary + "\n\n关联原文\n" + strings.Join(links, "\n"), SourceRefs: sourceRefs, Version: existing.Version + 1, LastEditSource: types.WikiEditSourcePipeline}
		if existing.ID == "" {
			if err = tx.Create(&page).Error; err != nil {
				return err
			}
		} else {
			if err = tx.Model(&existing).Select("title", "summary", "content", "source_refs", "version", "status", "last_edit_source").Updates(&page).Error; err != nil {
				return err
			}
		}
		sheet, err := load(ctx, tx, tenant, p, binding, true)
		if err != nil {
			return err
		}
		wikiKey := "wiki:" + id
		entry := sheet.entries[wikiKey]
		if entry == nil || len(entry.Sources) != len(sources) {
			return errChanged
		}
		seen := map[string]bool{}
		for _, item := range sheet.binding.Items {
			if revision, ok := sources[item.ID]; ok && item.Kind == "document" && item.Approved && item.Revision == revision && digest(item.Scope) == digest(topic.Scope) {
				seen[item.ID] = true
			}
		}
		if len(seen) != len(sources) {
			return errChanged
		}
		for _, s := range entry.Sources {
			if sources[s.ID] != s.Revision {
				return errChanged
			}
		}
		old[wikiKey] = stamp{selection: selection{ID: wikiKey, Scope: topic.Scope}, Hash: sheet.hashes[wikiKey]}
		if err = saveStamps(ctx, tx, tenant, p.ID, binding, rev, old); err != nil {
			return err
		}
		if err = tx.AutoMigrate(&GeneratedWiki{}); err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&GeneratedWiki{PageID: id, Fingerprint: topic.Fingerprint}).Error
	})
}
