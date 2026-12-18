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
	} {
		_, err = db.Exec("INSERT INTO entries VALUES(?,?,?,?,?)", row[0], row[1], row[2], row[3], row[4])
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())
	require.NoError(t, os.Chmod(path, 0400))
	return path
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
			for _, hit := range hits {
				require.Equal(t, product, hit.Product)
				page, err := store.Read(t.Context(), hit.Product, hit.ID, 1)
				require.NoError(t, err)
				require.Equal(t, hit.Answerable, page.Answerable)
				require.NotEmpty(t, page.Text)
			}
		})
	}
}
