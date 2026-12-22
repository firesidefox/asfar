package clientkb_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/clientkb"
	"github.com/stretchr/testify/require"
)

func fixture(t *testing.T, extra ...[5]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tmp-20261218-client.sqlite")
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	_, err = db.Exec("CREATE TABLE entries (id TEXT PRIMARY KEY, product TEXT, kind TEXT, title TEXT, body TEXT)")
	require.NoError(t, err)
	rows := [][5]string{
		{"aaaaaaaaaaaaaaaaaaaaaaaa", "sslclient", "support", "Windows 状态服务", "检查 StatusService 服务状态。" + strings.Repeat("核对日志。", 480)},
		{"bbbbbbbbbbbbbbbbbbbbbbbb", "sslclient", "card", "StatusService", "实现观察仅作线索"},
		{"cccccccccccccccccccccccc", "tbsg", "support", "StatusService", "区分平台"},
		{"dddddddddddddddddddddddd", "sslclient", "history", "历史线索", "StatusService 历史记录"},
		{"eeeeeeeeeeeeeeeeeeeeeeee", "sslclient", "catalog", "产品范围", "Windows 已发布平台"},
		{"ffffffffffffffffffffffff", "scp", "support", "安装手册", "连接示例 ERR_DEMO_36_EXTRA。\n" +
			"https://fixture.invalid/invisiblemarker" + strings.Repeat("a", 1800) + "\n" +
			strings.Repeat("核对日志。", 660) + "连接 ERR_DEMO_36，检查客户端状态。" + strings.Repeat("后续检查。", 350)},
		{"111111111111111111111111", "oneconnect", "support", "安装手册", strings.Repeat("检查", 800) + "ERR_AT_BOUNDARY"},
		{"222222222222222222222222", "oneconnect", "support", "OneConnect 操作说明", "OneConnect 登录与退出。"},
		{"333333333333333333333333", "oneconnect", "support", "移动端说明", "OneConnect 平台说明。" + strings.Repeat("检查", 800) + "Android 安装方式。"},
		{"444444444444444444444444", "tbsg", "catalog", "产品发行矩阵", "| 产品身份 | 示例 |\n" +
			"见 TAG 文档。\n" + strings.Repeat("说明", 810) + "\n## TAGX 与产品身份\n请核对交付包。"},
	}
	for _, row := range append(rows, extra...) {
		_, err = db.Exec("INSERT INTO entries VALUES(?,?,?,?,?)", row[0], row[1], row[2], row[3], row[4])
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())
	require.NoError(t, os.Chmod(path, 0400))
	return path
}

func TestClientSearchPreservesSupportAmongLeads(t *testing.T) {
	const query = "日志 路径"
	var rows [][5]string
	for i := range 9 {
		rows = append(rows, [5]string{fmt.Sprintf("%024x", i), "sslproxy", "card", query, "历史实现中的日志路径"})
	}
	rows = append(rows,
		[5]string{"aaaaaaaaaaaaaaaaaaaaaa00", "sslproxy", "support", "通用咨询", "本节不提供具体日志路径"},
		[5]string{"aaaaaaaaaaaaaaaaaaaaaa01", "sslproxy", "support", "运行手册",
			"日志的用途。\n" + strings.Repeat("检查", 810) + "\nSSLProxy 日志的存放路径取决于配置。"})
	store, err := clientkb.Open(fixture(t, rows...))
	require.NoError(t, err)
	defer store.Close()
	for _, q := range []string{query, "SSL Proxy " + query} {
		hits, err := store.Search(t.Context(), "sslproxy", q, 8)
		require.NoError(t, err)
		require.Len(t, hits, 8)
		for i := range 7 {
			require.Equal(t, rows[i][0], hits[i].ID)
			require.False(t, hits[i].Answerable)
		}
		hit := hits[7]
		require.True(t, hit.Answerable)
		require.Equal(t, "运行手册", hit.Title)
		require.Equal(t, 2, hit.MatchStart)
		require.Contains(t, hit.Excerpt, "SSLProxy 日志的存放路径")
		page, err := store.Read(t.Context(), hit.Product, hit.ID, hit.MatchStart)
		require.NoError(t, err)
		require.Contains(t, page.Text, "SSLProxy 日志的存放路径")
	}
	// Keep the best exact lead when there is only one slot, and leave
	// unscoped disambiguation unchanged.
	for _, tc := range []struct {
		product, query string
		limit          int
	}{
		{"sslproxy", query, 1}, {"", query, 8},
	} {
		hits, err := store.Search(t.Context(), tc.product, tc.query, tc.limit)
		require.NoError(t, err)
		require.Len(t, hits, tc.limit)
		for i, h := range hits {
			require.Equal(t, rows[i][0], h.ID)
		}
	}
	hits, err := store.Search(t.Context(), "sslproxy", "路径", 8)
	require.NoError(t, err)
	require.Len(t, hits, 8)
	require.Equal(t, "通用咨询", hits[0].Title)
	require.Equal(t, "运行手册", hits[1].Title)
	require.False(t, hits[7].Answerable)
}

func TestClientSearchDoesNotPromotePartialOrHiddenSupport(t *testing.T) {
	const query = "日志 ERR_LOG"
	rows := [][5]string{
		{"aaaaaaaaaaaaaaaaaaaaaa00", "sslproxy", "support", "通用手册", "本产品可查看运行日志"},
		{"aaaaaaaaaaaaaaaaaaaaaa01", "sslproxy", "support", "其他错误", "日志类型 ERR_LOG_EXTRA"},
		{"aaaaaaaaaaaaaaaaaaaaaa02", "sslproxy", "support", "分行", "日志\nERR_LOG"},
		{"aaaaaaaaaaaaaaaaaaaaaa03", "sslproxy", "support", "脱敏", "日志 https://fixture.invalid/ERR_LOG"},
		{"aaaaaaaaaaaaaaaaaaaaaa04", "sslproxy", "support", "跨页", strings.Repeat("检", 1598) + "日志类型 ERR_LOG"},
		{"aaaaaaaaaaaaaaaaaaaaaa05", "sslclient", "support", "其他客户端", query},
		{"aaaaaaaaaaaaaaaaaaaaaa06", "sslproxy", "support", "超出摘录", "日志" + strings.Repeat("检", 250) + "ERR_LOG"},
	}
	for i := range 8 {
		rows = append(rows, [5]string{fmt.Sprintf("%024x", i), "sslproxy", "card", query, query})
	}
	store, err := clientkb.Open(fixture(t, rows...))
	require.NoError(t, err)
	defer store.Close()
	hits, err := store.Search(t.Context(), "sslproxy", query, 8)
	require.NoError(t, err)
	require.Len(t, hits, 8)
	for _, h := range hits {
		require.Equal(t, "card", h.Kind)
		require.False(t, h.Answerable)
	}
}

func TestScopedTopicCompactSearch(t *testing.T) {
	for _, tc := range []struct {
		query, body string
		want        bool
	}{
		{"认证失败", "认证在哪一步失败？", true},
		{"日志目录", "日志的保存目录。", true},
		{"连接超时", "连接\n请求超时。", false},
		{"连接失败", "连接 | 操作失败", false},
		{"安装失败", "安装https://example.org/失败", false},
		{"启动失败", "启动" + strings.Repeat("例", 250) + "失败", false},
		// The 1621-rune preamble places 登录 at the end of page two.
		{"登录失败", strings.Repeat("例", 3198-1621) + "登录提示失败。", false},
		{"安全策略", "安全性有风险，检查其他策略。", false},
		{"排除认证失败", "认证在哪一步失败？", false},
	} {
		t.Run(tc.query, func(t *testing.T) {
			var rows [][5]string
			for i := range 9 {
				rows = append(rows, [5]string{fmt.Sprintf("%024x", i), "sslproxy", "card", tc.query, tc.query})
			}
			const id = "aaaaaaaaaaaaaaaaaaaaaa77"
			rows = append(rows, [5]string{id, "sslproxy", "support", "排查手册",
				strings.Repeat("说明", 810) + "\n" + tc.body})
			store, err := clientkb.Open(fixture(t, rows...))
			require.NoError(t, err)
			defer store.Close()
			for _, q := range []string{tc.query, "SSL Proxy " + tc.query} {
				hits, err := store.Search(t.Context(), "sslproxy", q, 8)
				require.NoError(t, err)
				require.Len(t, hits, 8)
				for i := range 7 {
					require.Equal(t, rows[i][0], hits[i].ID)
				}
				if !tc.want {
					require.Equal(t, rows[7][0], hits[7].ID)
					continue
				}
				require.Equal(t, id, hits[7].ID)
				require.Equal(t, 2, hits[7].MatchStart)
				require.Contains(t, hits[7].Excerpt, tc.body)
				page, err := store.Read(t.Context(), "sslproxy", id, hits[7].MatchStart)
				require.NoError(t, err)
				require.Contains(t, page.Text, tc.body)
			}
			for _, scope := range []string{"", "sslproxy"} {
				limit := 8
				if scope != "" {
					limit = 1
				}
				hits, err := store.Search(t.Context(), scope, tc.query, limit)
				require.NoError(t, err)
				require.Len(t, hits, limit)
				for _, hit := range hits {
					require.False(t, hit.Answerable)
				}
			}
		})
	}
}

func TestScopedTopicRetainsExactHitBeforeCompactExpansion(t *testing.T) {
	store, err := clientkb.Open(fixture(t,
		[5]string{"aaaaaaaaaaaaaaaaaaaaaa78", "sslproxy", "support", "手册", "检查日志目录。"},
		[5]string{"aaaaaaaaaaaaaaaaaaaaaa79", "sslproxy", "support", "SSLProxy 说明", "日志的保存目录。"},
	))
	require.NoError(t, err)
	defer store.Close()
	hits, err := store.Search(t.Context(), "sslproxy", "日志目录", 2)
	require.NoError(t, err)
	require.Len(t, hits, 2)
	require.Contains(t, hits[0].Excerpt, "日志目录")
}

func TestScopedTopicPreservesReadableMatch(t *testing.T) {
	const query = "证书 验证"
	const passage = "核对客户端的证书验证记录。"
	for _, tc := range []struct {
		name, kind, title, body string
		page                    int
	}{
		{"catalog", "catalog", "对接范围", "# OneConnect 与网关\n" + passage, 1},
		{"later", "support", "操作指南", "证书使用说明。\n" + strings.Repeat("例", 1600) + "\n" + passage, 2},
		{"shared", "catalog", "多客户端矩阵", "# 产品矩阵\n## SSLClient\n" + passage, 0},
		{"different", "catalog", "OneConnect 手册", "证书过期不能代表登录验证失败。", 0},
		{"table", "support", "故障表", "| 证书 | 验证服务 |", 0},
		{"redacted", "support", "故障表", "https://example.invalid/证书验证", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "aaaaaaaaaaaaaaaaaaaaaa89"
			rows := [][5]string{
				{"aaaaaaaaaaaaaaaaaaaaaa83", "oneconnect", "support", query, "请先核对版本。"},
				{id, "oneconnect", tc.kind, tc.title, tc.body},
			}
			for i := range 8 {
				rows = append(rows, [5]string{fmt.Sprintf("%024x", i), "oneconnect", "card", query, query})
			}
			store, err := clientkb.Open(fixture(t, rows...))
			require.NoError(t, err)
			defer store.Close()
			hits, err := store.Search(t.Context(), "oneconnect", query, 8)
			require.NoError(t, err)
			require.Len(t, hits, 8)
			require.Equal(t, "aaaaaaaaaaaaaaaaaaaaaa83", hits[0].ID)
			require.Zero(t, hits[0].MatchStart)
			index := slices.IndexFunc(hits, func(h clientkb.Hit) bool { return h.ID == id })
			if tc.page == 0 {
				require.Equal(t, -1, index)
				return
			}
			require.Equal(t, 7, index)
			require.Equal(t, tc.page, hits[index].MatchStart)
			require.Contains(t, hits[index].Excerpt, passage)
			page, err := store.Read(t.Context(), "oneconnect", id, tc.page)
			require.NoError(t, err)
			require.Contains(t, page.Text, passage)
		})
	}
}

func TestScopedTopicPrefersActualSectionOverGenericPage(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaaaaaaaab2"
	store, err := clientkb.Open(fixture(t,
		[5]string{"aaaaaaaaaaaaaaaaaaaaaab1", "sslproxy", "support", "服务 状态", "检查服务版本。"},
		[5]string{id, "sslproxy", "support", "分诊", "服务更新。\n" + strings.Repeat("说明", 809) + "\n核对本机服务状态。"},
	))
	require.NoError(t, err)
	defer store.Close()
	hits, err := store.Search(t.Context(), "sslproxy", "服务 状态", 8)
	require.NoError(t, err)
	require.Len(t, hits, 2)
	require.Equal(t, id, hits[0].ID)
	require.Equal(t, 2, hits[0].MatchStart)
	require.Contains(t, hits[0].Excerpt, "本机服务状态")
	require.NotEqual(t, hits[0].ID, hits[1].ID)
}

func TestCatalogLocatesExactHeadingBeforeIncidentalTableMention(t *testing.T) {
	store, err := clientkb.Open(fixture(t))
	require.NoError(t, err)
	defer store.Close()
	for query, want := range map[string]int{"产品身份": 2, "TAG": 1, "tagx": 2, "发行矩阵": 0} {
		hits, err := store.Search(t.Context(), "tbsg", query, 8)
		require.NoError(t, err)
		require.Len(t, hits, 1)
		require.Equal(t, want, hits[0].MatchStart, query)
	}
}

func TestClientPageOriginalSpanUsesRedactedTextAndByteOffsets(t *testing.T) {
	store, err := clientkb.Open(fixture(t))
	require.NoError(t, err)
	defer store.Close()
	var full string
	var offset int
	for part := 1; part <= 4; part++ {
		page, err := store.Read(t.Context(), "scp", "ffffffffffffffffffffffff", part)
		require.NoError(t, err)
		text, start, end, n := page.OriginalSpan()
		if part == 1 {
			full = text
			require.NotContains(t, full, "invisiblemarker")
			require.Contains(t, full, "检查客户端状态。")
		}
		require.Equal(t, full, text)
		require.Equal(t, part, n)
		require.Equal(t, offset, start)
		require.Equal(t, start+len(page.Text), end)
		require.Equal(t, page.Text, text[start:end])
		offset = end
		payload, err := json.Marshal(page)
		require.NoError(t, err)
		if part != 3 {
			require.NotContains(t, string(payload), "检查客户端状态。")
		}
	}
	require.Equal(t, len(full), offset)
}

func TestScopedClientSearchFindsTheTopicAndReadsItsPage(t *testing.T) {
	store, err := clientkb.Open(fixture(t))
	require.NoError(t, err)
	defer store.Close()
	for _, query := range []string{"OneConnect Android", "Android OneConnect", "Android 的 OneConnect", "Android One Connect", "OneConnect Android OneConnect"} {
		t.Run(query, func(t *testing.T) {
			hits, err := store.Search(t.Context(), "oneconnect", query, 1)
			require.NoError(t, err)
			require.Len(t, hits, 1)
			hit := hits[0]
			require.Equal(t, "移动端说明", hit.Title)
			require.Equal(t, 2, hit.MatchStart)
			page, err := store.Read(t.Context(), hit.Product, hit.ID, hit.MatchStart)
			require.NoError(t, err)
			require.Contains(t, page.Text, "Android 安装方式。")
		})
	}
}

func TestScopedClientSearchRespectsOriginalSubject(t *testing.T) {
	store, err := clientkb.Open(fixture(t))
	require.NoError(t, err)
	defer store.Close()
	for _, tc := range []struct {
		scope, query string
		want         int
	}{
		{"oneconnect", "OneConnect", 2},
		{"oneconnect", "OneConnect 的？", 2},
		{"oneconnect", "OneConnect SSLClient", 2},
		{"oneconnect", "不是 OneConnect，是 SSLClient", 2},
		{"", "OneConnect Android", 2},
		{"oneconnect", "OneConnect_Android", 0},
		{"oneconnect", "OneConnect-Android", 0},
		{"oneconnect", "OneConnect ERR_MISSING", 0},
		{"oneconnect", "ERR_MISSING OneConnect", 0},
		{"oneconnect", "Android 错误码 OneConnect_Android", 1},
		{"oneconnect", "SSLClient OneConnect", 2},
		{"oneconnect", "不是 OneConnect", 2},
		{"oneconnect", "ONECONNECT：Android", 1},
	} {
		hits, err := store.Search(t.Context(), tc.scope, tc.query, 8)
		require.NoError(t, err)
		require.Len(t, hits, tc.want, tc.query)
	}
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
	for _, tc := range []struct{ client, words string }{
		{"sslclient", "安装 失败"},
		{"sslclient", "连接 失败"},
		{"sslclient", "连接 超时"},
		{"sslproxy", "日志 路径"},
		{"sslproxy", "日志 目录"},
		{"oneconnect", "认证 失败"},
	} {
		words := strings.Fields(tc.words)
		topic := regexp.MustCompile(strings.Join(words, `[^|\n]*`))
		for _, query := range []string{tc.words, strings.Join(words, "")} {
			t.Run(tc.client+"-support-"+query, func(t *testing.T) {
				hits, err := store.Search(t.Context(), tc.client, query, 8)
				require.NoError(t, err)
				for i, h := range hits {
					if !h.Answerable || h.Kind != "support" || h.MatchStart < 1 {
						continue
					}
					page, err := store.Read(t.Context(), tc.client, h.ID, h.MatchStart)
					require.NoError(t, err)
					if topic.MatchString(h.Excerpt) && topic.MatchString(page.Text) {
						t.Logf("query=%q rank=%d page=%d", query, i+1, h.MatchStart)
						return
					}
				}
				t.Fatal("no readable support page for the complete topic")
			})
		}
	}
	for client, term := range map[string]string{"oneconnect": "Android", "sslproxy": "状态", "scp": "握手"} {
		t.Run(client+"-topic", func(t *testing.T) {
			var baseline []clientkb.Hit
			for _, q := range []string{term, client + " " + term, term + " " + client} {
				hits, err := store.Search(t.Context(), client, q, 8)
				require.NoError(t, err)
				var pages []int
				for _, h := range hits {
					if !h.Answerable {
						continue
					}
					p, err := store.Read(t.Context(), client, h.ID, max(1, h.MatchStart))
					require.NoError(t, err)
					if strings.Contains(strings.ToLower(p.Title+" "+p.Text), strings.ToLower(term)) {
						pages = append(pages, max(1, h.MatchStart))
					}
				}
				t.Logf("query=%q hits=%d matching_guidance_pages=%v", q, len(hits), pages)
				if baseline == nil {
					require.NotEmpty(t, pages)
					baseline = hits
				} else {
					require.True(t, slices.Equal(baseline, hits))
				}
			}
		})
	}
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
