package gitreleases_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/gitreleases"
)

// Use only disposable local Git objects, including an annotated component tag.
func git(t *testing.T, root, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"--git-dir=" + filepath.Join(root, repo+".git")}, args...)...)
	cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ALLOW_PROTOCOL=",
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.org"}
	var diagnostics strings.Builder
	cmd.Stderr = &diagnostics
	out, err := cmd.Output()
	require.NoError(t, err, "%s", diagnostics.String())
	return strings.TrimSpace(string(out))
}

func setup(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	for _, repo := range []string{"nsag", "console"} {
		git(t, root, repo, "init", "--bare", "-q")
	}
	blob := git(t, root, "nsag", "hash-object", "-w", "--stdin")
	git(t, root, "nsag", "update-index", "--add", "--cacheinfo", "100644,"+blob+",deployment")
	sha := git(t, root, "nsag", "commit-tree", git(t, root, "nsag", "write-tree"), "-m", "deployment")
	for _, v := range []string{"7.0.21.1", "7.0.21.2"} {
		git(t, root, "nsag", "tag", v, sha)
	}
	component := git(t, root, "console", "commit-tree", git(t, root, "console", "mktree"), "-m", "console")
	git(t, root, "console", "tag", "-a", "NSAG-7.0.21", "-m", "console", component)
	index := strings.NewReplacer("DEPLOY_SHA", sha, "CONSOLE_SHA", component).Replace(`{
		"schema_version":1,"deployment":{"source_repository":"NSAG","source_remote":"ignore-me"},
		"releases":{
			"7.0.21.1":{"distribution_status":"released","distribution_evidence":"baseline",
				"product_ref":"refs/tags/7.0.21.1","product_commit":"DEPLOY_SHA",
				"components":{"console":{"status":"resolved","source_ref":"refs/tags/NSAG-7.0.21","source_commit":"CONSOLE_SHA"},
					"vpn":{"status":"absent_from_manifest"},"rms":{"status":"unresolved","source_ref":"refs/tags/unconfirmed"}}},
			"7.0.21.2":{"status":"released","distribution_status":"unknown","product_ref":"refs/tags/7.0.21.2",
				"product_commit":"DEPLOY_SHA","components":{}}
		}}`)
	return root, index, sha
}

func localProduct() catalog.Product {
	return catalog.Product{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{
		{Kind: "repository", Ref: "nsag", Scope: catalog.Scope{All: true}},
		{Kind: "repository", Ref: "console", Scope: catalog.Scope{Include: []string{"7.0.21.1"}}},
	}}
}

func TestLocalVersionsFollowRepositoryScopeInFetchedIndex(t *testing.T) {
	_, index, _ := setup(t)
	p := localProduct()
	// Neither release has been imported yet. Future versions can match a
	// series or a range, while explicit inclusions stay fixed.
	p.Resources = append(p.Resources,
		catalog.Resource{Kind: "repository", Ref: "trp", Scope: catalog.Scope{Series: []string{"7.0.x"}, Exclude: []string{"7.0.21.1"}}},
		catalog.Resource{Kind: "repository", Ref: "vpn", Scope: catalog.Scope{From: "7.0.21.1", Until: "7.0.21.2"}},
		catalog.Resource{Kind: "repository", Ref: "rms", Scope: catalog.Scope{Include: []string{"7.0.21.9"}}},
		catalog.Resource{Kind: "repository", Ref: "dms", Scope: catalog.Scope{All: true}, SourceDisabled: true},
		catalog.Resource{Kind: "repository", Ref: "pps", Scope: catalog.Scope{All: true}, GitURL: "https://example.com/org/pps.git"},
	)
	got, err := gitreleases.LocalVersions(p, []byte(index))
	require.NoError(t, err)
	require.Equal(t, map[string][]string{
		"nsag": {"7.0.21.1", "7.0.21.2"}, "console": {"7.0.21.1"},
		"trp": {"7.0.21.2"}, "vpn": {"7.0.21.1"}, "rms": {},
	}, got)
	p.Resources = nil
	got, err = gitreleases.LocalVersions(p, []byte(index))
	require.NoError(t, err)
	require.Equal(t, map[string][]string{}, got)
	for _, bad := range []string{"{}", strings.Replace(index, "7.0.21.1", "bad", 1), strings.Replace(index, "product_commit", "missing", 1)} {
		_, err = gitreleases.LocalVersions(localProduct(), []byte(bad))
		require.Error(t, err)
	}
}

func TestMergeWithoutBindingsOnlyImportsVersions(t *testing.T) {
	_, index, _ := setup(t)
	p := catalog.Product{Code: "NSAG", Name: "网关"}
	report, err := gitreleases.Merge(t.Context(), &p, []byte(index), "")
	require.NoError(t, err)
	require.Zero(t, report.Mappings)
	require.Zero(t, report.Repositories)
	require.Zero(t, report.Missing)
	require.Zero(t, report.Unresolved)
	require.Empty(t, p.Resources)
	require.NoError(t, catalog.Normalize(&p))
	require.Equal(t, "active", p.Versions[0].Status)
	require.Empty(t, p.Versions[0].ReleasedAt)
	require.Equal(t, "git:release-component-index:7.0.21.1", p.Versions[0].EvidenceRef)
	require.Equal(t, "draft", p.Versions[1].Status)
	for _, v := range p.Versions {
		require.Empty(t, v.Modules)
	}
	for _, bad := range []string{strings.Replace(index, "baseline", "", 1), strings.Replace(index, "product_commit", "wrong", 1)} {
		_, err = gitreleases.Merge(t.Context(), &p, []byte(bad), "")
		require.Error(t, err)
	}
}

func TestMergeRetainsBindingsAndHistoryAfterRemoteSwitchOrDisable(t *testing.T) {
	root, index, _ := setup(t)
	p := localProduct()
	_, err := gitreleases.Merge(t.Context(), &p, []byte(index), root)
	require.NoError(t, err)
	require.NoError(t, catalog.Normalize(&p))
	p.Resources[0].GitURL = "git@git.example.com:group/nsag.git"
	p.Resources[0].GitRef = "refs/heads/main"
	p.Resources[0].Scope = catalog.Scope{Include: []string{"7.0.21.1", "7.0.21.2"}}
	p.Resources[1].SourceDisabled = true
	p.Resources = append(p.Resources, catalog.Resource{Kind: "repository", Ref: "custom", Scope: catalog.Scope{All: true}})
	require.Empty(t, gitreleases.LocalModules(p))
	before, err := json.Marshal(p)
	require.NoError(t, err)
	report, err := gitreleases.Merge(t.Context(), &p, []byte(index), "")
	require.NoError(t, err)
	require.Zero(t, report.Repositories)
	after, err := json.Marshal(p)
	require.NoError(t, err)
	require.Equal(t, before, after)
	next := strings.ReplaceAll(index, "7.0.21.1", "7.0.21.3")
	_, err = gitreleases.Merge(t.Context(), &p, []byte(next), "")
	require.NoError(t, err)
	require.NoError(t, catalog.Normalize(&p))
	require.Empty(t, p.Versions[2].Modules)
	require.False(t, p.Resources[0].Scope.Covers("7.0.21.3"))
	require.False(t, p.Resources[1].Scope.Covers("7.0.21.3"))
}

func TestMergeRemotePinsOnlyWithinScopeWithoutLocalGit(t *testing.T) {
	_, index, sha := setup(t)
	p := localProduct()
	p.Resources[0].GitURL = "https://git.example.com/g/nsag.git"
	p.Resources[1].SourceDisabled = true
	report, err := gitreleases.Merge(t.Context(), &p, []byte(index), "")
	require.NoError(t, err)
	require.Zero(t, report.Repositories)
	require.Equal(t, 2, report.Mappings)
	require.NoError(t, catalog.Normalize(&p))
	require.Len(t, p.Versions[0].Modules, 1)
	require.Equal(t, sha, p.Versions[0].Modules[0].CommitSHA)
	require.Equal(t, "refs/tags/7.0.21.1", p.Versions[0].Modules[0].Ref)
}

func TestMergeRechecksExistingRemoteTags(t *testing.T) {
	_, index, _ := setup(t)
	p := localProduct()
	for i := range p.Resources {
		p.Resources[i].GitURL = "https://git.example.com/g/" + p.Resources[i].Ref + ".git"
	}
	for range 2 {
		report, err := gitreleases.Merge(t.Context(), &p, []byte(index), "")
		require.NoError(t, err)
		require.Equal(t, 3, report.Mappings)
		require.NoError(t, catalog.Normalize(&p))
	}
	before, err := json.Marshal(p)
	require.NoError(t, err)
	for _, pin := range p.Versions[0].Modules {
		t.Run(pin.ModuleID, func(t *testing.T) {
			moved := strings.Replace(index, pin.CommitSHA, strings.Repeat("b", 40), 1)
			report, err := gitreleases.Merge(t.Context(), &p, []byte(moved), "")
			require.ErrorContains(t, err, "冲突")
			require.Zero(t, report)
			after, err := json.Marshal(p)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func TestMergeSkipsManualRemoteMappings(t *testing.T) {
	_, index, _ := setup(t)
	p := localProduct()
	p.Resources[0].GitURL = "https://git.example.com/g/nsag.git"
	p.Resources[1].GitURL = "https://git.example.com/g/console.git"
	p.Resources = append(p.Resources, catalog.Resource{Kind: "repository", Ref: "custom", Scope: catalog.Scope{All: true}})
	manual := []catalog.Module{
		{ModuleID: "nsag", RepositoryRef: "nsag", Ref: "refs/heads/custom", CommitSHA: strings.Repeat("a", 40)},
		{ModuleID: "console", RepositoryRef: "custom", Ref: "refs/tags/NSAG-7.0.21", CommitSHA: strings.Repeat("b", 40)},
	}
	p.Versions = []catalog.Version{{Version: "7.0.21.1", Status: "draft", Modules: manual}}
	report, err := gitreleases.Merge(t.Context(), &p, []byte(index), "")
	require.NoError(t, err)
	require.NoError(t, catalog.Normalize(&p))
	require.Equal(t, manual, p.Versions[0].Modules)
	require.Equal(t, 1, report.Mappings) // Only 7.0.21.2 uses the indexed mapping.
}

func TestMergeDoesNotCreateConflictingRemotePins(t *testing.T) {
	_, index, _ := setup(t)
	p := catalog.Product{Code: "NSAG", Name: "网关", Resources: []catalog.Resource{{
		Kind: "repository", Ref: "console", Scope: catalog.Scope{All: true}, GitURL: "https://git.example.com/g/console.git",
	}}}
	conflict := strings.Replace(index, `"components":{}`, `"components":{"console":{"status":"resolved","source_ref":"refs/tags/NSAG-7.0.21","source_commit":"`+strings.Repeat("c", 40)+`"}}`, 1)
	_, err := gitreleases.Merge(t.Context(), &p, []byte(conflict), "")
	require.ErrorContains(t, err, "冲突")
	require.Empty(t, p.Versions)
}

func TestMergePreservesManualRecordsAndDoesNotInventRelease(t *testing.T) {
	root, index, _ := setup(t)
	p := catalog.Product{Code: "NSAG", Name: "网关", Description: "维护说明",
		Resources: []catalog.Resource{{Kind: "document", Ref: "faq", Scope: catalog.Scope{All: true}}},
		Versions: []catalog.Version{{Version: "7.0.21.1", Build: "custom", Status: "draft"},
			{Version: "7.0.21.1", ID: "original", Changes: "人工变更说明", Status: "draft"}}}
	p.Resources = append(p.Resources, localProduct().Resources...)
	report, err := gitreleases.Merge(t.Context(), &p, []byte(index), root)
	require.NoError(t, err)
	require.Equal(t, gitreleases.Report{Versions: 2, Released: 1, Drafts: 1, Repositories: 2, Mappings: 3}, report)
	require.Equal(t, "维护说明", p.Description)
	require.Len(t, p.Resources, 3)
	require.Equal(t, "faq", p.Resources[0].Ref)
	require.Len(t, p.Versions, 3)
	require.Empty(t, p.Versions[0].Modules)
	v := p.Versions[1]
	require.Equal(t, "original", v.ID)
	require.Equal(t, "人工变更说明", v.Changes)
	require.Equal(t, "active", v.Status)
	require.Empty(t, v.ReleasedAt)
	require.Len(t, v.Modules, 2)
	require.Equal(t, "nsag", v.Modules[0].ModuleID)
	require.Equal(t, "console", v.Modules[1].RepositoryRef)
	require.False(t, p.Resources[2].Scope.Covers("7.0.21.2"))
	require.Equal(t, "draft", p.Versions[2].Status)
	require.Empty(t, p.Versions[2].ID)
	require.Len(t, p.Versions[2].Modules, 1)
	require.NoError(t, catalog.Normalize(&p))
	p.Versions[1].Status, p.Versions[1].EvidenceRef = "retired", "manual-evidence"
	before, err := json.Marshal(p)
	require.NoError(t, err)
	again, err := gitreleases.Merge(t.Context(), &p, []byte(index), root)
	require.NoError(t, err)
	require.Equal(t, report, again)
	after, err := json.Marshal(p)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestNonStandardDistributionNeverPublishesATag(t *testing.T) {
	root, index, _ := setup(t)
	for _, status := range []string{"project_branch", "undelivered"} {
		t.Run(status, func(t *testing.T) {
			p := localProduct()
			_, err := gitreleases.Merge(t.Context(), &p, []byte(index), root)
			require.NoError(t, err)
			require.Equal(t, "active", p.Versions[0].Status)
			current := strings.NewReplacer(`"released"`, `"`+status+`"`, `"unknown"`, `"`+status+`"`).Replace(index)
			_, err = gitreleases.Merge(t.Context(), &p, []byte(current), root)
			require.ErrorContains(t, err, "冲突")
			require.Equal(t, "active", p.Versions[0].Status)
			p = localProduct()
			for range 2 {
				report, err := gitreleases.Merge(t.Context(), &p, []byte(current), root)
				require.NoError(t, err)
				require.Equal(t, 2, report.Drafts)
				require.Zero(t, report.Released)
				require.Equal(t, 3, report.Mappings)
				for _, v := range p.Versions {
					require.Equal(t, "draft", v.Status)
					require.NotEmpty(t, v.Modules)
				}
			}
			p.Versions[0].Status, p.Versions[0].EvidenceRef = "active", "manual-release"
			_, err = gitreleases.Merge(t.Context(), &p, []byte(current), root)
			require.NoError(t, err)
			require.Equal(t, "active", p.Versions[0].Status)
		})
	}
}

func TestMergeRequiresReadableTreesAndRespectsScopeExclusions(t *testing.T) {
	root, index, sha := setup(t)
	p := catalog.Product{Code: "NSAG", Resources: []catalog.Resource{{Kind: "repository", Ref: "nsag",
		Scope: catalog.Scope{Include: []string{"7.0.21.1"}, Exclude: []string{"7.0.21.2"}}}}}
	report, err := gitreleases.Merge(t.Context(), &p, []byte(index), root)
	require.NoError(t, err)
	require.Equal(t, 1, report.Mappings)
	require.Empty(t, p.Versions[1].Modules)
	require.Len(t, p.Resources, 1)
	require.Equal(t, []string{"7.0.21.1"}, p.Resources[0].Scope.Include)

	p = localProduct()
	tree := git(t, root, "nsag", "rev-parse", sha+"^{tree}")
	object := filepath.Join(root, "nsag.git", "objects", tree[:2], tree[2:])
	require.NoError(t, os.Rename(object, object+".missing"))
	_, err = gitreleases.Merge(t.Context(), &p, []byte(index), root)
	require.Error(t, err)
	require.Equal(t, localProduct(), p)
}

func TestMergeRejectsMovedTagEvenIfIndexAlsoChanged(t *testing.T) {
	root, index, sha := setup(t)
	p := localProduct()
	_, err := gitreleases.Merge(t.Context(), &p, []byte(index), root)
	require.NoError(t, err)
	require.NoError(t, catalog.Normalize(&p))
	before, err := json.Marshal(p)
	require.NoError(t, err)
	other := git(t, root, "nsag", "commit-tree", git(t, root, "nsag", "mktree"), "-m", "moved")
	git(t, root, "nsag", "tag", "-f", "7.0.21.1", other)
	for _, input := range []string{index, strings.Replace(index, sha, other, 1)} {
		_, err := gitreleases.Merge(t.Context(), &p, []byte(input), root)
		require.Error(t, err)
		after, err := json.Marshal(p)
		require.NoError(t, err)
		require.Equal(t, before, after)
	}
}

func TestMergeRejectsInvalidOrUnreadableIndex(t *testing.T) {
	root, index, sha := setup(t)
	p := localProduct()
	for from, to := range map[string]string{
		"baseline": "", "refs/tags/7.0.21.2": "refs/tags/7.0.21.1", "refs/tags/NSAG-7.0.21": "HEAD",
		"console": "../console", sha: sha[:10], "resolved": "bad", "NSAG-7.0.21": "missing-tag", "unknown": "unknown_new_state",
	} {
		_, err := gitreleases.Merge(t.Context(), &p, []byte(strings.Replace(index, from, to, 1)), root)
		require.Error(t, err, from)
		require.Equal(t, localProduct(), p)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := gitreleases.Merge(ctx, &p, []byte(index), root)
	require.ErrorIs(t, err, context.Canceled)
	dir := filepath.Join(root, "console.git")
	require.NoError(t, os.Rename(dir, dir+".other"))
	require.NoError(t, os.Symlink(dir+".other", dir))
	_, err = gitreleases.Merge(t.Context(), &p, []byte(index), root)
	require.Error(t, err)
	require.Equal(t, localProduct(), p)
}
