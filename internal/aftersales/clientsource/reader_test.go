package clientsource_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/clientsource"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func snapshot(t *testing.T, root, project, content string) string {
	t.Helper()
	return snapshotFiles(t, root, project, content, "client.cpp", "private_key.hpp")
}

func snapshotFiles(t *testing.T, root, project, content string, files ...string) string {
	t.Helper()
	dir := filepath.Join(root, project+".git")
	git := func(in string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"--git-dir=" + dir}, args...)...)
		cmd.Env = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.test",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.test"}
		cmd.Stdin = strings.NewReader(in)
		out, err := cmd.Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	git("", "init", "--bare", "--template=")
	blob := git(content, "hash-object", "-w", "--stdin")
	var entries string
	for _, file := range files {
		entries += "100644 blob " + blob + "\t" + file + "\n"
	}
	tree := git(entries, "mktree")
	commit := git("", "commit-tree", tree, "-m", "snapshot")
	git("", "update-ref", "refs/heads/snapshot", commit)
	require.NoError(t, os.Rename(dir, filepath.Join(root, project+"-"+commit+".git")))
	return commit
}

func writeManifest(t *testing.T, root string, pins map[string]string) {
	t.Helper()
	data, err := json.Marshal(pins)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "manifest.json"), data, 0600))
}

func TestLookupPinsNamedProductAndOnlyReportsLocations(t *testing.T) {
	root := t.TempDir()
	pins := map[string]string{
		"sslclient": snapshot(t, root, "sslclient", "// info\n// E[42] private context"),
		"SSLProxy":  snapshot(t, root, "SSLProxy", "// E[42]"),
	}
	writeManifest(t, root, pins)
	reader, err := clientsource.New(root)
	require.NoError(t, err)
	hits, err := reader.Lookup(t.Context(), "SSLClient", "E[42]")
	require.NoError(t, err)
	require.Equal(t, []clientsource.Hit{{Repo: "sslclient", Commit: pins["sslclient"][:12], File: "client.cpp", Line: 2}}, hits)
	require.Len(t, reader.Revision(), 64)
	delete(pins, "SSLProxy")
	writeManifest(t, root, pins)
	updated, err := clientsource.New(root)
	require.NoError(t, err)
	require.NotEqual(t, reader.Revision(), updated.Revision())
	old, err := reader.Lookup(t.Context(), "scp", "E[42]")
	require.NoError(t, err)
	require.Len(t, old, 1)
	_, err = updated.Lookup(t.Context(), "scp", "E[42]")
	require.Error(t, err)
}

func TestLookupLegacyClientLiteralsAndExplicitProducts(t *testing.T) {
	root := t.TempDir()
	legacy, err := simplifiedchinese.GBK.NewEncoder().String("证书不存在")
	require.NoError(t, err)
	writeManifest(t, root, map[string]string{
		"PMEngine":   snapshot(t, root, "PMEngine", "// "+legacy),
		"cmake-base": snapshot(t, root, "cmake-base", "// common"),
	})
	reader, err := clientsource.New(root)
	require.NoError(t, err)
	hits, err := reader.Lookup(t.Context(), "sslclient", "证书不存在")
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "PMEngine", hits[0].Repo)
	for _, name := range []string{"", "all", "../sslclient", "oneconnect", "tbsg"} {
		_, err := reader.Lookup(t.Context(), name, "common")
		require.Error(t, err)
	}
	_, err = reader.Lookup(t.Context(), "sslclient", "password=private")
	require.Error(t, err)
}

func TestReaderRejectsUnexpectedPins(t *testing.T) {
	root := t.TempDir()
	for _, pins := range []map[string]string{
		{}, {"sslclient": "main"}, {"../unexpected": strings.Repeat("a", 40)},
	} {
		writeManifest(t, root, pins)
		_, err := clientsource.New(root)
		require.Error(t, err)
	}
}

func TestGatewaySnapshotsStayWithinMappedModule(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, map[string]string{
		"gateway-portal": snapshot(t, root, "gateway-portal", "sampleCall()"),
		"spa-firewall":   snapshot(t, root, "spa-firewall", "sampleCall()"),
	})
	_, err := clientsource.New(root)
	require.Error(t, err)
	reader, err := clientsource.NewGateway(root)
	require.NoError(t, err)
	for key, expected := range map[string]string{"PPS": "gateway-portal", "spa": "spa-firewall"} {
		hits, err := reader.Lookup(t.Context(), key, "sampleCall")
		require.NoError(t, err)
		require.Len(t, hits, 1)
		require.Equal(t, expected, hits[0].Repo)
	}
	for _, product := range []string{"oneconnect", "sslclient", "nsag", "gateway-portal", "vpn"} {
		_, err := reader.Lookup(t.Context(), product, "sampleCall")
		require.Error(t, err)
	}
	writeManifest(t, root, map[string]string{"sslclient": strings.Repeat("1", 40)})
	_, err = clientsource.NewGateway(root)
	require.Error(t, err)
}
