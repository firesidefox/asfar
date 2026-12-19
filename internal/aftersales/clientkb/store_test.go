package clientkb_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/clientkb"
	"github.com/stretchr/testify/require"
)

func fixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tmp-20261218-client.sqlite")
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	_, err = db.Exec("CREATE TABLE entries (id TEXT PRIMARY KEY, product TEXT, kind TEXT, title TEXT, body TEXT)")
	require.NoError(t, err)
	for _, row := range [][5]string{
		{"aaaaaaaaaaaaaaaaaaaaaaaa", "sslclient", "support", "Windows 状态服务", "检查 StatusService 服务状态。" + strings.Repeat("核对日志。", 480)},
		{"bbbbbbbbbbbbbbbbbbbbbbbb", "sslclient", "card", "StatusService", "实现观察仅作线索"},
		{"cccccccccccccccccccccccc", "tbsg", "support", "StatusService", "区分平台"},
		{"dddddddddddddddddddddddd", "sslclient", "history", "历史线索", "StatusService 历史记录"},
		{"eeeeeeeeeeeeeeeeeeeeeeee", "sslclient", "catalog", "产品范围", "Windows 已发布平台"},
		{"ffffffffffffffffffffffff", "scp", "support", "安装手册", "连接示例 ERR_DEMO_36_EXTRA。\n" +
			"https://fixture.invalid/invisiblemarker" + strings.Repeat("a", 1800) + "\n" +
			strings.Repeat("核对日志。", 660) + "连接 ERR_DEMO_36，检查客户端状态。" + strings.Repeat("后续检查。", 350)},
		{"111111111111111111111111", "oneconnect", "support", "安装手册", strings.Repeat("检查", 800) + "ERR_AT_BOUNDARY"},
	} {
		_, err = db.Exec("INSERT INTO entries VALUES(?,?,?,?,?)", row[0], row[1], row[2], row[3], row[4])
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())
	require.NoError(t, os.Chmod(path, 0400))
	return path
}

func TestClientMatchPageUsesVisibleText(t *testing.T) {
	store, err := clientkb.Open(fixture(t))
	require.NoError(t, err)
	defer store.Close()
	// The first page contains a generic word and a different, longer code.
	// Removing the URL moves the matching code from page four to page three.
	for _, query := range []string{"连接 err_demo_36", "连接检查 ERR_DEMO_36", "ERR_DEMO_36"} {
		hits, err := store.Search(t.Context(), "scp", query, 1)
		require.NoError(t, err)
		require.Len(t, hits, 1)
		hit := hits[0]
		require.True(t, strings.Contains(hit.Excerpt, "连接 ERR_DEMO_36，检查客户端状态。"))
		require.Equal(t, 3, hit.MatchStart)
		page, err := store.Read(t.Context(), hit.Product, hit.ID, hit.MatchStart)
		require.NoError(t, err)
		require.True(t, strings.Contains(page.Text, hit.Excerpt))
		require.Equal(t, 4, page.Next)
		tail, err := store.Read(t.Context(), hit.Product, hit.ID, page.Next)
		require.NoError(t, err)
		require.Zero(t, tail.Next)
	}
	hits, err := store.Search(t.Context(), "scp", "安装手册", 1)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Zero(t, hits[0].MatchStart)
	require.False(t, strings.Contains(hits[0].Excerpt, "invisiblemarker"))
	hits, err = store.Search(t.Context(), "scp", "invisiblemarker", 1)
	require.NoError(t, err)
	require.Zero(t, len(hits))
}

func TestClientMatchPageBoundaryAndUnavailableSource(t *testing.T) {
	store, err := clientkb.Open(fixture(t))
	require.NoError(t, err)
	defer store.Close()
	hits, err := store.Search(t.Context(), "oneconnect", "ERR_AT_BOUNDARY", 1)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	hit := hits[0]
	require.Equal(t, 2, hit.MatchStart)
	page, err := store.Read(t.Context(), hit.Product, hit.ID, hit.MatchStart)
	require.NoError(t, err)
	require.Equal(t, "ERR_AT_BOUNDARY", page.Text)
	require.NoError(t, store.Close())
	_, err = store.Read(t.Context(), hit.Product, hit.ID, hit.MatchStart)
	require.Error(t, err)
}

func TestSearchAndRead(t *testing.T) {
	path := fixture(t)
	store, err := clientkb.Open(path)
	require.NoError(t, err)
	defer store.Close()
	require.NotEmpty(t, store.Revision())
	hits, err := store.Search(t.Context(), "sslclient", "statusservice", 10)
	require.NoError(t, err)
	require.Len(t, hits, 3)
	require.True(t, hits[0].Answerable)
	require.False(t, hits[1].Answerable)
	require.False(t, hits[2].Answerable)
	require.Contains(t, hits[0].Excerpt, "StatusService")
	hit := hits[0]
	page, err := store.Read(t.Context(), hit.Product, hit.ID, 1)
	require.NoError(t, err)
	require.Equal(t, 2, page.Next)
	tail, err := store.Read(t.Context(), hit.Product, hit.ID, page.Next)
	require.NoError(t, err)
	require.Zero(t, tail.Next)
	require.Equal(t, "检查 StatusService 服务状态。"+strings.Repeat("核对日志。", 480), page.Text+tail.Text)
	_, err = store.Read(t.Context(), "tbsg", hit.ID, 1)
	require.Error(t, err)
	_, err = store.Read(t.Context(), "sslclient", hit.ID, 3)
	require.Error(t, err)
	hits, err = store.Search(t.Context(), "", "StatusService", 10)
	require.NoError(t, err)
	require.Len(t, hits, 4)
}

func TestPrivateSnapshotOnly(t *testing.T) {
	path := fixture(t)
	link := filepath.Join(filepath.Dir(path), "tmp-20261218-client-link.sqlite")
	require.NoError(t, os.Symlink(path, link))
	_, err := clientkb.Open(link)
	require.Error(t, err)
	store, err := clientkb.Open(path)
	require.NoError(t, err)
	defer store.Close()
	_, err = store.Search(t.Context(), "nsag", "Windows", 5)
	require.Error(t, err)
	_, err = store.Search(t.Context(), "sslclient", "Windows", 21)
	require.Error(t, err)
	_, err = store.Read(t.Context(), "", "aaaaaaaaaaaaaaaaaaaaaaaa", 1)
	require.Error(t, err)
	_, err = store.Read(t.Context(), "sslclient", "../outside", 1)
	require.Error(t, err)
	require.NoError(t, os.Chmod(path, 0644))
	_, err = clientkb.Open(path)
	require.Error(t, err)
}

func TestOfflineClientSnapshot(t *testing.T) {
	path := os.Getenv("WEKNORA_CLIENTKB_TEST_DB")
	if path == "" {
		t.Skip("optional local client knowledge snapshot")
	}
	store, err := clientkb.Open(path)
	require.NoError(t, err)
	defer store.Close()
	for product, query := range map[string]string{
		"oneconnect": "PKIService 安装目录为空",
		"sslclient":  "StatusService 服务异常",
		"sslproxy":   "Linux 连接握手",
		"tbsg":       "Linux 驱动协议与USBKey预置",
		"scp":        "日志查询与服务证据",
	} {
		t.Run(product, func(t *testing.T) {
			hits, err := store.Search(t.Context(), product, query, 8)
			require.NoError(t, err)
			require.NotEmpty(t, hits)
			require.True(t, hits[0].Answerable)
			require.Equal(t, "support", hits[0].Kind)
			later := 0
			for _, hit := range hits {
				require.Equal(t, product, hit.Product)
				page, err := store.Read(t.Context(), hit.Product, hit.ID, max(1, hit.MatchStart))
				require.NoError(t, err)
				require.Equal(t, hit.Answerable, page.Answerable)
				require.NotEmpty(t, page.Text)
				if hit.MatchStart > 1 {
					later++
					// A snippet may span a page boundary. Its match must
					// begin on the page that search recommended.
					r := []rune(hit.Excerpt)
					require.Greater(t, len(r), 70)
					visible := page.Text
					if page.Next != 0 {
						next, err := store.Read(t.Context(), hit.Product, hit.ID, page.Next)
						require.NoError(t, err)
						visible += next.Text
					}
					at := strings.Index(visible, string(r[70:]))
					require.True(t, at >= 0 && at < len(page.Text))
				}
			}
			t.Logf("hits=%d later_pages=%d", len(hits), later)
		})
	}
}
