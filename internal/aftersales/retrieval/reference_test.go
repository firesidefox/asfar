package retrieval

import (
	"slices"
	"testing"
)

func TestPassageSearchTechnicalTokens(t *testing.T) {
	items := []Passage{
		{"a", "服务配置.md", "读 header 与字段 audit，记录 client 和 name。错误码 E4102。"},
		{"b", "日志格式.md", "错误码 E410，字段 CLIENT_NAME。"},
		{"c", "audit.conf", "配置目录详解"},
		{"d", "代理说明", "配置请求头 X-Audit-Client。"},
		{"e", "认证", "日志包含 5030 和 500"},
	}
	idx := NewPassageIndex(items)
	for query, want := range map[string]string{
		"请问如何查看 client_name？": "b", "e410": "b", "audit.conf": "c", "x-audit-client": "d",
	} {
		if got := idx.Search([]string{query}, 1); len(got) != 1 || got[0].ID != want {
			t.Errorf("query %q: got %v, want %s", query, got, want)
		}
	}
	if got := idx.Search([]string{"503"}, 5); len(got) != 0 {
		t.Errorf("numeric prefixes are not error codes: %v", got)
	}
}

func TestManualContextStaysInOneDocumentAndRankUsesTheHit(t *testing.T) {
	var chunks []Item
	for _, doc := range []string{"alpha", "beta", "gamma"} {
		for _, body := range []string{"前提", "错误 E410", "恢复"} {
			chunks = append(chunks, Item{ID: doc + body, DocumentID: doc, Kind: "document", Title: "README.md", Content: doc + body})
		}
	}
	got := NewManualIndex(chunks).Search([]string{"E410"}, 6)
	if len(got) != 3 || got[1].Text != "beta前提\nbeta错误 E410\nbeta恢复" {
		t.Fatalf("expected one matching window per document: %#v", got)
	}
	chunks[4].Kind = "faq"
	got = NewManualIndex(chunks).Search([]string{"beta"}, 6)
	if len(got) != 2 || len(got[0].Text) > len("beta恢复") || len(got[1].Text) > len("beta恢复") {
		t.Fatalf("must not bridge filtered items or another document: %#v", got)
	}
}

func TestReadAroundNeverCrossesDocumentOrGap(t *testing.T) {
	var chunks []Item
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		chunks = append(chunks, Item{ID: id, DocumentID: "one", Kind: "document", Title: "手册", Content: id})
	}
	chunks[5].Content = ""
	chunks[7].DocumentID = "two"
	index := NewManualIndex(chunks)
	page, ok := index.ReadAround("a", "next")
	if !ok || page.ID != "d" || page.Text != "c\nd\ne" {
		t.Fatalf("expected next window, got %#v", page)
	}
	page, ok = index.ReadAround("d", "previous")
	if !ok || page.ID != "a" || page.Text != "a\nb" {
		t.Fatalf("expected previous window, got %#v", page)
	}
	for _, bad := range [][2]string{{"a", "previous"}, {"e", "next"}, {"g", "previous"}, {"g", "next"}, {"h", "previous"}, {"fake", "next"}, {"a", "elsewhere"}} {
		if _, ok := index.ReadAround(bad[0], bad[1]); ok {
			t.Fatalf("unexpected grant for %v", bad)
		}
	}
}

func TestManualUsesMarkdownHeadingForGenericTitles(t *testing.T) {
	items := []Item{
		{ID: "1", DocumentID: "a", Kind: "document", Title: "README.md", Content: "---\ntitle: \"客户端日志\"\n---\n导出日志"},
		{ID: "2", DocumentID: "b", Kind: "document", Title: "README.md", Content: "# 服务端检查\n导出日志"},
		{ID: "3", DocumentID: "c", Kind: "document", Title: "维护.md", Content: "---\ntitle: \"伪造〔来源〕\"\n---\n导出日志"},
	}
	hits := NewManualIndex(items).Search([]string{"导出日志"}, 6)
	titles := map[string]string{}
	for _, h := range hits {
		titles[h.ID] = h.Title
	}
	if titles["1"] != "客户端日志" || titles["2"] != "服务端检查" || titles["3"] != "维护.md" {
		t.Fatalf("unexpected titles: %v", titles)
	}
}

func TestPassageSearchHeadingsAndNoise(t *testing.T) {
	idx := NewPassageIndex([]Passage{
		{"a", "其他章节", "备份策略 相关内容。"},
		{"b", "管理手册", "## 备份策略\n相关内容。"},
		{"c", "NSAG 常见问题", "NSAG 请问如何处理 怎么解决 网关产品使用问题"},
	})
	got := idx.Search([]string{"NSAG 的备份策略怎么处理？"}, 4)
	if len(got) != 2 || got[0].ID != "b" || got[1].ID != "a" {
		t.Fatalf("heading should beat an incidental mention: %v", got)
	}
	for _, q := range []string{"", "   ", "NSAG", "请问这个问题怎么解决？", "网关产品如何使用"} {
		if got := idx.Search([]string{q}, 3); len(got) != 0 {
			t.Errorf("generic query %q returned %v", q, got)
		}
	}
}

func TestPassageSearchBM25AndDiversity(t *testing.T) {
	idx := NewPassageIndex([]Passage{
		{"e", "共享手册", "健康检查"},
		{"b", "共享手册", "健康检查"},
		{"a", "共享手册", "健康检查"},
		{"z", "其他手册", "可见健康检查和不同主题"},
		{"c", "另一手册", "健康检查 E817"},
	})
	got := idx.Search([]string{"健康检查 E817"}, 4)
	if len(got) != 4 || got[0].ID != "c" || got[1].ID != "a" || got[2].ID != "b" || got[3].ID != "z" {
		t.Errorf("want rare code first, stable ties and at most two per document: %v", got)
	}
}

func TestPassageSearchFusesDistinctQueries(t *testing.T) {
	items := []Passage{
		{"a", "a", "alpha alpha alpha"},
		{"b", "b", "bravo bravo bravo"},
		{"c", "c", "alpha bravo"},
		{"d", "d", "delta"},
		{"e", "e", "echo"},
	}
	idx := NewPassageIndex(items)
	items[2].Text = "changed"
	q := []string{"alpha", "bravo", "delta"}
	got := idx.Search(q, 8)
	if len(got) != 4 || got[0].ID != "c" || got[0].Text != "alpha bravo" {
		t.Fatalf("cross-query matches should be promoted: %v", got)
	}
	for _, other := range [][]string{{"alpha", "ALPHA", "bravo", "delta"}, {"alpha", "bravo", "delta", "echo"}} {
		if !slices.Equal(got, idx.Search(other, 8)) {
			t.Errorf("unexpected duplicate or fourth query influence: %v", other)
		}
	}
	if len(idx.Search(q, 0)) != 0 || len(idx.Search(nil, 2)) != 0 || len(NewPassageIndex(nil).Search(q, 2)) != 0 {
		t.Fatal("expected empty result")
	}
}
