package retrieval_test

import (
	"crypto/sha256"
	"fmt"
	"testing"

	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestGitPublicationCountsVisibleFilesOnly(t *testing.T) {
	b := gitReferenceBinding("git")
	b.Items = append(b.Items, gitPart("part2", "manual", b.Items[0].GitPath, "第二节"),
		gitPart("draft", "draft", "draft.md", "草稿"), gitPart("specific", "specific", "7.md", "版本说明"))
	b.Items[2].Approved = false
	b.Items[3].Scope = r.Scope{Series: []string{"7.x"}}
	for _, skill := range []string{"nsag-z", "nsag-a", "other"} {
		b.GitReferences[".agents/skills/"+skill+"/SKILL.md"] = "说明"
	}
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	report := e.GitPublication()
	require.Equal(t, 1, report.Documents)
	require.Equal(t, 2, report.PublishedDocuments)
	require.Equal(t, 5, report.References)
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte("git 规则")))[:12], report.Guide)
	require.Equal(t, []string{"nsag-a", "nsag-z"}, report.Skills)
	b.Scope = r.Scope{Series: []string{"7.x"}}
	e, err = r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	report = e.GitPublication()
	require.Zero(t, report.Documents)
	require.Equal(t, 2, report.PublishedDocuments)
	require.Zero(t, report.References)
	require.Empty(t, report.Guide)
	require.Empty(t, report.Skills)
}
