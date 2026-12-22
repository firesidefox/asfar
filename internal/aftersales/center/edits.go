package center

import (
	"slices"

	"gorm.io/gorm"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
)

// Run before Normalize assigns UUIDs. A non-empty child ID must already
// belong to this product, and removal is represented by a status change.
func checkChildren(old, next *catalog.Product, origin saveOrigin) error {
	releases := map[string]catalog.Version{}
	for _, v := range old.Versions {
		releases[v.ID] = v
	}
	changed := map[string]bool{}
	for i := range next.Versions {
		v := &next.Versions[i]
		// Match Normalize's default before checking the pending release pins.
		if v.Status == "" {
			v.Status = "draft"
		}
		prior, ok := releases[v.ID]
		if v.Status == "active" || v.Status == "retired" {
			for _, pin := range v.Modules {
				if !ok || prior.Status == "draft" || !slices.Contains(prior.Modules, pin) {
					changed[pin.RepositoryRef] = true
				}
			}
		}
		// Only the importer can establish distribution without a date.
		// Editing a previously imported release must preserve that evidence.
		if origin == manualEdit && (v.Status == "active" || v.Status == "retired") &&
			v.ReleasedAt == "" && v.EvidenceRef != "" && v.EvidenceRef == catalog.NSAGIndexRef(v.Version) {
			if !ok || prior.Status == "draft" || prior.ReleasedAt != "" || prior.EvidenceRef != v.EvidenceRef {
				return invalid("手工发布请填写发布日期，只有同步已发布版本时可凭版本索引省略日期")
			}
		}
		if v.ID == "" {
			continue
		}
		if !ok {
			return invalid("版本标识重复或不属于此产品")
		}
		delete(releases, v.ID)
		if prior.Status == "draft" {
			continue
		}
		if v.Status == "draft" || v.Version != prior.Version || v.Branch != prior.Branch || v.Model != prior.Model || v.Build != prior.Build {
			return invalid("已发布版本不可更换标识或退回草稿，请另建版本")
		}
		for _, pin := range prior.Modules {
			if !slices.Contains(v.Modules, pin) {
				return invalid("不能替换或删除已发布模块的源码快照")
			}
		}
	}
	// Do not block an unrelated edit on a legacy label. A new online
	// binding or a new pin must be fetchable together with all prior pins.
	for _, r := range next.Resources {
		if r.Kind != "repository" || r.SourceDisabled || r.GitURL == "" {
			continue
		}
		if !changed[r.Ref] && slices.ContainsFunc(old.Resources, func(prev catalog.Resource) bool {
			return prev.Kind == r.Kind && prev.Ref == r.Ref && !prev.SourceDisabled && prev.GitURL == r.GitURL
		}) {
			continue
		}
		if _, _, err := next.ReleasePins(r.Ref); err != nil {
			return invalid(err.Error())
		}
	}
	records := map[string]bool{}
	for _, r := range old.Compatibilities {
		records[r.ID] = true
	}
	for _, r := range next.Compatibilities {
		if r.ID == "" {
			continue
		}
		if !records[r.ID] {
			return invalid("兼容记录重复或不属于此产品")
		}
		delete(records, r.ID)
	}
	if len(releases) != 0 || len(records) != 0 {
		return invalid("请保留历史记录，使用停止维护或撤回状态")
	}
	return nil
}

func checkPeers(tx *gorm.DB, tenant uint64, p *catalog.Product) error {
	var peers []string
	seen := map[string]bool{}
	for _, r := range p.Compatibilities {
		if !seen[r.RelatedProductID] {
			peers = append(peers, r.RelatedProductID)
			seen[r.RelatedProductID] = true
		}
	}
	if len(peers) == 0 {
		return nil
	}
	var count int64
	if err := tx.Table("support_products").Where("tenant_id=? AND id IN ?", tenant, peers).Count(&count).Error; err != nil {
		return err
	}
	if int(count) != len(peers) {
		return invalid("兼容记录的对端产品不存在")
	}
	return nil
}
