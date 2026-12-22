package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"

	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/semantic"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

func vectorIndex(ctx context.Context, o options, out io.Writer) error {
	if o.path == "" || o.tenant == 0 || o.kb == "" {
		return errors.New("请指定数据库、租户和产品知识库")
	}
	path, err := filepath.Abs(o.path)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=rw"}
	db, err := database.OpenSQLite(u.String(), &gorm.Config{Logger: gormlog.Discard})
	if err != nil {
		return err
	}
	defer database.CloseDB(db)
	if o.enableWorkflowIndexes {
		ps, err := center.List(ctx, db, o.tenant)
		if err != nil {
			return err
		}
		bound := false
		for _, p := range ps {
			if p.Enabled {
				for _, r := range p.Resources {
					if r.Kind == "document" && r.Purpose == "answer" && r.Ref == o.kb {
						bound = true
					}
				}
			}
		}
		if !bound {
			return errors.New("知识库未绑定到启用产品的答复资源")
		}
		var kb types.KnowledgeBase
		if err = db.WithContext(ctx).Where("tenant_id=? AND id=?", o.tenant, o.kb).Take(&kb).Error; err != nil {
			return err
		}
		if kb.Type != types.KnowledgeBaseTypeDocument || kb.EmbeddingModelID == "" {
			return errors.New("配置文档库的 embedding 模型后再启用")
		}
		if _, err := semantic.Resolve(ctx, db, o.tenant, kb.EmbeddingModelID); err != nil {
			return err
		}
		kb.IndexingStrategy.VectorEnabled = true
		kb.IndexingStrategy.KeywordEnabled = true
		kb.IndexingStrategy.WikiEnabled = true
		if err = db.WithContext(ctx).Model(&types.KnowledgeBase{}).Where("tenant_id=? AND id=?", o.tenant, o.kb).Update("indexing_strategy", kb.IndexingStrategy).Error; err != nil {
			return err
		}
	}
	snap, err := publication.Load(ctx, db, o.tenant, "D")
	if err != nil {
		return err
	}
	for _, b := range snap.Engine.SemanticBindings() {
		if b.KBID != o.kb {
			continue
		}
		model, err := semantic.Resolve(ctx, db, o.tenant, b.ModelID)
		if err != nil {
			return err
		}
		stats, err := semantic.Index(ctx, db, o.tenant, b, model, o.vectorLimit, func(p semantic.Progress) { fmt.Fprintf(out, "semantic index ready=%d total=%d\n", p.Ready, p.Total) })
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(stats)
	}
	return errors.New("未找到已启用的语义检索绑定")
}
