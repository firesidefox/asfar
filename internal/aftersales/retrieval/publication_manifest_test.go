package retrieval_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func manifestBinding(kb string) r.Binding {
	b := gitReferenceBinding(kb)
	b.Items[0].GitPart = 1
	b.Items[0].Original = "正常发布"
	second := gitPart("second", "manual", b.Items[0].GitPath, "的操作说明")
	second.GitPart = 2
	b.Items = append(b.Items, second)
	b.GitReferences[".agents/skills/nsag-check/SKILL.md"] = "核对现场配置"
	return b
}

func manifestFor(t *testing.T, bindings ...r.Binding) r.GitManifest {
	t.Helper()
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: bindings}})
	require.NoError(t, err)
	return e.GitManifest()
}

func TestGitManifestDiffSeparatesReindexingFromOriginals(t *testing.T) {
	b := manifestBinding("private-kb")
	before := manifestFor(t, b)
	require.Len(t, before.Documents, 1)
	raw, err := json.Marshal(before)
	require.NoError(t, err)
	for _, private := range []string{"private-kb", "manual", "说明.md", "正常发布", "nsag-check", "核对现场配置", "referenceonly"} {
		require.NotContains(t, string(raw), private)
	}
	b.Items[0].Original, b.Items[1].Original = "正常", "发布的操作说明"
	b.Items[1].Content = "重复表头与重叠上下文"
	b.Items[1].Revision = "updated"
	reindexed := manifestFor(t, b)
	require.Equal(t, r.GitChanges{Reviews: 1}, reindexed.ChangesFrom(before))
	b.Items[0].Original += "新"
	b.Items[0].Revision = "next"
	require.Equal(t, r.GitChanges{Originals: 1, Reviews: 1}, manifestFor(t, b).ChangesFrom(reindexed))
}

func TestGitManifestScopeAndBindingIdentity(t *testing.T) {
	b := manifestBinding("private-kb")
	before := manifestFor(t, b)
	b.Scope = r.Scope{All: true, Exclude: []string{"7.0.1", "7.0.2"}}
	for i := range b.Items {
		b.Items[i].Scope = r.Scope{Series: []string{"7.x", "8.x"}}
	}
	scoped := manifestFor(t, b)
	require.Empty(t, scoped.References)
	require.Empty(t, scoped.Skills)
	require.Equal(t, r.GitChanges{Scopes: 1, ReferencesChanged: true, SkillsChanged: true}, scoped.ChangesFrom(before))
	b.Scope.Exclude = []string{"7.0.2", "7.0.1", "7.0.2"}
	b.Items[0].Scope.Series = []string{"8.x", "7.x"}
	require.Equal(t, scoped, manifestFor(t, b))
	b.Items[0].Scope, b.Items[1].Scope = all, all
	require.Equal(t, r.GitChanges{Scopes: 1}, manifestFor(t, b).ChangesFrom(scoped))
	old := manifestFor(t, b)
	b.KBID = "another"
	require.Equal(t, r.GitChanges{Added: 1, Removed: 1}, manifestFor(t, b).ChangesFrom(old))
}

func TestGitManifestRejectsIncompleteOriginals(t *testing.T) {
	before := manifestFor(t, manifestBinding("git"))
	for _, mutate := range []func(*r.Binding){
		func(b *r.Binding) { b.Items[1].Approved = false },
		func(b *r.Binding) { b.Items[1].GitPart = 3 },
		func(b *r.Binding) { b.Items[1].Original = "" },
		func(b *r.Binding) { b.Items[1].GitPath = "other.md" },
		func(b *r.Binding) { b.Items[1].Scope = r.Scope{Series: []string{"7.x"}} },
		func(b *r.Binding) { b.Items[0].GitPart = 0 },
		func(b *r.Binding) { b.Purpose = "identify" },
		func(b *r.Binding) { b.Scope = r.Scope{} },
	} {
		b := manifestBinding("git")
		mutate(&b)
		changed := manifestFor(t, b)
		require.Empty(t, changed.Documents)
		require.Empty(t, changed.References)
		require.Empty(t, changed.Skills)
		require.Zero(t, changed.ChangesFrom(before).Originals)
	}
}

func TestGitManifestDetectsOnlyPublishedSkills(t *testing.T) {
	b := manifestBinding("git")
	current := manifestFor(t, b)
	require.NotEmpty(t, current.References)
	require.NotEmpty(t, current.Skills)
	b.GitReferences["AGENTS.md"] += "新规则"
	b.GitReferences[".agents/skills/nsag-overlong/SKILL.md"] = strings.Repeat("x", 12001)
	b.GitReferences[".agents/skills/unlisted/SKILL.md"] = "not a skill"
	guide := manifestFor(t, b)
	require.Equal(t, r.GitChanges{ReferencesChanged: true}, guide.ChangesFrom(current))
	b.GitReferences[".agents/skills/nsag-check/SKILL.md"] += "补充规则"
	require.Equal(t, r.GitChanges{ReferencesChanged: true, SkillsChanged: true}, manifestFor(t, b).ChangesFrom(guide))
}

func TestGitManifestPublicationBoundaries(t *testing.T) {
	b := manifestBinding("git")
	for _, tc := range []struct {
		id, group string
		enabled   bool
	}{{"aisg", "D", true}, {"nsag", "D", false}, {"nsag", "B", true}} {
		e, err := r.New([]r.Product{{ID: tc.id, Name: "gateway", Enabled: tc.enabled, Bindings: []r.Binding{b}}}, r.WithGroup(tc.group))
		require.NoError(t, err)
		require.Equal(t, r.GitManifest{Documents: map[string]r.DocumentStamp{}}, e.GitManifest())
	}
	// Two readable bindings make the reference library ambiguous. Their
	// approved originals still have distinct identities despite shared IDs.
	other := manifestBinding("other")
	both := manifestFor(t, b, other)
	require.Len(t, both.Documents, 2)
	require.Empty(t, both.References)
	require.Empty(t, both.Skills)
	require.Equal(t, both, manifestFor(t, other, b))
}

func TestPublishedNSAGGitManifest(t *testing.T) {
	e := publishedNSAG(t)
	before, status := e.GitManifest(), e.GitPublication()
	require.NotZero(t, status.PublishedDocuments)
	require.Len(t, before.Documents, status.PublishedDocuments)
	require.Equal(t, status.References > 0, before.References != "")
	require.Equal(t, len(status.Skills) > 0, before.Skills != "")
	require.Equal(t, r.GitChanges{}, e.GitManifest().ChangesFrom(before))
	for key, doc := range before.Documents {
		doc.Review = strings.Repeat("0", 64)
		before.Documents[key] = doc
		break
	}
	require.Equal(t, r.GitChanges{Reviews: 1}, e.GitManifest().ChangesFrom(before))
	t.Logf("Git documents=%d references=%d skills=%d", len(before.Documents), status.References, len(status.Skills))
}

// The caller supplies two snapshots and an independent expected summary.
// Read just those files; never discover backups or restore into a live DB.
func TestPublishedNSAGGitManifestChanges(t *testing.T) {
	previous := os.Getenv("WEKNORA_MANIFEST_PREVIOUS_SQLITE")
	if previous == "" {
		t.Skip("set WEKNORA_MANIFEST_PREVIOUS_SQLITE and WEKNORA_MANIFEST_EXPECTED to compare publications")
	}
	expected := os.Getenv("WEKNORA_MANIFEST_EXPECTED")
	require.NotEmpty(t, expected)
	current := publishedNSAG(t).GitManifest()
	t.Setenv("WEKNORA_B10_SQLITE", previous)
	prior := publishedNSAG(t).GitManifest()
	require.NotEmpty(t, current.Documents)
	require.NotEmpty(t, prior.Documents)
	change, err := json.Marshal(current.ChangesFrom(prior))
	require.NoError(t, err)
	t.Logf("previous=%d current=%d changes=%s", len(prior.Documents), len(current.Documents), change)
	require.JSONEq(t, expected, string(change))
}
