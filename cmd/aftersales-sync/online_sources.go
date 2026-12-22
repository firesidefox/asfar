package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/firesidefox/asfar/internal/database"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

type onlineSourceReport struct {
	ProductID       string `json:"product_id"`
	Ref             string `json:"ref,omitempty"`
	Status          string `json:"status"`
	VerifiedModules int    `json:"verified_modules,omitempty"`
}

func pullOnline(ctx context.Context, products []catalog.Product, pull func(context.Context, catalog.Product, catalog.Resource) (source.PullResult, error)) []onlineSourceReport {
	reports := []onlineSourceReport{}
	for _, p := range products {
		if !p.Enabled {
			continue
		}
		configured := false
		for _, r := range p.Resources {
			if r.Kind != "repository" || r.SourceDisabled || r.GitURL == "" || !r.ValidRepository() {
				continue
			}
			configured = true
			result, err := pull(ctx, p, r)
			report := onlineSourceReport{ProductID: p.ID, Ref: r.Ref, Status: "ready", VerifiedModules: result.VerifiedModules}
			if err != nil {
				report.Status = "failed"
			}
			reports = append(reports, report)
		}
		if !configured {
			reports = append(reports, onlineSourceReport{ProductID: p.ID, Status: "not_configured"})
		}
	}
	return reports
}

func pullConfiguredSources(ctx context.Context, o options, out io.Writer) error {
	if o.path == "" || o.tenant == 0 || !filepath.IsAbs(o.root) || strings.TrimSpace(o.onlineHosts) == "" {
		return errors.New("拉取已配置源码需指定数据库、租户、镜像根目录和允许的 Git 主机")
	}
	path, err := filepath.Abs(o.path)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	db, err := gorm.Open(sqlite.Open(database.BuildSQLiteReadDSN(u.String())), &gorm.Config{Logger: gormlog.Discard})
	if err != nil {
		return err
	}
	defer database.CloseDB(db)
	products, err := center.List(ctx, db, o.tenant)
	if err != nil {
		return err
	}
	hosts := strings.Split(o.onlineHosts, ",")
	var reader *source.Reader
	reports := pullOnline(ctx, products, func(ctx context.Context, p catalog.Product, r catalog.Resource) (source.PullResult, error) {
		if reader == nil {
			root := filepath.Join(o.root, "sources")
			if err := os.MkdirAll(root, 0700); err != nil {
				return source.PullResult{}, err
			}
			var err error
			reader, err = source.New(root)
			if err != nil {
				return source.PullResult{}, err
			}
		}
		return reader.Pull(ctx, o.tenant, p, r, hosts)
	})
	return json.NewEncoder(out).Encode(reports)
}
