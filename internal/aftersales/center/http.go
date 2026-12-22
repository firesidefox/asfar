package center

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/types"
)

// Register attaches the product editor to the caller's authenticated admin group.
func Register(group *gin.RouterGroup, db *gorm.DB) {
	list := func(c *gin.Context, tenant uint64) (any, error) {
		id := c.Param("id")
		items, err := read(db.WithContext(c.Request.Context()), tenant, id)
		if err != nil {
			return nil, err
		}
		if id != "" {
			return items[0], nil
		}
		return items, nil
	}
	edit := func(c *gin.Context, tenant uint64) (any, error) {
		var product catalog.Product
		decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&product) != nil || decoder.Decode(new(any)) != io.EOF {
			return nil, invalid("产品字段不正确或请求超过 1 MiB")
		}
		err := save(c.Request.Context(), db, tenant, c.Param("id"), &product, manualEdit)
		return product, err
	}
	group.GET("", endpoint(list))
	group.GET("/:id", endpoint(list))
	group.POST("", endpoint(edit))
	group.PUT("/:id", endpoint(edit))
	group.POST("/:id/sources/pull", endpoint(pullSource(db)))
}

func endpoint(run func(*gin.Context, uint64) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant, ok := types.TenantIDFromContext(c.Request.Context())
		if !ok || tenant == 0 {
			c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "缺少有效租户"})
			return
		}
		data, err := run(c, tenant)
		if err == nil {
			c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
			return
		}
		var input invalid
		status := http.StatusInternalServerError
		message := err.Error()
		switch {
		case errors.As(err, &input):
			status = http.StatusBadRequest
		case errors.Is(err, errConflict):
			status = http.StatusConflict
		case errors.Is(err, errMissing):
			status = http.StatusNotFound
		case errors.Is(err, errPullDenied):
			status, message = http.StatusForbidden, errPullDenied.Error()
		case errors.Is(err, errPullUnavailable):
			status, message = http.StatusServiceUnavailable, errPullUnavailable.Error()
		default:
			message = "产品中心暂不可用"
		}
		c.JSON(status, gin.H{"success": false, "message": message})
	}
}
