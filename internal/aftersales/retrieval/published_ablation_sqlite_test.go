package retrieval_test

import (
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Explicitly opt in to a local, read-only publication snapshot. Never run
// migrations, open a model configured in the database or call a chat model.
func publishedNSAG(t *testing.T) *retrieval.Engine {
	t.Helper()
	file := os.Getenv("WEKNORA_B10_SQLITE")
	if file == "" {
		t.Skip("set WEKNORA_B10_SQLITE and WEKNORA_B10_TENANT to inspect a local publication")
	}
	require.True(t, filepath.IsAbs(file))
	tenant, err := strconv.ParseUint(os.Getenv("WEKNORA_B10_TENANT"), 10, 64)
	require.NoError(t, err)
	require.NotZero(t, tenant)
	u := url.URL{Scheme: "file", Path: file, RawQuery: "mode=ro&_query_only=1&_busy_timeout=5000"}
	db, err := gorm.Open(sqlite.Open(u.String()), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	var readOnly int
	require.NoError(t, sqlDB.QueryRow("PRAGMA query_only").Scan(&readOnly))
	require.Equal(t, 1, readOnly)
	snapshot, err := publication.Load(t.Context(), db, tenant, "D")
	require.NoError(t, err)
	t.Logf("publication=%s", snapshot.ID[:12])
	return snapshot.Engine
}

func TestPublishedNSAGAblation(t *testing.T) {
	retrieval.CompareNSAGRoutes(t, publishedNSAG(t), os.Getenv("WEKNORA_B10_OLLAMA") == "1")
}

// Run separately from the ten fixed B10 questions. A target must be in one
// returned passage and its readable original. This tests retrieval only;
// e.g. the ping result does not establish a cause or a complete runbook.
func TestPublishedNSAGTechnicalQueries(t *testing.T) {
	e := publishedNSAG(t)
	const portRoles = "NSAG 7.0.28.0 需要先查网关本机管理接口，再从管理页面核对。我记的是 60443 查本机接口、60000 打开管理页面，对吗？管理网关用哪个组件？"
	for _, tc := range []struct {
		name, version, question string
		top                     int
		markers                 []string
	}{
		{"gateway-version", "7.0.21.27", "我在 NSAG 7.0.21.27 上按速查执行 docker exec apisix 和 60000 端口查管理面路由，提示没有 apisix 容器，是不是容器挂了或安装异常？", 1, []string{"Kong", "APISIX", "7.0.28.0", "7.0.28.1", "60000"}},
		{"local-management", "7.0.28.0", portRoles, 5, []string{"本机端口 60000", "API 网关管理端口"}},
		{"management-entry", "7.0.28.0", portRoles, 5, []string{"通配监听端口 60443", "管理 Web/API HTTPS 入口"}},
		{"probe-target", "7.0.29.2", "两台NSAG网关由7.0.29.1升级至7.0.29.2版本后，对后端同一个资源进行网络检测时发现，主机无法ping通，但是备机可ping通", 3, []string{"网络检测", "ping", "后端"}},
		{"diagnostic-switch", "7.0.29.2", "还是这台 NSAG 7.0.29.2，sys 登录，“启用网络诊断工具”已开启，“网络配置”下仍看不到“网络诊断”。同一会话打开网络诊断页面看到了 403。现场先不改配置，我怎么确认是不是权限问题？要截哪些信息给你？", 3, []string{"网络诊断", "启用网络诊断工具"}},
		{"host-publish", "7.0.29.2", "NSAG 7.0.29.2 上只有一个测试资源的验证码出不来。浏览器通过 HTTP 反向代理请求 /captcha.png，返回 200、text/html，直连同一后端能看到图片。我改了自定义 Host，页面说保存成功。这样就生效了吗？", 3, []string{"目标节点是否接收", "后端收到的 Host"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := retrieval.Query{ProductID: "nsag", Version: tc.version, VersionRole: "current", Purpose: "answer", Query: tc.question, OriginalQuestion: tc.question}
			res, err := e.Search(t.Context(), q)
			require.NoError(t, err)
			require.Equal(t, "ok", res.Status)
			match := func(text string) bool {
				for _, term := range tc.markers {
					if !strings.Contains(strings.ToLower(text), strings.ToLower(term)) {
						return false
					}
				}
				return true
			}
			for i, hit := range res.Evidence[:min(tc.top, len(res.Evidence))] {
				if !hit.Readable || !match(hit.Excerpt) {
					continue
				}
				page, err := e.ReadGitDocument(t.Context(), q, hit.DocumentID, hit.MatchStart)
				require.NoError(t, err)
				require.NotEmpty(t, page.Passages)
				if match(page.Passages[0].Excerpt) {
					t.Logf("rank=%d passage=%d", i+1, hit.MatchStart)
					return
				}
			}
			t.Fatalf("no verified passage within top %d", tc.top)
		})
	}
}
