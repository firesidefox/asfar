package aftersales

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/clientkb"
	"github.com/stretchr/testify/require"
)

// This audit compares the merged window with independent reads in the
// installed snapshot. A keyword match is not a correctness judgment.
func TestClientTopicCoverage(t *testing.T) {
	path := os.Getenv("WEKNORA_CLIENTKB_TEST_DB")
	if path == "" {
		t.Skip("set WEKNORA_CLIENTKB_TEST_DB to inspect client coverage")
	}
	store, err := clientkb.Open(path)
	require.NoError(t, err)
	defer store.Close()
	clients := []string{"oneconnect", "sslclient", "sslproxy", "scp", "tbsg"}
	queries := []string{
		"认证 失败", "日志 路径", "安装 失败", "连接 失败", "连接 状态", "日志", "证书", "访问 失败", "日志 文件",
		"客户端版本", "启动 失败", "连接 超时", "登录 失败", "服务 状态", "握手 失败", "登录", "安装", "证书 验证", "授权", "隧道", "DNS",
	}
	var pages, topics, pairs, matched, visible int
	for _, q := range queries {
		pattern := regexp.MustCompile("(?i)" + strings.Join(strings.Fields(q), `[^\n|]*?`))
		type pageKey struct {
			id    string
			start int
		}
		scoped := make(map[string]map[pageKey]bool)
		covered := map[string]bool{}
		for _, c := range clients {
			hits, err := store.Search(t.Context(), c, q, 8)
			require.NoError(t, err)
			scoped[c] = map[pageKey]bool{}
			for _, h := range hits {
				require.Equal(t, c, h.Product)
				if !clientGuidance(h) || h.MatchStart == 0 {
					continue
				}
				page, err := store.Read(t.Context(), c, h.ID, h.MatchStart)
				require.NoError(t, err)
				require.True(t, clientGuidance(page.Hit))
				ok := pattern.MatchString(h.Excerpt) && pattern.MatchString(page.Text)
				scoped[c][pageKey{h.ID, h.MatchStart}] = ok
				covered[c] = covered[c] || ok
			}
			if len(scoped[c]) != 0 {
				pages++
			}
			if covered[c] {
				topics++
			}
		}
		for i, a := range clients {
			for _, b := range clients[i+1:] {
				if len(scoped[a]) == 0 || len(scoped[b]) == 0 {
					continue
				}
				pairs++
				hits, err := searchClientScope(t.Context(), store, []string{a, b}, q)
				require.NoError(t, err)
				require.LessOrEqual(t, len(hits), 8)
				shown := map[string]bool{}
				for _, h := range hits {
					require.Contains(t, []string{a, b}, h.Product)
					if ok, found := scoped[h.Product][pageKey{h.ID, h.MatchStart}]; found {
						shown[h.Product] = shown[h.Product] || ok
					}
				}
				require.Len(t, shown, 2, "%s %s %s", a, b, q)
				if covered[a] && covered[b] {
					matched++
					if shown[a] && shown[b] {
						visible++
					} else {
						t.Errorf("lost a topic page in %s %s %s", a, b, q)
					}
				}
			}
		}
	}
	require.Positive(t, matched, "snapshot has no comparative topic pages")
	t.Logf("snapshot=%.12s pages=%d topics=%d pairs=%d both_topics=%d visible=%d", store.Revision(), pages, topics, pairs, matched, visible)
}
