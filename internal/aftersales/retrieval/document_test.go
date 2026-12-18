package retrieval_test

import (
	"encoding/json"
	"strings"
	"testing"

	r "github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func gitPart(id, doc, path, original string) r.Item {
	item := manual(id)
	item.DocumentID, item.Title, item.GitPath = doc, doc+".md", path
	item.Content, item.Original = original, original
	return item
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
	source := gitPart("s", "menu", "Console/menu.md", "[验证](../TRP/check%20host.md#"+anchor+")")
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
		{"document_id":"check","title":"check.md","anchor":"missing"}]`, string(links))
}
