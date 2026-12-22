package retrieval_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/gitlinks"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func gitPart(id, doc, path, original string) r.Item {
	item := manual(id)
	item.DocumentID, item.Title, item.GitPath = doc, doc+".md", path
	item.Content, item.Original = original, original
	return item
}

func TestExactGitPathRetainsPublicationScope(t *testing.T) {
	const path = "docs/version.md"
	item := gitPart("item", "doc", path, "已审核的版本说明。")
	item.GitPart = 1
	item.Scope = r.Scope{Include: []string{"7.0.28.4"}}
	e := catalog(t, []r.Item{item})
	q := r.Query{ProductID: "nsag", Purpose: "answer", Version: "7.0.28.4"}
	page, err := e.ReadGitDocumentByPath(t.Context(), q, path, 1)
	require.NoError(t, err)
	require.Len(t, page.Passages, 1)
	require.Equal(t, item.Original, page.Passages[0].Excerpt)
	for _, bad := range []r.Query{
		{ProductID: "nsag", Purpose: "answer", Version: "7.0.30.1"},
		{ProductID: "nsag", Purpose: "answer", Version: "7.0.28.4", AllowedKBs: []string{"other"}},
		{ProductID: "nsag", Purpose: "identify", Version: "7.0.28.4"},
	} {
		_, err := e.ReadGitDocumentByPath(t.Context(), bad, path, 1)
		require.Error(t, err)
	}
	_, err = e.ReadGitDocumentByPath(t.Context(), q, "other/../"+path, 1)
	require.Error(t, err)
	other := gitPart("item2", "doc2", path, "另一个同名路径。")
	other.GitPart, other.Scope = 1, item.Scope
	_, err = catalog(t, []r.Item{item, other}).ReadGitDocumentByPath(t.Context(), q, path, 1)
	require.Error(t, err)
}

func TestGitIndexTitlesFollowTheApprovedFirstPart(t *testing.T) {
	q := r.Query{ProductID: "nsag", Purpose: "answer", Version: "7.0.29.2", VersionRole: "current", Query: "探测出口差异"}
	root := gitPart("r", "root", "start.md", "[探测](net/_INDEX.md) [管理](sys/_INDEX.md)")
	net := gitPart("n", "net", "net/_INDEX.md", "---\ntitle: \"网络诊断索引\"\n---\n")
	more := gitPart("n2", "net", "net/_INDEX.md", "# 探测出口差异\n")
	sys := gitPart("s", "sys", "sys/_INDEX.md", "# 管理面索引\n")
	net.Title, more.Title, sys.Title = "_INDEX.md", "_INDEX.md", "_INDEX.md"
	root.GitPart, net.GitPart, more.GitPart, sys.GitPart = 1, 1, 2, 1
	e := catalog(t, []r.Item{root, net, more, sys})
	entry, err := e.ReadGitDocument(t.Context(), q, "root", 1)
	require.NoError(t, err)
	require.Equal(t, []r.RelatedDocument{
		{DocumentID: "net", Title: "网络诊断索引"},
		{DocumentID: "sys", Title: "管理面索引"},
	}, entry.Related)
	page, err := e.ReadGitDocument(t.Context(), q, "net", 2)
	require.NoError(t, err)
	require.Equal(t, "网络诊断索引", page.Title)
	require.Equal(t, page.Title, page.Passages[0].Title)
	res, err := e.Search(t.Context(), q)
	require.NoError(t, err)
	require.NotEmpty(t, res.Evidence)
	require.Equal(t, page.Title, res.Evidence[0].Title)
	require.Equal(t, page.Passages[0].ID, res.Evidence[0].ID)
	require.Equal(t, more.Original, res.Evidence[0].Excerpt)

	for _, body := range []string{"# 【已隐藏】", "# 密码=private-test-value", "# 10.0.1.1", "# @所有人",
		"# [标题](detail.md)", "~~~\n# 代码示例\n~~~", "普通正文\n# 其他条目", "# ../隐藏路径"} {
		bad := net
		bad.Original = body
		page, err := catalog(t, []r.Item{bad, more}).ReadGitDocument(t.Context(), q, "net", 2)
		require.NoError(t, err)
		require.Equal(t, net.Title, page.Passages[0].Title, body)
	}
	net.Scope = r.Scope{Include: []string{"7.0.21.27"}}
	res, err = catalog(t, []r.Item{net, more}).Search(t.Context(), q)
	require.NoError(t, err)
	require.NotEmpty(t, res.Evidence)
	require.Equal(t, more.Title, res.Evidence[0].Title)
}

func TestGitTechnicalTitleWithoutMarkdownSuffix(t *testing.T) {
	for _, stem := range []string{"BUSINESS_FLOWS", "_MODULE_PROFILE", "14-OpenAPI", "SYSTEM_COMMUNICATION_MATRIX"} {
		doc := gitPart("a", stem, "docs/"+stem+".md", "已审核的查证说明。")
		doc.GitPart = 1
		q := r.Query{ProductID: "nsag", Purpose: "answer", Query: stem}
		e := catalog(t, []r.Item{doc})
		res, err := e.Search(t.Context(), q)
		require.NoError(t, err)
		hits := append(res.Evidence, res.Leads...)
		require.Len(t, hits, 1, stem)
		require.True(t, hits[0].Readable)
		require.Equal(t, doc.DocumentID, hits[0].DocumentID)
		q.AllowedKBs = []string{}
		res, err = e.Search(t.Context(), q)
		require.NoError(t, err)
		require.Empty(t, res.Evidence)
		require.Empty(t, res.Leads)
	}
}

func TestGitCitationUsesOnlyVisibleReviewedHeading(t *testing.T) {
	const file = "证书与密码-站点证书与发布异常.md"
	const dir = "10_现场支持/判断地图/trees/"
	const heading = "判断地图：站点证书与发布异常"
	const intro = "---\ntitle: \"" + heading + "\"\nlayer: support\nsupport_stage: judgment-map\n---\n"
	first := gitPart("first", "cert", dir+file, intro)
	part := gitPart("later", "cert", dir+file, privacy.Text("核对握手协议。密码=private-test-value"))
	first.Title, part.Title = privacy.Text(file), privacy.Text(file)
	first.GitPart, part.GitPart = 1, 2
	require.Equal(t, "证书与【已隐藏】", first.Title)
	q := r.Query{ProductID: "nsag", Purpose: "answer", VersionRole: "current", Query: "核对握手协议"}
	e := catalog(t, []r.Item{first, part})
	result, err := e.Search(t.Context(), q)
	require.NoError(t, err)
	require.NotEmpty(t, result.Evidence)
	got := result.Evidence[0]
	require.Equal(t, heading, got.Title)
	require.Equal(t, "核对握手协议。【已隐藏】", got.Excerpt)
	page, err := e.ReadGitDocument(t.Context(), q, "cert", 2)
	require.NoError(t, err)
	require.Equal(t, heading, page.Title)
	require.Equal(t, heading, page.Passages[0].Title)
	require.Equal(t, got.ID, page.Passages[0].ID)

	for name, change := range map[string]func(*r.Item){
		"unapproved":       func(i *r.Item) { i.Approved = false },
		"another version":  func(i *r.Item) { i.Scope = r.Scope{Include: []string{"7.0.29.2"}} },
		"another document": func(i *r.Item) { i.DocumentID = "other" },
		"another path":     func(i *r.Item) { i.GitPath = "other/" + file },
		"arbitrary title":  func(i *r.Item) { i.Original = strings.Replace(intro, heading, "判断地图：其他异常", 1) },
		"key": func(i *r.Item) {
			i.Original = strings.Replace(intro, heading, "判断地图：密钥=private-test-value", 1)
		},
		"path": func(i *r.Item) { i.Original = strings.Replace(intro, heading, "判断地图：../private/test", 1) },
	} {
		h := first
		change(&h)
		got, err := catalog(t, []r.Item{h, part}).Search(t.Context(), q)
		require.NoError(t, err)
		require.NotEmpty(t, got.Evidence, name)
		require.Equal(t, part.Title, got.Evidence[0].Title, name)
	}
}

func TestGitCitationUsesConfirmedDiagnosticTitle(t *testing.T) {
	const label = "ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS排查"
	const file = "guide/" + label + ".md"
	const header = "---\ntitle: \"" + label + "\"\n---\n"
	q := r.Query{ProductID: "nsag", Purpose: "answer", VersionRole: "current", Query: "签名算法"}
	for _, tc := range []struct{ path, intro, want string }{
		{file, header, label},
		{"guide/other.md", header, privacy.Text(label + ".md")},
		{file, "无标题", privacy.Text(label + ".md")},
		{file, strings.Replace(header, label, label+"-private-value", 1), privacy.Text(label + ".md")},
	} {
		a := gitPart("first", "tls", tc.path, tc.intro)
		b := gitPart("second", "tls", tc.path, "核对客户端证书签名算法。")
		a.GitPart, b.GitPart = 1, 2
		a.Title, b.Title = privacy.Text(label+".md"), privacy.Text(label+".md")
		page, err := catalog(t, []r.Item{a, b}).ReadGitDocument(t.Context(), q, "tls", 2)
		require.NoError(t, err)
		require.Equal(t, tc.want, page.Title)
		require.Equal(t, tc.want, page.Passages[0].Title)
	}
}

func TestGitOriginalBoundariesArePrivateAndUseUnrepeatedText(t *testing.T) {
	a := gitPart("a", "steps", "docs/steps.md", "前一段未读。请勿")
	b := gitPart("b", "steps", "docs/steps.md", "重启服务。")
	a.GitPart, b.GitPart = 1, 2
	b.Content = "请勿" + b.Original
	q := r.Query{ProductID: "nsag", Purpose: "answer"}
	page, err := catalog(t, []r.Item{a, b}).ReadGitDocument(t.Context(), q, "steps", 2)
	require.NoError(t, err)
	require.Len(t, page.Passages, 1)
	ev := page.Passages[0]
	require.Equal(t, b.Original, ev.Excerpt)
	raw, err := json.Marshal(ev)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "未读")
	require.NotContains(t, string(raw), "请勿")
	span := ev.OriginalSpan
	require.NotNil(t, span)
	require.NotEmpty(t, span.Source)
	require.Equal(t, 2, span.Part)
	require.Equal(t, a.Original+b.Original, span.Text)
	require.Equal(t, ev.Excerpt, span.Text[span.Start:span.End])
	a.Approved = false
	page, err = catalog(t, []r.Item{a, b}).ReadGitDocument(t.Context(), q, "steps", 1)
	require.NoError(t, err)
	require.Nil(t, page.Passages[0].OriginalSpan, "incomplete original cannot prove operation context")
}

func TestGitDocumentLocalSections(t *testing.T) {
	const file = "TRP/反向代理.md"
	intro := gitPart("intro", "doc", file, "## 目录\n[当前](#目录) [后端 Host](#后端连接与请求头) [重复](#后端连接与请求头) [带路径](./反向代理.md#SSO) [相关](other.md#发布)\n")
	padding := gitPart("padding", "doc", file, strings.Repeat("填", 5000)+"\n")
	headers := gitPart("headers", "doc", file, "## 后端连接与请求")
	more := gitPart("more", "doc", file, "头\n[回到目录](#目录)\n")
	sso := gitPart("sso", "doc", file, "<a id=\"sso\"></a>\n\n## SSO\n")
	other := gitPart("ref", "other", "TRP/other.md", "## 发布\n")
	for i, part := range []*r.Item{&intro, &padding, &headers, &more, &sso} {
		part.GitPart = i + 1
	}
	other.GitPart = 1
	q := r.Query{ProductID: "nsag", Purpose: "answer", Version: "7.0.29.2"}
	for _, metadata := range []bool{false, true} {
		if metadata {
			var m gitlinks.Metadata
			require.NoError(t, json.Unmarshal(gitlinks.Encode(file, []byte(intro.Original), func(string) bool { return true }), &m))
			require.Len(t, m.Links, 1)
			intro.GitLinks = m.Links
		}
		engine := catalog(t, []r.Item{intro, padding, headers, more, sso, other})
		first, err := engine.ReadGitDocument(t.Context(), q, "doc", 1)
		require.NoError(t, err)
		require.Equal(t, 2, first.Next)
		require.Len(t, first.Passages, 1)
		require.Equal(t, []r.RelatedDocument{{DocumentID: "other", Title: "other.md", Anchor: "发布", Start: 1}}, first.Related)
		require.Equal(t, []r.DocumentSection{{Anchor: "后端连接与请求头", Start: 3}, {Anchor: "sso", Start: 5}}, first.Sections)
		opened, err := engine.ReadGitDocument(t.Context(), q, "doc", first.Sections[0].Start)
		require.NoError(t, err)
		require.Equal(t, headers.Original+more.Original, opened.Passages[0].Excerpt+opened.Passages[1].Excerpt)
		require.Equal(t, []r.DocumentSection{{Anchor: "目录", Start: 1}}, opened.Sections)
	}
}

func TestGitDocumentLocalSectionsRequireVisibleLinksAndUniqueTargets(t *testing.T) {
	const file = "docs/guide.md"
	q := r.Query{ProductID: "nsag", Purpose: "answer"}
	for _, test := range []struct{ name, before, current, after string }{
		{"split-label", "[未", "完](#step)", "## step"},
		{"split-destination", "", "[查看](#ste", "p)\n## step"},
		{"code-fence", "~~~\n", "[步骤](#step)\n~~~", "## step"},
		{"examples", "", "`[代码](#step)` <!-- [注释](#step) --> ![图片](#step)", "## step"},
		{"invalid", "", "[外部](//docs/guide.md#step) [绝对](/docs/guide.md#step) [查询](guide.md?x#step) [其他](else.md#step)", "## step"},
		{"missing", "", "[查看](#step)", "## other"},
		{"masked", "", "[查看](#已隐藏)", "## 【已隐藏】"},
		{"ambiguous", "", "[查看](#step)", "## step\n## Step"},
		{"duplicate-tags", "", "[查看](#step)", "<a id=\"step\"></a>\n\n<a id=\"step\"></a>"},
		{"code-heading", "", "[查看](#step)", "~~~\n## step\n~~~"},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := gitPart("a", "doc", file, strings.Repeat("填", 5000)+"\n"+test.before)
			current := test.current
			if test.name != "split-destination" {
				current += "\n"
			}
			b := gitPart("b", "doc", file, current)
			c := gitPart("c", "doc", file, test.after+"\n"+strings.Repeat("尾", 5000))
			a.GitPart, b.GitPart, c.GitPart = 1, 2, 3
			page, err := catalog(t, []r.Item{a, b, c}).ReadGitDocument(t.Context(), q, "doc", 2)
			require.NoError(t, err)
			require.Empty(t, page.Sections)
		})
	}
}

func TestGitDocumentLocalSectionsRequireCompleteOriginal(t *testing.T) {
	a := gitPart("a", "doc", "guide.md", "[查看](#step)\n")
	b := gitPart("b", "doc", "guide.md", strings.Repeat("填", 5000)+"\n")
	c := gitPart("c", "doc", "guide.md", "## step\n"+strings.Repeat("尾", 5000))
	a.GitPart, b.GitPart, c.GitPart = 1, 2, 3
	b.Scope = r.Scope{Include: []string{"7.0.29.2"}}
	q := r.Query{ProductID: "nsag", Purpose: "answer", Version: "7.0.21.27"}
	engine := catalog(t, []r.Item{a, b, c})
	page, err := engine.ReadGitDocument(t.Context(), q, "doc", 1)
	require.NoError(t, err)
	require.Empty(t, page.Sections)
	q.Version = "7.0.29.2"
	page, err = engine.ReadGitDocument(t.Context(), q, "doc", 1)
	require.NoError(t, err)
	require.Equal(t, []r.DocumentSection{{Anchor: "step", Start: 3}}, page.Sections)
}

func TestRelatedDocumentStartsAtFirstHeadingAcrossChunks(t *testing.T) {
	const heading = "### 自定义 Host 与 X-Forwarded-Proto 生效验证"
	const anchor = "自定义-host-与-x-forwarded-proto-生效验证"
	const target = "TRP/check host.md"
	// The first occurrence is a code sample. The actual heading spans two
	// originals, and the overlapping search text must not shift its offset.
	first := gitPart("t1", "check", target, "```text\n"+heading+"\n```\n"+strings.Repeat("前", 4970)+"\n")
	second := gitPart("t2", "check", target, "### 自定义 Host 与 ")
	second.Content = first.Content + second.Original
	third := gitPart("t3", "check", target, "X-Forwarded-Proto 生效验证\n本节操作\n")
	last := gitPart("t4", "check", target, heading+"\n"+strings.Repeat("后", 4970))
	source := gitPart("s", "menu", "Console/menu.md", "[验证](../TRP/check%20host.md#"+strings.ToUpper(anchor)+")")
	e := catalog(t, []r.Item{source, first, second, third, last})
	q := r.Query{ProductID: "nsag", Purpose: "answer"}
	page, err := e.ReadGitDocument(t.Context(), q, "menu", 1)
	require.NoError(t, err)
	links, err := json.Marshal(page.Related)
	require.NoError(t, err)
	require.JSONEq(t, `[{"document_id":"check","title":"check.md","anchor":"`+anchor+`","start":2}]`, string(links))

	link := page.Related[0]
	section, err := e.ReadGitDocument(t.Context(), q, link.DocumentID, link.Start)
	require.NoError(t, err)
	require.Len(t, section.Passages, 2)
	require.Equal(t, heading+"\n本节操作\n", section.Passages[0].Excerpt+section.Passages[1].Excerpt)
	require.Equal(t, 4, section.Next)
	tail, err := e.ReadGitDocument(t.Context(), q, link.DocumentID, section.Next)
	require.NoError(t, err)
	require.Len(t, tail.Passages, 1)
	require.Equal(t, last.Original, tail.Passages[0].Excerpt)
	require.Zero(t, tail.Next)
}

func TestRelatedDocumentKeepsDistinctApprovedHeadings(t *testing.T) {
	source := gitPart("s", "menu", "menu.md", "见操作手册")
	legacy := gitPart("l", "legacy", "old.md", "[配置](ops/guide.md#配置-HOST) [操作](ops/guide.md#发布) [恢复](ops/guide.md#回退) [重复](ops/guide.md#配置-host)")
	guide := gitPart("g1", "guide", "ops/guide.md", "## 配置 Host\n## 发布\n")
	rest := gitPart("g2", "guide", "ops/guide.md", "## 回退\n## 发布\n## 其他\n")
	other := gitPart("o", "other", "ops/other.md", "## 回退\n")
	foreign := gitPart("f", "foreign", "ops/foreign.md", "## 回退\n")
	guide.Scope, rest.Scope = r.Scope{Include: []string{"7.0.29.2"}}, r.Scope{Include: []string{"7.0.29.2"}}
	for _, anchor := range []string{"unknown-private-fragment", "配置-host", "发布", "回退", "发布", "", "missing"} {
		link := gitlinks.Link{Target: gitlinks.Key(guide.GitPath)}
		if anchor != "" {
			link.Heading = gitlinks.Key(anchor)
		}
		source.GitLinks = append(source.GitLinks, link)
	}
	source.GitLinks = append(source.GitLinks,
		gitlinks.Link{Target: gitlinks.Key("ops/GUIDE.md"), Heading: gitlinks.Key("其他")},
		gitlinks.Link{Target: gitlinks.Key(foreign.GitPath), Heading: gitlinks.Key("回退")},
		gitlinks.Link{Target: gitlinks.Key("menu.md")},
		gitlinks.Link{Target: gitlinks.Key(other.GitPath), Heading: gitlinks.Key("回退")})
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{
		{KBID: "manual", Scope: all, Items: []r.Item{source, guide, rest, other, legacy}},
		{KBID: "another", Scope: all, Items: []r.Item{foreign}},
	}}})
	require.NoError(t, err)
	q := r.Query{ProductID: "nsag", Purpose: "answer", Version: "7.0.29.2"}
	page, err := e.ReadGitDocument(t.Context(), q, "menu", 1)
	require.NoError(t, err)
	want := []r.RelatedDocument{
		{DocumentID: "guide", Title: "guide.md"},
		{DocumentID: "guide", Title: "guide.md", Anchor: "配置-host", Start: 1},
		{DocumentID: "guide", Title: "guide.md", Anchor: "发布", Start: 1},
		{DocumentID: "guide", Title: "guide.md", Anchor: "回退", Start: 2},
		{DocumentID: "other", Title: "other.md", Anchor: "回退", Start: 1},
	}
	require.Equal(t, want, page.Related)
	page, err = e.ReadGitDocument(t.Context(), q, "legacy", 1)
	require.NoError(t, err)
	require.Equal(t, want[1:4], page.Related)
	q.Version = ""
	page, err = e.ReadGitDocument(t.Context(), q, "menu", 1)
	require.NoError(t, err)
	require.Equal(t, want[4:], page.Related)
}

func TestRelatedDocumentBoundsExtraSectionsWithoutHidingOtherDocuments(t *testing.T) {
	source := gitPart("s", "menu", "menu.md", "见两份手册")
	var headings strings.Builder
	for i := range 240 {
		title := "操作-" + strconv.Itoa(i)
		headings.WriteString("## " + title + "\n")
		source.GitLinks = append(source.GitLinks, gitlinks.Link{Target: gitlinks.Key("guide.md"), Heading: gitlinks.Key(title)})
	}
	source.GitLinks = append(source.GitLinks, gitlinks.Link{Target: gitlinks.Key("other.md")})
	e := catalog(t, []r.Item{source, gitPart("g", "guide", "guide.md", headings.String()), gitPart("o", "other", "other.md", "其他文档")})
	page, err := e.ReadGitDocument(t.Context(), r.Query{ProductID: "nsag", Purpose: "answer"}, "menu", 1)
	require.NoError(t, err)
	require.Greater(t, len(page.Related), 2)
	require.Equal(t, "操作-0", page.Related[0].Anchor)
	require.Equal(t, "other", page.Related[len(page.Related)-1].DocumentID)
	body, err := json.Marshal(page.Related)
	require.NoError(t, err)
	base, err := json.Marshal([]r.RelatedDocument{page.Related[0], page.Related[len(page.Related)-1]})
	require.NoError(t, err)
	require.LessOrEqual(t, len(body)-len(base), 8<<10)
}

func TestRelatedDocumentExplicitSectionStarts(t *testing.T) {
	const dest = "ops/diagnosis.md"
	const first = "# 概览\n\n~~~\n<a id=\"case-a\"></a>\n~~~\n\n"
	const section = "<a id=\"Case-A\"></a>\n\n### 第一项检查\n核对请求状态。\n\n"
	const list = "- <a id=\"代理-状态\"></a><a id=\"back_2\"></a>确认是否存在对应的响应。\n"
	source := gitPart("s", "menu", "menu.md", "[步骤](ops/diagnosis.md#CASE-A) [清单](ops/diagnosis.md#代理-状态) [别名](ops/diagnosis.md#back_2)")
	a := gitPart("a", "guide", dest, first+strings.Repeat("前", 4900)+"\n\n")
	b := gitPart("b", "guide", dest, section[:10])
	c := gitPart("c", "guide", dest, section[10:])
	d := gitPart("d", "guide", dest, list)
	a.GitPart, b.GitPart, c.GitPart, d.GitPart = 1, 2, 3, 4
	for _, it := range []*r.Item{&a, &b, &c, &d} {
		it.Scope = r.Scope{Include: []string{"7.0.29.2"}}
	}
	for _, metadata := range []bool{false, true} {
		if metadata {
			var meta gitlinks.Metadata
			require.NoError(t, json.Unmarshal(gitlinks.Encode(source.GitPath, []byte(source.Original), func(path string) bool { return path == dest }), &meta))
			source.GitLinks = meta.Links
		}
		e := catalog(t, []r.Item{source, a, b, c, d})
		q := r.Query{ProductID: "nsag", Purpose: "answer", Version: "7.0.29.2"}
		page, err := e.ReadGitDocument(t.Context(), q, "menu", 1)
		require.NoError(t, err)
		require.Equal(t, []r.RelatedDocument{
			{DocumentID: "guide", Title: "guide.md", Anchor: "case-a", Start: 2},
			{DocumentID: "guide", Title: "guide.md", Anchor: "代理-状态", Start: 4},
			{DocumentID: "guide", Title: "guide.md", Anchor: "back_2", Start: 4},
		}, page.Related)
		for _, link := range page.Related {
			part, err := e.ReadGitDocument(t.Context(), q, link.DocumentID, link.Start)
			require.NoError(t, err)
			require.Equal(t, link.Start, part.Passages[0].OriginalSpan.Part)
			require.NotContains(t, part.Passages[0].Excerpt, "概览")
		}
		q.Version = "7.0.21.27"
		page, err = e.ReadGitDocument(t.Context(), q, "menu", 1)
		require.NoError(t, err)
		require.Empty(t, page.Related)
	}
}

func TestRelatedDocumentExplicitAnchorsMustBeUnambiguous(t *testing.T) {
	const tag = "<a id=\"step\"></a>"
	source := gitPart("s", "menu", "menu.md", "[步骤](guide.md#step)")
	q := r.Query{ProductID: "nsag", Purpose: "answer"}
	for _, original := range []string{
		"~~~\n" + tag + "\n~~~",
		"    " + tag,
		"`" + tag + "`",
		"<!--\n" + tag + "\n-->",
		"> " + tag,
		"示例 " + tag,
		"[说明 " + tag + "](#其他)",
		"<a id=\"step\" href=\"/\"></a>",
		"<a id=\"step\">链接文字</a>",
		tag + "\n\n## 步骤一\n\n<a id=\"STEP\"></a>\n\n## 步骤二",
		"## Step\n\n中间内容\n\n" + tag + "\n\n## 第二步",
		tag + "\n\n## 第二步\n\n## Step",
	} {
		doc := gitPart("d", "guide", "guide.md", original)
		e := catalog(t, []r.Item{source, doc})
		page, err := e.ReadGitDocument(t.Context(), q, "menu", 1)
		require.NoError(t, err)
		require.Equal(t, []r.RelatedDocument{{DocumentID: "guide", Title: "guide.md"}}, page.Related, original)
	}
}

func TestRelatedDocumentRequiresContiguousSections(t *testing.T) {
	source := gitPart("s", "menu", "menu.md", "[核对](guide.md#step) [另一项](guide.md#列表--核查)")
	first := gitPart("f", "guide", "guide.md", "<a id=\"ste")
	hidden := gitPart("h", "guide", "guide.md", "p\"></a>\n\n## Step\n\n<a id=\"other")
	last := gitPart("l", "guide", "guide.md", "p\"></a>\n\n## 列表 / 核查\n")
	first.GitPart, hidden.GitPart, last.GitPart = 1, 2, 3
	hidden.Scope = r.Scope{Include: []string{"7.0.29.2"}}
	e := catalog(t, []r.Item{source, first, hidden, last})
	q := r.Query{ProductID: "nsag", Purpose: "answer"}
	page, err := e.ReadGitDocument(t.Context(), q, "menu", 1)
	require.NoError(t, err)
	require.Equal(t, []r.RelatedDocument{{DocumentID: "guide", Title: "guide.md"}}, page.Related)
	q.Version = "7.0.29.2"
	page, err = e.ReadGitDocument(t.Context(), q, "menu", 1)
	require.NoError(t, err)
	require.Equal(t, []r.RelatedDocument{
		{DocumentID: "guide", Title: "guide.md", Anchor: "step", Start: 1},
		{DocumentID: "guide", Title: "guide.md", Anchor: "列表--核查", Start: 3},
	}, page.Related)
}

func TestRelatedDocumentOmitsStartForMissingOrAbsentAnchor(t *testing.T) {
	source := gitPart("s", "menu", "menu.md",
		"[概览](overview.md) [查验](check.md#missing) [草稿](draft.md#missing) [外部](https://example.test/check.md#missing)")
	overview := gitPart("o", "overview", "overview.md", "## 概览")
	check := gitPart("c", "check", "check.md", "## 查验\nmissing 是正文的一部分。")
	draft := gitPart("d", "draft", "draft.md", "## missing")
	draft.Approved = false
	e := catalog(t, []r.Item{source, overview, check, draft})
	page, err := e.ReadGitDocument(t.Context(), r.Query{ProductID: "nsag", Purpose: "answer"}, "menu", 1)
	require.NoError(t, err)
	links, err := json.Marshal(page.Related)
	require.NoError(t, err)
	require.JSONEq(t, `[{"document_id":"overview","title":"overview.md"},
		{"document_id":"check","title":"check.md"}]`, string(links))
}

func TestWikiNavigationOpensPublishedGitOriginal(t *testing.T) {
	doc := gitPart("chunk", "original", "docs/host.md", "已审核的 Host 字段操作说明。")
	doc.GitPart = 1
	wiki := r.Item{ID: "wiki", Kind: "wiki", Title: "Host 专题", Content: "查询关联原文。", Scope: all, Revision: "w1", Approved: true,
		Sources: []r.Source{{ID: doc.ID, Revision: doc.Revision}}}
	engine := catalog(t, []r.Item{doc, wiki})
	q := r.Query{ProductID: "nsag", Purpose: "answer", Version: "7.0.29.2"}
	entries, err := engine.Browse(t.Context(), q, "wiki", "manual/wiki")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Len(t, entries[0].Documents, 1)
	link := entries[0].Documents[0]
	page, err := engine.ReadGitDocument(t.Context(), q, link.DocumentID, link.Start)
	require.NoError(t, err)
	require.Len(t, page.Passages, 1)
	require.Equal(t, doc.Original, page.Passages[0].Excerpt)
}
