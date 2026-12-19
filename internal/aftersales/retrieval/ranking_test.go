package retrieval

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGitRecallReusesTermsPerBinding(t *testing.T) {
	all := Scope{All: true}
	binding := func(kb, content string) Binding {
		return Binding{KBID: kb, Scope: all, Items: []Item{{
			ID: "same", Title: "manual", DocumentID: "doc", GitPath: "guide.md", Content: strings.Repeat(content, 300),
			Approved: true, Scope: all, Revision: "v1",
		}}}
	}
	e, err := New([]Product{{ID: "p", Name: "P", Enabled: true, Bindings: []Binding{
		binding("console", "配置发布 "), binding("trp", "实际请求 "),
	}}})
	require.NoError(t, err)
	rows := e.candidates(&e.products[0], Query{Purpose: "answer"})
	for _, route := range []string{"keyword", "vector"} {
		lookup := func() {
			hits, err := e.recall(t.Context(), route, rows[route], "配置发布", nil)
			require.NoError(t, err)
			require.Len(t, hits, 1)
			require.Equal(t, "console", hits[0].binding.KBID)
		}
		// Re-tokenizing a single document would allocate over 900 bigrams.
		require.Less(t, testing.AllocsPerRun(3, lookup), 100.0, route)
	}
}

// Same vectors as service/knowledgebase_search_fusion_test.go, extended
// with V1.7 T38's vector rank 2 + keyword rank 3 example.
func TestRRFMatchesNativeHybrid(t *testing.T) {
	makeHit := func(id string, score float64) hit {
		i := &Item{ID: id}
		return hit{row: row{binding: &Binding{KBID: "manual"}, source: i, item: i}, score: score}
	}
	vec, kw, both, other := makeHit("vec", .9), makeHit("kw", 16.1239), makeHit("both", .8), makeHit("other", 8.06195)
	result := fuse(map[string][]hit{"vector": {vec, both}, "keyword": {kw, other, both}})
	require.Len(t, result, 4)
	require.Equal(t, "both", result[0].source.ID)
	require.InDelta(t, .979, result[0].score, .001)
	require.InDelta(t, .7, result[1].score, 1e-9)
	require.InDelta(t, .3, result[2].score, 1e-9)
	result = fuse(map[string][]hit{"vector": {both, vec}, "keyword": {both}})
	require.InDelta(t, 1, result[0].score, 1e-9)
	result = fuse(map[string][]hit{"vector": {vec}})
	require.InDelta(t, .9, result[0].score, 1e-9)
	result = fuse(map[string][]hit{"keyword": {kw, other}})
	require.InDelta(t, 1, result[0].score, 1e-9)
	require.InDelta(t, .5, result[1].score, 1e-9)
}

func TestStableTieByChunkID(t *testing.T) {
	var rows []row
	for _, id := range []string{"b", "c", "a"} {
		item := &Item{ID: id, Title: "E100"}
		rows = append(rows, row{binding: &Binding{KBID: "kb"}, source: item, item: item})
	}
	e := Engine{}
	for _, route := range []string{"keyword", "vector"} {
		hits, err := e.recall(context.Background(), route, rows, "E100", nil)
		require.NoError(t, err)
		require.Len(t, hits, 3)
		require.Equal(t, "a", hits[0].source.ID)
	}
}

func TestGitTechnicalQueryFindsComponentAndPortBeforeOrdinaryVersionDigits(t *testing.T) {
	all := Scope{All: true}
	doc := func(id, body string) Item {
		return Item{ID: id, DocumentID: id, Title: id, GitPath: id + ".md", GitPart: 1, Content: body, Original: body, Approved: true, Revision: "abc", Scope: all}
	}
	items := []Item{doc("gateway", "EdgeProxy 容器在管理面使用本机端口 54123。"),
		doc("route", "本机端口 54123 是 EdgeProxy 的管理端口。"),
		doc("unrelated", "业务迁移 54123"),
		doc("partial", "现场报告的 AUTH 和 TIMEOUT 词条，与 ERR 组合。"),
		doc("identifier", "凭据验证异常 ERR_AUTH_TIMEOUT。"),
		doc("release", "标准版 9.0.31.28 说明。")}
	for n := 0; n < 30; n++ {
		items = append(items, doc("other-"+strconv.Itoa(n), "9 台网关 0 31 28 执行 docker exec 备用容器管理面异常，提示没有容器，检查安装。"))
	}
	e, err := New([]Product{{ID: "p", Name: "P", Enabled: true, Bindings: []Binding{{KBID: "kb", Scope: all, Items: items}}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		query string
		ids   []string
	}{
		{"9.0.31.28 网关执行 docker exec EdgeProxy 查 54123 端口管理面，提示没有 EdgeProxy 容器，检查安装异常？", []string{"gateway", "route"}},
		{"9.0.31.28", []string{"release"}},
		{"ERR_AUTH_TIMEOUT", []string{"identifier"}},
	} {
		q := Query{ProductID: "p", Version: "9.0.31.28", Purpose: "answer", Query: tc.query}
		r, err := e.Search(t.Context(), q)
		require.NoError(t, err)
		var got []string
		for _, ev := range r.Evidence {
			got = append(got, ev.DocumentID)
		}
		require.ElementsMatch(t, tc.ids, got, tc.query)
	}
}

func TestGitIdentifiersNeedContextAndApprovedText(t *testing.T) {
	const command = "9.0.31.28 执行 docker exec gateway 查 54123 端口，提示网关管理面容器异常。"
	q := technicalQuery(command)
	require.Equal(t, counts{"gateway": 1, "54123": 1}, q.identifiers)
	require.Contains(t, q.all, "9.0.31.28")
	require.NotContains(t, q.all, "31")
	require.Less(t, q.score(gitTerms("库存总数 54123").terms), .15)
	require.Nil(t, technicalQuery("反向代理返回 HTTP 200 怎么确认 Host 发布生效？").all)
	require.Nil(t, technicalQuery("9.0.31.28 第一次做双机热备").all)
	// Aliases can bring an item into recall but must not replace the
	// approved excerpt at the point where evidence is issued.
	all := Scope{All: true}
	item := Item{ID: "alias", DocumentID: "doc", GitPath: "overview.md", GitPart: 1, Approved: true, Revision: "one",
		Title: "变更说明", Content: "用户反馈", Original: "用户反馈", Aliases: []string{command}, Scope: all}
	e, err := New([]Product{{ID: "p", Name: "P", Enabled: true, Bindings: []Binding{{KBID: "kb", Scope: all, Items: []Item{item}}}}})
	require.NoError(t, err)
	res, err := e.Search(t.Context(), Query{ProductID: "p", Query: command})
	require.NoError(t, err)
	require.Equal(t, "hit", res.Routes["keyword"])
	require.Empty(t, res.Evidence)
	require.Empty(t, res.Leads)
}

func TestManagementPorts(t *testing.T) {
	require.Equal(t, [2]string{"54234", "54123"}, ManagementPorts("9.0.31.28 本机管理接口用 54234，54123 打开管理页面？"))
	require.Equal(t, [2]string{"54123", "54234"}, ManagementPorts("管理台和本机接口分别是 54123、54234 吗？"))
	require.Equal(t, [2]string{"8443", "8080"}, ManagementPorts("管理 HTTPS 入口 8443 与本机 API 8080"))
	for _, input := range []string{
		"反代资源 54123 和 54234", "管理页面返回 HTTP 403，打开本机接口 54123",
		"工单 #54123 写的是 54234，查本机接口和管理页面", "管理页面和本机接口出现错误码 54123 和 54234",
		"本机接口和管理台 54123、54234、54345", "本机接口和管理台 54123、54123",
		"本机接口和管理页面 54123、65536", "本机接口和管理页面 54123、08080",
		"本机接口与管理页面 54123、ERR54234", "本机接口与管理页面 54123、10.0.0.1:54234",
		"本机接口与管理页面 v9.0.31.28 和 v9.0.31.29 54123 54234",
	} {
		require.Empty(t, ManagementPorts(input), input)
	}
}

func TestManagementPortsRankBothRolesIndependently(t *testing.T) {
	all := Scope{All: true}
	doc := func(id, body string) Item {
		return Item{ID: id, DocumentID: id, Title: id, GitPath: id + ".md", GitPart: 1, Content: body, Original: body, Approved: true, Revision: "abc", Scope: all}
	}
	items := []Item{
		doc("local", "本机端口 54123 | API 网关管理端口"),
		doc("web", "通配监听端口 54234 | 管理 Web/API HTTPS 入口"),
		doc("number", "工单 54123，管理记录"), doc("wrong", "业务端口 54123"),
		doc("partial", "本机端口 541230 | API 网关管理端口"),
		doc("range", "本机端口 54123-54143 | 管理端口范围"),
		doc("other-section", "管理记录\n业务端口 54123"),
		doc("count", "共 54234 条，管理端口 9999"),
	}
	alias := doc("alias", "通配监听端口 12345 | 管理入口")
	alias.Aliases = []string{"管理入口端口 54234"}
	items = append(items, alias)
	e, err := New([]Product{
		{ID: "p", Name: "P", Enabled: true, Bindings: []Binding{{KBID: "kb", Scope: all, Items: items}}},
		{ID: "other", Name: "Other", Enabled: true, Bindings: []Binding{{KBID: "other", Scope: all, Items: []Item{doc("foreign", "本机管理端口 54123")}}}},
	})
	require.NoError(t, err)
	for _, text := range []string{
		"网关 9.0.31.28 需要先查本机管理接口。记得 54234 查本机接口、54123 打开管理页面，正确吗？",
		"9.0.31.28 的管理入口和本机接口分别用 54123、54234，这样做有问题吗？",
		"网关 9.0.31.28 需要先查本机管理接口。记得 54234 端口查本机接口、54123 端口打开管理页面，正确吗？",
	} {
		r, err := e.Search(t.Context(), Query{ProductID: "p", Query: text})
		require.NoError(t, err)
		var ids []string
		for _, ev := range r.Evidence {
			ids = append(ids, ev.DocumentID)
		}
		require.ElementsMatch(t, []string{"local", "web"}, ids, text)
	}
}
