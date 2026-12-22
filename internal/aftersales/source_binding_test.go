package aftersales_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/stretchr/testify/require"
)

func TestSupplementVersionMatchesRefreshSnapshots(t *testing.T) {
	// Expected values from refresh_snapshots.py digest(), independent of Go.
	v := a.SupplementRevisions{Client: strings.Repeat("a", 64)}
	require.Empty(t, v.Version())
	v.Scope = strings.Repeat("b", 64)
	require.Equal(t, "c7b1842e4b282ef16945414fe8158e090923564167492a37b90dece4c5788fe5", v.Version())
	v.ClientSources = strings.Repeat("c", 64)
	require.Equal(t, "a9f75fc212add0ef5edd71cce13a64d4decca718917f73e00706295e449dd3b4", v.Version())
	v.GatewaySources = strings.Repeat("d", 64)
	require.Equal(t, "5f15aafcf42a96e28e70377a5ccb01c5f6949253bfe5e405e0c8d12d54610b1a", v.Version())
	v.GatewaySources = "bad"
	require.Empty(t, v.Version())
}

func TestReplaySourceSnapshots(t *testing.T) {
	root := t.TempDir()
	load := func() a.Config {
		c := a.Config{Snapshot: "base"}
		require.NoError(t, bindReplaySources(&c, root, 42))
		return c
	}
	empty := load()
	require.Nil(t, empty.ClientSource)
	require.Nil(t, empty.ModuleSource)
	require.Nil(t, empty.ReadSource)
	require.Nil(t, empty.ProductSource)
	require.Equal(t, "base", empty.Snapshot)

	pin := func(dir, repo, digit string) {
		path := filepath.Join(root, "git", dir)
		require.NoError(t, os.MkdirAll(path, 0700))
		data := fmt.Sprintf(`{"%s":"%s"}`, repo, strings.Repeat(digit, 40))
		require.NoError(t, os.WriteFile(filepath.Join(path, "manifest.json"), []byte(data), 0600))
	}
	pin("client-sources", "sslclient", "a")
	client := load()
	require.NotEmpty(t, client.Supplements.ClientSources)
	require.Empty(t, client.Supplements.GatewaySources)
	require.NotNil(t, client.ClientSource)
	require.Nil(t, client.ModuleSource)
	require.Contains(t, client.Snapshot, "/client-source/")
	coverage, err := client.ClientCoverage("sslclient")
	require.NoError(t, err)
	require.Empty(t, coverage.Available)
	require.Equal(t, []string{"sslclient"}, coverage.Unavailable)
	pin("client-sources", "sslclient", "b")
	require.NotEqual(t, client.Snapshot, load().Snapshot)

	pin("gateway-sources", "apisix", "c")
	both := load()
	require.NotEqual(t, client.Supplements.ClientSources, both.Supplements.ClientSources)
	require.NotEmpty(t, both.Supplements.GatewaySources)
	require.NotNil(t, both.ModuleSource)
	require.Contains(t, both.Snapshot, "/module-source/")
	coverage, err = both.ModuleCoverage("apisix")
	require.NoError(t, err)
	require.Empty(t, coverage.Available)
	require.Equal(t, []string{"apisix"}, coverage.Unavailable)
	_, err = both.ClientCoverage("apisix")
	require.Error(t, err)
	pin("gateway-sources", "apisix", "d")
	require.NotEqual(t, both.Supplements.GatewaySources, load().Supplements.GatewaySources)
	require.NotEqual(t, both.Snapshot, load().Snapshot)
}

func TestReplaySourceInvalidDirectoryOrManifest(t *testing.T) {
	for _, dir := range []string{"sources", "gateway-sources", "client-sources"} {
		t.Run(dir, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "git", dir)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
			require.NoError(t, os.WriteFile(path, nil, 0600))
			require.Error(t, bindReplaySources(&a.Config{}, root, 42))
			if dir != "sources" {
				require.NoError(t, os.Remove(path))
				require.NoError(t, os.Mkdir(path, 0700))
				require.Error(t, bindReplaySources(&a.Config{}, root, 42))
				require.NoError(t, os.WriteFile(filepath.Join(path, "manifest.json"), []byte("{"), 0600))
				require.Error(t, bindReplaySources(&a.Config{}, root, 42))
			}
		})
	}
}

func TestReplaySourcePublicationTenant(t *testing.T) {
	root := t.TempDir()
	// Match the published product mirror layout. The only commit has an empty
	// tree and there is no remote or working copy.
	repo := catalog.Resource{Kind: "repository", Ref: "nsag", GitURL: "https://git.test/org/nsag.git", Scope: catalog.Scope{All: true}}
	key := sha256.Sum256([]byte("42\x00nsag\x00nsag\x00" + repo.GitURL + "\x00HEAD"))
	path := filepath.Join(root, "git", "sources", fmt.Sprintf("product-%x.git", key))
	require.NoError(t, os.MkdirAll(path, 0700))
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = path
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ALLOW_PROTOCOL="}
		out, err := cmd.Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	git("init", "--bare", "--template=")
	tree := git("mktree")
	sha := git("-c", "user.name=test", "-c", "user.email=test@example.org", "commit-tree", tree, "-m", "empty")
	git("update-ref", "refs/published/current", sha)

	for _, tenant := range []uint64{42, 1} {
		c := a.Config{Binding: a.Binding{TenantID: 1}, Snapshot: "base"}
		require.NoError(t, bindReplaySources(&c, root, tenant))
		require.NotNil(t, c.ReadSource)
		require.NotNil(t, c.ProductSource)
		require.Contains(t, c.Snapshot, "/source/")
		require.NotContains(t, c.Snapshot, root)
		got, hits, err := c.ProductSource(t.Context(), "nsag", repo, catalog.Module{RepositoryRef: repo.Ref}, "lookup")
		if tenant == 42 {
			require.ErrorIs(t, err, source.ErrNoSourceFiles)
			require.Equal(t, sha, got)
		} else {
			require.Error(t, err)
			require.NotErrorIs(t, err, source.ErrNoSourceFiles)
			require.Empty(t, got)
		}
		require.Empty(t, hits)
	}
}
