package center

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/firesidefox/asfar/internal/types"
)

var (
	errPullDenied      = errors.New("当前用户或租户无权拉取源码")
	errPullUnavailable = errors.New("源码拉取暂不可用，请检查服务配置和仓库访问权限")
)

// Only the saved binding may select a remote. Reject duplicate and
// case-insensitive keys, which decoding into a struct would silently merge.
func pullRequest(c *gin.Context) (int64, string, error) {
	const malformed = invalid("请只提交有效的产品修订号和仓库标识")
	if c.Request.URL.RawQuery != "" || c.ContentType() != "application/json" {
		return 0, "", malformed
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return 0, "", malformed
	}
	var revision int64
	var ref string
	for range 2 {
		key, err := dec.Token()
		if err != nil {
			return 0, "", malformed
		}
		switch key {
		case "revision":
			if revision != 0 || dec.Decode(&revision) != nil || revision <= 0 {
				return 0, "", malformed
			}
		case "ref":
			if ref != "" || dec.Decode(&ref) != nil || strings.TrimSpace(ref) == "" {
				return 0, "", malformed
			}
		default:
			return 0, "", malformed
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return 0, "", malformed
	}
	return revision, ref, nil
}

func pullSource(db *gorm.DB) func(*gin.Context, uint64) (any, error) {
	return func(c *gin.Context, tenant uint64) (any, error) {
		ctx := c.Request.Context()
		// The shared admin middleware may be in audit-only mode. Fetches
		// use server credentials, so require an actual tenant admin here.
		if _, key := types.TenantAPIKeyScopeFromContext(ctx); key ||
			!types.TenantRoleFromContext(ctx).HasPermission(types.TenantRoleAdmin) ||
			os.Getenv("WEKNORA_SUPPORT_SOURCE_TENANT") != strconv.FormatUint(tenant, 10) {
			return nil, errPullDenied
		}
		revision, ref, err := pullRequest(c)
		if err != nil {
			return nil, err
		}
		items, err := read(db.WithContext(ctx), tenant, c.Param("id"))
		if err != nil {
			return nil, err
		}
		product := items[0]
		if product.Revision != revision {
			return nil, errConflict
		}
		if !product.Enabled {
			return nil, invalid("产品未启用")
		}
		for _, binding := range product.Resources {
			if binding.Kind != "repository" || binding.Ref != ref || binding.SourceDisabled || binding.GitURL == "" || !binding.ValidRepository() {
				continue
			}
			reader, err := source.New(os.Getenv("WEKNORA_SUPPORT_SOURCE_ROOT"))
			if err != nil {
				return nil, errPullUnavailable
			}
			hosts := strings.Split(os.Getenv("WEKNORA_SUPPORT_GIT_HOSTS"), ",")
			result, err := reader.Pull(ctx, tenant, product, binding, hosts)
			if err != nil {
				// Pull returns only operator-facing messages, never git
				// stderr, paths, URLs or process errors.
				return nil, invalid(err.Error())
			}
			return result, nil
		}
		return nil, invalid("未配置可拉取的源码仓库")
	}
}
