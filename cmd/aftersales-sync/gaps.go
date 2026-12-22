package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/database"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

func maintainGaps(ctx context.Context, o options) error {
	if o.path == "" || o.tenant == 0 {
		return errors.New("请指定 -db 和 -tenant")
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
	if err := db.AutoMigrate(&aftersales.KnowledgeGap{}); err != nil {
		return err
	}
	if o.resolveGap != "" {
		return aftersales.ResolveKnowledgeGap(ctx, db, o.tenant, o.resolveGap, o.resolutionPath, o.evaluationRef)
	}
	var rows []aftersales.KnowledgeGap
	if err := db.WithContext(ctx).Where("tenant_id=? AND status='open'", o.tenant).Order("updated_at desc").Find(&rows).Error; err != nil {
		return err
	}
	return json.NewEncoder(o.out).Encode(rows)
}
