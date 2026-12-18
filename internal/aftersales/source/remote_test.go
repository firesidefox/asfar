package source

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/stretchr/testify/require"
)

func TestPullProductAndVerifyBeforePublishing(t *testing.T) {
	root, m, _ := fixture(t)
	r, err := New(root)
	require.NoError(t, err)
	// Redirect the test host to a private fixture only in this test's git binary.
	git := filepath.Join(root, "git-test")
	require.NoError(t, os.WriteFile(git, []byte(`#!/bin/sh
exec "`+r.git+`" -c protocol.file.allow=always -c "url.file://`+root+`/.insteadOf=https://git.test/org/" "$@"
`), 0700))
	r.git = git
	remote := filepath.Join(root, "nsag.git")
	tag := func(sha string) {
		require.NoError(t, exec.Command("git", "--git-dir="+remote, "update-ref", "refs/tags/v1", sha).Run())
	}
	tag(m.CommitSHA)
	m.Ref = "refs/tags/v1"
	b := catalog.Resource{Kind: "repository", Ref: "nsag", GitURL: "https://git.test/org/nsag.git", GitRef: m.Ref, Scope: catalog.Scope{All: true}}
	p := catalog.Product{ID: "gateway", Enabled: true, Resources: []catalog.Resource{b}, Versions: []catalog.Version{{Version: "1.0", Status: "published", Modules: []catalog.Module{m}}}}
	ctx := t.Context()
	for _, hosts := range [][]string{nil, {"test"}, {"git.test.other"}} {
		_, err := r.Pull(ctx, 7, p, b, hosts)
		require.Error(t, err)
	}
	for range 2 {
		res, err := r.Pull(ctx, 7, p, b, []string{"git.test"})
		require.NoError(t, err)
		require.Equal(t, 1, res.VerifiedModules)
		require.Equal(t, m.CommitSHA, res.Commit)
	}
	read := func(tenant uint64, product string, binding catalog.Resource, module catalog.Module) error {
		sha, rows, err := r.ReadProduct(ctx, tenant, product, binding, module, "LoginCheck")
		if err == nil {
			require.Equal(t, m.CommitSHA, sha)
			require.Len(t, rows, 2)
		}
		return err
	}
	head := catalog.Module{RepositoryRef: b.Ref}
	require.NoError(t, read(7, p.ID, b, m))
	require.NoError(t, read(7, p.ID, b, head))
	require.Error(t, read(8, p.ID, b, m))
	require.Error(t, read(7, "other", b, m))
	for _, field := range []string{"url", "ref", "disabled"} {
		changed := b
		switch field {
		case "url":
			changed.GitURL = "https://git.test/org/other.git"
		case "ref":
			changed.GitRef = "HEAD"
		case "disabled":
			changed.SourceDisabled = true
		}
		require.Error(t, read(7, p.ID, changed, m))
	}
	// A moved release tag must not activate the new snapshot.
	other, err := exec.Command("git", "--git-dir="+remote, "rev-parse", "refs/heads/master").Output()
	require.NoError(t, err)
	tag(strings.TrimSpace(string(other)))
	_, err = r.Pull(ctx, 7, p, b, []string{"git.test"})
	require.Error(t, err)
	require.NoError(t, read(7, p.ID, b, head))
	require.NoError(t, read(7, p.ID, b, m))
	pSHA := m.CommitSHA
	m.CommitSHA = strings.TrimSpace(string(other))
	require.Error(t, read(7, p.ID, b, m))

	// A product without any registered releases can use a branch. It must
	// track later branch updates without treating them as version evidence.
	b.GitRef = "refs/heads/master"
	p.Versions = nil
	p.Resources = []catalog.Resource{b}
	branch, err := r.Pull(ctx, 7, p, b, []string{"git.test"})
	require.NoError(t, err)
	require.Equal(t, 0, branch.VerifiedModules)
	require.Equal(t, strings.TrimSpace(string(other)), branch.Commit)
	require.Error(t, read(7, p.ID, b, m))
	require.NoError(t, exec.Command("git", "--git-dir="+remote, "update-ref", "refs/heads/master", pSHA).Run())
	branch, err = r.Pull(ctx, 7, p, b, []string{"git.test"})
	require.NoError(t, err)
	require.Equal(t, pSHA, branch.Commit)
	m.CommitSHA = pSHA
	require.NoError(t, read(7, p.ID, b, head))
}
