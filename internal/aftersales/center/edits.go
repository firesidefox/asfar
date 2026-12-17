package center

import (
	"slices"

	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
)

// Run before Normalize assigns UUIDs. A non-empty child ID must already
// belong to this product, and removal is represented by a status change.
func checkChildren(old, next *catalog.Product) error {
	releases := map[string]catalog.Version{}
	for _, v := range old.Versions {
		releases[v.ID] = v
	}
	for _, v := range next.Versions {
		if v.ID == "" {
			continue
		}
		prior, ok := releases[v.ID]
		if !ok {
			return invalid("版本标识重复或不属于此产品")
		}
		delete(releases, v.ID)
		if prior.Status == "draft" {
			continue
		}
		if v.Status == "" || v.Status == "draft" || v.Version != prior.Version || v.Branch != prior.Branch || v.Model != prior.Model || v.Build != prior.Build {
			return invalid("已发布版本不可更换标识或退回草稿，请另建版本")
		}
		for _, pin := range prior.Modules {
			if !slices.Contains(v.Modules, pin) {
				return invalid("不能替换或删除已发布模块的源码快照")
			}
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
