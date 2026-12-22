package clientsource_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/clientsource"
	"github.com/stretchr/testify/require"
)

func inventory(t *testing.T, root string, names ...string) map[string]string {
	t.Helper()
	pins := map[string]string{}
	for _, name := range names {
		pins[name] = snapshot(t, root, name, "common")
	}
	writeManifest(t, root, pins)
	return pins
}

func TestCoverageSeparatesPrimaryProductAndSharedMirrors(t *testing.T) {
	root := t.TempDir()
	inventory(t, root, "PMEngine", "nsag-client-desktop-v2", "cmake-base")
	reader, err := clientsource.New(root)
	require.NoError(t, err)
	report, err := reader.Coverage("SSLClient")
	require.NoError(t, err)
	data, err := json.Marshal(report)
	require.NoError(t, err)
	require.Equal(t, "companion", report.Scope("PMEngine"))
	require.Equal(t, "shared", report.Scope("cmake-base"))
	require.Empty(t, report.Scope("sslclient"))
	require.Empty(t, report.Scope("nsag-client-desktop-v2"))
	require.JSONEq(t, `{
		"primary":"sslclient", "primary_missing":true, "available":["PMEngine"],
		"missing":["sslclient","PM_USBkey","net_blocker"], "shared":["cmake-base"], "shared_only":false
	}`, string(data))
	report.Available[0], report.Missing[0], report.Shared[0] = "changed", "changed", "changed"
	again, err := reader.Coverage("sslclient")
	require.NoError(t, err)
	unchanged, err := json.Marshal(again)
	require.NoError(t, err)
	require.Equal(t, data, unchanged)

	one, err := reader.Coverage("oneconnect")
	require.NoError(t, err)
	require.Equal(t, "nsag-client-desktop-v2", one.Primary)
	require.Equal(t, "main", one.Scope(one.Primary))
	require.Equal(t, "shared", one.Scope("cmake-base"))
	require.False(t, one.PrimaryMissing)
	require.Equal(t, []string{"nsag-client-desktop-v2"}, one.Available)
}

func TestCoverageDistinguishesSharedOnlyFromNoCoverage(t *testing.T) {
	root := t.TempDir()
	pins := inventory(t, root, "cmake-base", "PMEngine")
	reader, err := clientsource.New(root)
	require.NoError(t, err)
	for _, product := range []string{"sslproxy", "scp"} {
		c, err := reader.Coverage(product)
		require.NoError(t, err)
		require.True(t, c.SharedOnly)
		require.Empty(t, c.Scope("cmake-base"))
		require.Equal(t, "SSLProxy", c.Primary)
		require.True(t, c.PrimaryMissing)
		require.Equal(t, []string{}, c.Available)
		require.Contains(t, c.Missing, "scp_config")
		require.Equal(t, []string{"cmake-base"}, c.Shared)
		_, err = reader.Lookup(t.Context(), product, "common")
		require.Error(t, err)
	}
	writeManifest(t, root, map[string]string{"PMEngine": pins["PMEngine"]})
	next, err := clientsource.New(root)
	require.NoError(t, err)
	c, err := next.Coverage("scp")
	require.NoError(t, err)
	require.False(t, c.SharedOnly)
	require.True(t, c.PrimaryMissing)
	require.Empty(t, c.Shared)
	require.Empty(t, c.Available)
	for _, product := range []string{"all", "tbsg", "spa", "", "../sslclient"} {
		c, err = reader.Coverage(product)
		require.Error(t, err)
		require.Empty(t, c)
	}
}

func TestCoverageRespectsModuleRoles(t *testing.T) {
	root := t.TempDir()
	inventory(t, root, "gateway-portal", "spa-fw-agent")
	reader, err := clientsource.NewGateway(root)
	require.NoError(t, err)
	portal, err := reader.Coverage("pps")
	require.NoError(t, err)
	require.Equal(t, []string{"gateway-portal"}, portal.Available)
	require.Empty(t, portal.Primary)
	require.Empty(t, portal.Shared)
	spa, err := reader.Coverage("spa")
	require.NoError(t, err)
	require.Equal(t, "spa-firewall", spa.Primary)
	require.True(t, spa.PrimaryMissing)
	require.Equal(t, []string{"spa-fw-agent"}, spa.Available)
	_, err = reader.Coverage("oneconnect")
	require.Error(t, err)
}

func TestCoverageAfterMirrorRelocation(t *testing.T) {
	root := t.TempDir()
	pins := inventory(t, root, "sslclient", "PMEngine", "cmake-base", "SSLProxy")
	reader, err := clientsource.New(root)
	require.NoError(t, err)
	coverage := func() clientsource.Coverage {
		t.Helper()
		c, err := reader.Coverage("sslclient")
		require.NoError(t, err)
		return c
	}
	move := func(repo string) func() {
		t.Helper()
		dir := filepath.Join(root, repo+"-"+pins[repo]+".git")
		require.NoError(t, os.Rename(dir, dir+".moved"))
		return func() { require.NoError(t, os.Rename(dir+".moved", dir)) }
	}
	move("SSLProxy") // Unrelated product, even a broken configured pin stays out of scope.
	require.False(t, coverage().PrimaryMissing)
	restore := move("sslclient")
	c := coverage()
	require.True(t, c.PrimaryMissing)
	require.Empty(t, c.Scope("sslclient"))
	require.Equal(t, "companion", c.Scope("PMEngine"))
	require.Equal(t, "shared", c.Scope("cmake-base"))
	require.NotContains(t, c.Missing, "sslclient")
	require.Equal(t, []string{"sslclient"}, c.Unavailable)
	hits, err := reader.Lookup(t.Context(), "sslclient", "common")
	require.NoError(t, err)
	require.Len(t, hits, 2)
	require.Equal(t, "PMEngine", hits[0].Repo)
	require.Equal(t, "cmake-base", hits[1].Repo)

	move("PMEngine")
	require.True(t, coverage().SharedOnly)
	_, err = reader.Lookup(t.Context(), "sslclient", "common")
	require.Error(t, err)
	restore()
	move("cmake-base")
	require.False(t, coverage().PrimaryMissing)
	require.Empty(t, coverage().Shared)
	require.Equal(t, []string{"PMEngine", "cmake-base"}, coverage().Unavailable)
	hits, err = reader.Lookup(t.Context(), "sslclient", "common")
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "sslclient", hits[0].Repo)
	for _, term := range []string{"", "password=private"} {
		_, err = reader.Lookup(t.Context(), "sslclient", term)
		require.Error(t, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = reader.Lookup(ctx, "sslclient", "common")
	require.Error(t, err)
}

func TestCoverageDetectsDamagedPin(t *testing.T) {
	root := t.TempDir()
	sha := inventory(t, root, "apisix")["apisix"]
	repo := filepath.Join(root, "apisix-"+sha+".git")
	reader, err := clientsource.NewGateway(root)
	require.NoError(t, err)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"--git-dir=" + repo}, args...)...)
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ALLOW_PROTOCOL="}
		out, err := cmd.Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	tree, blob := git("rev-parse", sha+"^{tree}"), git("rev-parse", sha+":client.cpp")
	for k, id := range map[string]string{"commit": sha, "tree": tree, "blob": blob, "ref": ""} {
		t.Run(k, func(t *testing.T) {
			before, err := reader.Coverage("apisix")
			require.NoError(t, err)
			require.Equal(t, []string{"apisix"}, before.Available)
			loc := filepath.Join(repo, "refs", "heads", "snapshot")
			if id != "" {
				loc = filepath.Join(repo, "objects", id[:2], id[2:])
			}
			require.NoError(t, os.Rename(loc, loc+".hidden"))
			t.Cleanup(func() { require.NoError(t, os.Rename(loc+".hidden", loc)) })
			c, err := reader.Coverage("apisix")
			require.NoError(t, err)
			require.Empty(t, c.Available)
			require.Equal(t, []string{"apisix"}, c.Unavailable)
			_, err = reader.Lookup(t.Context(), "apisix", "common")
			require.Error(t, err)
		})
	}
	git("pack-refs", "--all")
	after, err := reader.Coverage("apisix")
	require.NoError(t, err)
	require.Equal(t, []string{"apisix"}, after.Available)
	// A changed loose ref overrides the older packed one.
	require.NoError(t, os.WriteFile(filepath.Join(repo, "refs", "heads", "snapshot"), []byte(tree+"\n"), 0600))
	after, err = reader.Coverage("apisix")
	require.NoError(t, err)
	require.Equal(t, []string{"apisix"}, after.Unavailable)
	_, err = reader.Lookup(t.Context(), "apisix", "common")
	require.Error(t, err)
}

func TestSnapshotsWithoutSearchableTextCannotAuthorizeSharedHits(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		files      []string
	}{
		{"docs", "common", []string{"README.md"}},
		{"empty-tree", "", nil},
		{"empty-file", "", []string{"empty.c"}},
		{"binary", "common\x00binary", []string{"binary.cpp"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeManifest(t, root, map[string]string{
				"sslclient":  snapshotFiles(t, root, "sslclient", tc.text, tc.files...),
				"cmake-base": snapshot(t, root, "cmake-base", "common"),
			})
			r, err := clientsource.New(root)
			require.NoError(t, err)
			c, err := r.Coverage("sslclient")
			require.NoError(t, err)
			require.Empty(t, c.Available)
			require.Empty(t, c.Unavailable)
			require.NotContains(t, c.Missing, "sslclient")
			require.True(t, c.SharedOnly)
			require.Empty(t, c.Scope("cmake-base"))
			raw, err := json.Marshal(c)
			require.NoError(t, err)
			require.Contains(t, string(raw), `"no_source_files":["sslclient"]`)
			hits, err := r.Lookup(t.Context(), "sslclient", "common")
			require.Error(t, err)
			require.Empty(t, hits)
		})
	}
}

func TestSnapshotWithDocsAndCodeKeepsActualSearchScope(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, map[string]string{
		"spa-firewall": snapshot(t, root, "spa-firewall", "dispatchLogin"),
		"spa-kernel":   snapshotFiles(t, root, "spa-kernel", "docsOnly", "README.md"),
	})
	r, err := clientsource.NewGateway(root)
	require.NoError(t, err)
	c, err := r.Coverage("spa")
	require.NoError(t, err)
	require.Equal(t, []string{"spa-firewall"}, c.Available)
	require.Empty(t, c.Scope("spa-kernel"))
	require.Empty(t, c.Unavailable)
	require.False(t, c.PrimaryMissing)
	hits, err := r.Lookup(t.Context(), "spa", "docsOnly")
	require.NoError(t, err)
	require.Empty(t, hits)
	hits, err = r.Lookup(t.Context(), "spa", "dispatchLogin")
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "spa-firewall", hits[0].Repo)
}

func TestUnusableSharedRepoDoesNotDescribeAnAbsentClient(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, map[string]string{
		"cmake-base": snapshotFiles(t, root, "cmake-base", "docs", "README.md"),
		"codesign":   strings.Repeat("a", 40),
	})
	r, err := clientsource.New(root)
	require.NoError(t, err)
	c, err := r.Coverage("sslclient")
	require.NoError(t, err)
	require.Empty(t, c.NoSourceFiles)
	require.Empty(t, c.Unavailable)
	require.False(t, c.SharedOnly)
	require.Contains(t, c.Missing, "sslclient")
}

func TestFilteredLocationsAreNotEmptySource(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, map[string]string{
		"apisix": snapshotFiles(t, root, "apisix", "common", "private_key.hpp"),
	})
	r, err := clientsource.NewGateway(root)
	require.NoError(t, err)
	c, err := r.Coverage("apisix")
	require.NoError(t, err)
	require.Equal(t, []string{"apisix"}, c.Available)
	hits, err := r.Lookup(t.Context(), "apisix", "common")
	require.NoError(t, err)
	require.Empty(t, hits)
}

func TestRepositoryLimitAppliesBeforeCoverageAndLookup(t *testing.T) {
	root := t.TempDir()
	inventory(t, root, "sslclient", "PMEngine", "cmake-base")
	r, err := clientsource.New(root)
	require.NoError(t, err)
	only, err := r.OnlyRepository("sslclient", "pmengine")
	require.NoError(t, err)
	c, err := only.Coverage("sslclient")
	require.NoError(t, err)
	require.Equal(t, []string{"PMEngine"}, c.Available)
	require.Empty(t, c.Shared)
	require.Empty(t, c.Missing)
	require.Equal(t, "companion", c.Scope("PMEngine"))
	hits, err := only.Lookup(t.Context(), "sslclient", "common")
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "PMEngine", hits[0].Repo)
	for _, name := range []string{"cmake-base", "spa-kernel", "not-configured", "../sslclient"} {
		_, err := r.OnlyRepository("sslclient", name)
		require.Error(t, err)
	}
	full, err := r.Coverage("sslclient")
	require.NoError(t, err)
	require.Equal(t, []string{"sslclient", "PMEngine"}, full.Available)
	require.Equal(t, []string{"cmake-base"}, full.Shared)
}
