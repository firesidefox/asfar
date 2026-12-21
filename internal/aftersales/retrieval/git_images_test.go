package retrieval

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestGitImagesRequireReviewedOriginalAndCommit(t *testing.T) {
	const p = "00_产品事实/目录/手册.md"
	part := func(id string, n int, body string) Item {
		return Item{ID: id, DocumentID: "doc", GitPath: p, GitPart: n, Original: body, Content: body, Title: "手册", Revision: "r1", Scope: Scope{All: true}, Approved: true}
	}
	b := Binding{KBID: "kb", GitCommit: "0123456789012345678901234567890123456789", Scope: Scope{All: true}, Items: []Item{part("a", 1, "![menu](images/a.png)\n\n```html\n"), part("b", 2, "<img src='images/b.png'>\n```\n\n<img src='images/c.png'>\n")}}
	products := []Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []Binding{b}}}
	e, err := New(products)
	require.NoError(t, err)
	require.Equal(t, []GitImageLink{{ProductID: "nsag", SourceRef: "kb/a", Revision: "r1", Path: "00_产品事实/目录/images/a.png", Commit: b.GitCommit}, {ProductID: "nsag", SourceRef: "kb/b", Revision: "r1", Path: "00_产品事实/目录/images/c.png", Commit: b.GitCommit}}, e.GitImageLinks())
	products[0].Bindings[0].Items[1].Approved = false
	e, err = New(products)
	require.NoError(t, err)
	require.Empty(t, e.GitImageLinks())
	products[0].Bindings[0].Items[1].Approved = true
	products[0].Bindings[0].GitCommit = ""
	e, err = New(products)
	require.NoError(t, err)
	require.Empty(t, e.GitImageLinks())
}
