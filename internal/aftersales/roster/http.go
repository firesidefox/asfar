package roster

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Register is mounted below the authenticated tenant admin group.
func Register(group *gin.RouterGroup, db *gorm.DB) {
	handle := func(ctx *gin.Context) {
		req := ctx.Request
		tenant, ok := types.TenantIDFromContext(req.Context())
		if !ok || tenant == 0 {
			ctx.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "缺少有效租户"})
			return
		}
		var c Calendar
		var err error
		tx := db.WithContext(req.Context())
		if req.Method == http.MethodGet {
			c, err = read(tx, tenant, ctx.Query("channel_id"))
		} else {
			decoder := json.NewDecoder(http.MaxBytesReader(ctx.Writer, req.Body, 2<<20))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&c) != nil || decoder.Decode(new(any)) != io.EOF || c.ChannelID == "" || c.Revision < 0 {
				err = invalid("请提交有效的频道及排班配置，最多 2 MiB")
			} else {
				err = save(tx, tenant, &c)
			}
		}
		if err == nil {
			ctx.JSON(http.StatusOK, gin.H{"success": true, "data": c})
			return
		}
		var input invalid
		code := http.StatusInternalServerError
		msg := err.Error()
		switch {
		case errors.As(err, &input):
			code = http.StatusBadRequest
		case errors.Is(err, errMissing):
			code = http.StatusNotFound
		case errors.Is(err, errConflict):
			code = http.StatusConflict
		default:
			msg = "售后排班暂不可用"
		}
		ctx.JSON(code, gin.H{"success": false, "message": msg})
	}
	group.GET("/roster", handle)
	group.PUT("/roster", handle)
}
