package source

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/stretchr/testify/require"
)

// Build two immutable objects with no checkout, remote or user configuration.
func fixture(t *testing.T) (string, catalog.Module, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "nsag.git")
	run := func(in string, args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		c.Env = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.test",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.test"}
		c.Stdin = strings.NewReader(in)
		var diagnostics strings.Builder
		c.Stderr = &diagnostics
		out, err := c.Output()
		require.NoError(t, err, diagnostics.String())
		return strings.TrimSpace(string(out))
	}
	run("", "init", "--bare", "--template=", dir)
	git := func(in string, args ...string) string {
		return run(in, append([]string{"--git-dir=" + dir}, args...)...)
	}
	blob := git("package fixture\nfunc LoginCheck() { /* confidential contents */ }\n// other log 诊断日志\n// E[102] E[102]\n", "hash-object", "-w", "--stdin")
	var files string
	for _, name := range []string{"a.ts", "login.lua", "application.yml", "secrets.go", "config.env", "test@corp.tld.go", "bad\nname.go"} {
		files += "100644 blob " + blob + "\t" + name + "\x00"
	}
	tree := git(files, "mktree", "-z")
	commit := git("", "commit-tree", tree, "-m", "fixture")
	other := git("", "commit-tree", git("", "mktree"), "-m", "latest")
	git("", "update-ref", "refs/heads/master", other)
	git("", "replace", commit, other)
	return root, catalog.Module{RepositoryRef: "nsag", Ref: "master", ModuleID: "admin", CommitSHA: commit}, tree
}

func TestReadPinnedLiteralLocationsOnly(t *testing.T) {
	root, module, _ := fixture(t)
	r, err := New(root)
	require.NoError(t, err)
	for query, line := range map[string]int{"LoginCheck": 2, "诊断日志": 3, "E[102]": 4} {
		rows, err := r.Read(t.Context(), module, query)
		require.NoError(t, err)
		require.Equal(t, []Location{{"a.ts", line}, {"login.lua", line}}, rows)
	}
	rows, err := r.Read(t.Context(), module, "Login.*")
	require.NoError(t, err)
	require.Empty(t, rows)
}

func TestDamagedReleaseBlobCannotProveEmptySource(t *testing.T) {
	root, module, tree := fixture(t)
	dir := filepath.Join(root, "nsag.git")
	blob, err := exec.Command("git", "--git-dir="+dir, "rev-parse", tree+":a.ts").Output()
	require.NoError(t, err)
	id := strings.TrimSpace(string(blob))
	file := filepath.Join(dir, "objects", id[:2], id[2:])
	require.NoError(t, os.Remove(file))
	r, err := New(root)
	require.NoError(t, err)
	_, err = r.Read(t.Context(), module, "doesNotExist")
	require.ErrorIs(t, err, unavailable)
	require.NoError(t, os.WriteFile(file, []byte("corrupt"), 0600))
	_, err = r.Read(t.Context(), module, "doesNotExist")
	require.ErrorIs(t, err, unavailable)
}

func TestRefuseUntrustedInputsAndNonCommits(t *testing.T) {
	root, module, tree := fixture(t)
	r, err := New(root)
	require.NoError(t, err)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = r.Read(canceled, module, "LoginCheck")
	require.Error(t, err)
	for _, ref := range []string{"unknown", "../nsag", "NSAG", "nsag.git", "console"} {
		bad := module
		bad.RepositoryRef = ref
		_, err = r.Read(t.Context(), bad, "LoginCheck")
		require.Error(t, err)
		require.NotContains(t, err.Error(), root)
	}
	for _, sha := range []string{tree, "master", "HEAD", "--help", strings.Repeat("0", 40)} {
		bad := module
		bad.CommitSHA = sha
		_, err = r.Read(t.Context(), bad, "LoginCheck")
		require.Error(t, err)
	}
	for _, q := range []string{"", " ", "a", "a\nhello", "b\x00", strings.Repeat("q", 129), "password=confidential"} {
		_, err = r.Read(t.Context(), module, q)
		require.Error(t, err)
	}
	require.NoError(t, os.Symlink(filepath.Join(root, "nsag.git"), filepath.Join(root, "console.git")))
	bad := module
	bad.RepositoryRef = "console"
	_, err = r.Read(t.Context(), bad, "LoginCheck")
	require.Error(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "nsag.git", "objects", "info", "alternates"), []byte("/invalid"), 0600))
	_, err = r.Read(t.Context(), module, "LoginCheck")
	require.Error(t, err)
}

func TestReadReleaseContextContainsBoundedMatchingCode(t *testing.T) {
	root, m, _ := fixture(t)
	r, err := New(root)
	require.NoError(t, err)
	hits, err := r.ReadContext(t.Context(), m, "LoginCheck")
	require.NoError(t, err)
	require.NotEmpty(t, hits)
	for _, h := range hits {
		require.True(t, h.Location.Valid())
		require.Contains(t, h.Excerpt, "LoginCheck")
		require.NotContains(t, h.File, "secrets")
	}
	require.True(t, slices.ContainsFunc(hits, func(h ContextLocation) bool { return h.File == "application.yml" }))
}

func TestVuePanelContextUsesActualAncestorRatherThanComment(t *testing.T) {
	lines := strings.Split(`<template>
<el-collapse-item title="认证和访问控制">
</el-collapse-item>
<el-collapse-item
 title="HTTP参数" name="6">
<el-tab-pane label="请求参数">
<!--其他-->
<el-form-item label="启用x_forwarded_proto">
</el-form-item>
</el-tab-pane>
</el-collapse-item>
<el-collapse-item title="其他">
</el-collapse-item>
</template>`, "\n")
	require.Equal(t, "实际界面父级区块（模板静态标题）：HTTP参数 → 请求参数\n", vuePanelContext(lines, 8))
	require.Equal(t, "实际界面父级区块（模板静态标题）：其他\n", vuePanelContext(lines, 12))
	require.Empty(t, vuePanelContext(lines, 14))
	conditional := []string{`<template v-if="advanced">`, `<el-collapse-item title="HTTP参数">`, `<el-form-item label="开关">`}
	require.Equal(t, "实际界面父级区块（模板静态标题）：HTTP参数\n父级显示条件（模板表达式）：advanced\n", vuePanelContext(conditional, 3))
}
