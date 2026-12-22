package publication

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/gitknowledge"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Snapshot is rebuilt from live sources. Include the group and every reviewed
// source revision in the identity, even when the last search had no matches.
type Snapshot struct {
	Products []catalog.Product
	Engine   *retrieval.Engine
	ID       string
}

func Load(ctx context.Context, db *gorm.DB, tenant uint64, group string) (Snapshot, error) {
	var out Snapshot
	if group == "" {
		group = "D"
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		products, err := center.List(ctx, tx, tenant)
		if err != nil {
			return err
		}
		out.Products = products
		var index []retrieval.Product
		for _, p := range products {
			if !p.Enabled {
				continue
			}
			product := retrieval.Product{ID: p.ID, Name: p.Name, Enabled: true, Aliases: p.Aliases}
			for _, r := range p.Resources {
				if r.Kind != "faq" && r.Kind != "document" {
					continue
				}
				s, err := load(ctx, tx, tenant, p, r, true)
				if err != nil {
					return err
				}
				if p.ID == "nsag" && r.Kind == "document" && r.Purpose == "answer" {
					if err := s.attachOriginals(ctx, tx, tenant); err != nil {
						return err
					}
					if tx.Dialector.Name() == "sqlite" {
						release, err := ReadGitRelease(tx, tenant, r.Ref, "")
						if err != nil {
							return err
						}
						s.binding.GitCommit = release.CommitSHA
						s.binding.GitReferences, err = gitknowledge.ReadReferences(ctx, tx, tenant, r.Ref)
						if err != nil {
							return err
						}
					}
				}
				product.Bindings = append(product.Bindings, s.binding)
			}
			index = append(index, product)
		}
		out.ID = digest([]any{tenant, group, products, index})
		out.Engine, err = retrieval.New(index, retrieval.WithGroup(group))
		return err
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return out, err
}

func Register(group *gin.RouterGroup, db *gorm.DB) {
	reviewHandler := handle(func(c *gin.Context, tenant uint64) (any, error) {
		var in request
		if decode(c, &in) != nil {
			return nil, errInvalid
		}
		return edit(c.Request.Context(), db, tenant, c.Param("id"), in, c.Request.Method == "PUT")
	})
	group.POST("/:id/review", reviewHandler)
	group.PUT("/:id/review", reviewHandler)
	var cache Cache
	group.POST("/:id/search", handle(func(c *gin.Context, tenant uint64) (any, error) {
		var in searchInput
		if decode(c, &in) != nil {
			return nil, errInvalid
		}
		snap, result, err := in.search(c, db, &cache, tenant, "")
		if err != nil {
			return nil, err
		}
		return struct {
			retrieval.Result
			Groups     []retrieval.GroupAudit `json:"groups"`
			SnapshotID string                 `json:"snapshot_id"`
		}{result, result.Groups, snap.ID}, nil
	}))
	group.POST("/:id/document", handle(func(c *gin.Context, tenant uint64) (any, error) {
		var in documentInput
		if decode(c, &in) != nil || in.SnapshotID == "" || in.EvidenceID == "" || in.Start < 0 {
			return nil, errInvalid
		}
		snap, result, err := in.search(c, db, &cache, tenant, in.SnapshotID)
		if err != nil {
			return nil, err
		}
		return in.read(c.Request.Context(), snap.Engine, result)
	}))
	group.POST("/:id/compatibility", handle(func(c *gin.Context, tenant uint64) (any, error) {
		var q catalog.Pair
		if decode(c, &q) != nil || q.ProductID != "" && q.ProductID != c.Param("id") || !catalog.ValidRole(q.VersionRole) || !catalog.ValidRole(q.RelatedVersionRole) {
			return nil, errInvalid
		}
		q.ProductID = c.Param("id")
		products, err := center.List(c.Request.Context(), db, tenant)
		if err != nil {
			return nil, err
		}
		if _, ok := catalog.Find(products, q.ProductID); !ok {
			return nil, errInvalid
		}
		return catalog.Check(products, q), nil
	}))
}

func decode(c *gin.Context, target any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil || decoder.Decode(new(any)) != io.EOF {
		return errInvalid
	}
	return nil
}

func handle(run func(*gin.Context, uint64) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := types.TenantIDFromContext(c.Request.Context())
		if !ok || tenant == 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		data, err := run(c, tenant)
		if err == nil {
			c.JSON(200, gin.H{"success": true, "data": data})
			return
		}
		status, message := 500, "暂时无法读取完整的产品资料"
		switch {
		case errors.Is(err, errInvalid):
			status, message = 400, errInvalid.Error()
		case errors.Is(err, errChanged):
			status, message = 409, errChanged.Error()
		case errors.Is(err, gorm.ErrRecordNotFound):
			status, message = 404, "产品或知识库不存在"
		}
		c.JSON(status, gin.H{"success": false, "message": message})
	}
}
