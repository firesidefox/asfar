package source

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/stretchr/testify/require"
)

func remoteFixture(t *testing.T) (*Reader, string, catalog.Product, catalog.Resource, catalog.Module) {
	t.Helper()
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
	m.Ref = "refs/tags/v1"
	require.NoError(t, exec.Command("git", "--git-dir="+remote, "update-ref", m.Ref, m.CommitSHA).Run())
	b := catalog.Resource{Kind: "repository", Ref: "nsag", GitURL: "https://git.test/org/nsag.git", GitRef: m.Ref, Scope: catalog.Scope{All: true}}
	p := catalog.Product{ID: "gateway", Enabled: true, Resources: []catalog.Resource{b}, Versions: []catalog.Version{{Version: "1.0", Status: "published", Modules: []catalog.Module{m}}}}
	return r, remote, p, b, m
}

func TestPullProductAndVerifyBeforePublishing(t *testing.T) {
	r, remote, p, b, m := remoteFixture(t)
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
	require.NoError(t, exec.Command("git", "--git-dir="+remote, "update-ref", m.Ref, strings.TrimSpace(string(other))).Run())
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
	sha, rows, err := r.ReadProduct(ctx, 7, p.ID, b, head, "LoginCheck")
	require.Equal(t, branch.Commit, sha)
	require.Empty(t, rows)
	require.ErrorContains(t, err, "没有可检索的源码文本")
	require.Error(t, read(7, p.ID, b, m))
	require.NoError(t, exec.Command("git", "--git-dir="+remote, "update-ref", "refs/heads/master", pSHA).Run())
	branch, err = r.Pull(ctx, 7, p, b, []string{"git.test"})
	require.NoError(t, err)
	require.Equal(t, pSHA, branch.Commit)
	m.CommitSHA = pSHA
	require.NoError(t, read(7, p.ID, b, head))
}

func TestPullDefersDraftTagUntilRelease(t *testing.T) {
	r, remote, p, b, release := remoteFixture(t)
	ctx := t.Context()
	p.Versions[0].Status = "active"
	next := release
	next.Ref = "refs/tags/v2"
	p.Versions = append(p.Versions, catalog.Version{Version: "2.0", Status: "draft", Modules: []catalog.Module{next}})
	read := func(m catalog.Module) error {
		_, _, err := r.ReadProduct(ctx, 7, p.ID, b, m, "LoginCheck")
		return err
	}
	result, err := r.Pull(ctx, 7, p, b, []string{"git.test"})
	require.NoError(t, err)
	require.Equal(t, 1, result.VerifiedModules)
	require.NoError(t, read(release))
	require.Error(t, read(next))

	for _, status := range []string{"active", "retired"} {
		p.Versions[1].Status = status
		_, err = r.Pull(ctx, 7, p, b, []string{"git.test"})
		require.Error(t, err, "missing %s tag must block publication", status)
		require.NoError(t, read(release))
		require.NoError(t, read(catalog.Module{RepositoryRef: b.Ref}))
		require.Error(t, read(next))
	}
	require.NoError(t, exec.Command("git", "--git-dir="+remote, "update-ref", next.Ref, next.CommitSHA).Run())
	result, err = r.Pull(ctx, 7, p, b, []string{"git.test"})
	require.NoError(t, err)
	require.Equal(t, 2, result.VerifiedModules)
	require.NoError(t, read(next))
}

func TestPullDraftOnlyPublishesRepositorySnapshot(t *testing.T) {
	r, _, p, b, draft := remoteFixture(t)
	ctx := t.Context()
	p.Versions[0].Status = "draft"
	result, err := r.Pull(ctx, 7, p, b, []string{"git.test"})
	require.NoError(t, err)
	require.Zero(t, result.VerifiedModules)
	sha, _, err := r.ReadProduct(ctx, 7, p.ID, b, catalog.Module{RepositoryRef: b.Ref}, "LoginCheck")
	require.NoError(t, err)
	require.Equal(t, draft.CommitSHA, sha)
	// Matching the repository's configured tag does not verify a draft release.
	_, _, err = r.ReadProduct(ctx, 7, p.ID, b, draft, "LoginCheck")
	require.Error(t, err)
}

func TestProductSourceRequiresCurrentRefAndCommit(t *testing.T) {
	r, remote, p, b, release := remoteFixture(t)
	ctx := t.Context()
	pull := func() error {
		_, err := r.Pull(ctx, 7, p, b, []string{"git.test"})
		return err
	}
	read := func(m catalog.Module) error {
		_, _, err := r.ReadProduct(ctx, 7, p.ID, b, m, "LoginCheck")
		return err
	}
	require.NoError(t, pull())
	require.NoError(t, read(release))
	alias := release
	alias.Ref = "refs/heads/v1"
	require.Error(t, read(alias), "a tag is not a branch even if it names the same commit")
	for _, partial := range []catalog.Module{
		{RepositoryRef: b.Ref, Ref: release.Ref},
		{RepositoryRef: b.Ref, CommitSHA: release.CommitSHA},
		{RepositoryRef: b.Ref, ModuleID: release.ModuleID},
	} {
		require.Error(t, read(partial), "partial release must not use branch snapshot")
	}

	// A failed refresh must leave both the previous release and branch intact.
	p.Versions = append(p.Versions, catalog.Version{Version: "2.0", Modules: []catalog.Module{alias}})
	require.Error(t, pull())
	require.NoError(t, read(release))
	require.NoError(t, read(catalog.Module{RepositoryRef: b.Ref}))
	require.Error(t, read(alias))
	require.NoError(t, exec.Command("git", "--git-dir="+remote, "update-ref", alias.Ref, alias.CommitSHA).Run())
	require.NoError(t, pull())
	require.NoError(t, read(alias))
	require.NoError(t, read(release))

	// Removing one release must not remove the other one's grant.
	p.Versions = p.Versions[1:]
	require.NoError(t, pull())
	require.Error(t, read(release))
	require.NoError(t, read(alias))
	p.Versions = nil
	require.NoError(t, pull())
	require.Error(t, read(alias))
	require.NoError(t, read(catalog.Module{RepositoryRef: b.Ref}))
}

func TestLegacyCommitOnlyMarkerCannotValidateATag(t *testing.T) {
	r, _, p, b, release := remoteFixture(t)
	ctx := t.Context()
	p.Versions = nil
	_, err := r.Pull(ctx, 7, p, b, []string{"git.test"})
	require.NoError(t, err)
	repo := filepath.Join(r.root, remoteName(7, p.ID, b)+".git")
	_, err = r.remoteGit(ctx, repo, "", "update-ref", "refs/verified/"+release.CommitSHA, release.CommitSHA)
	require.NoError(t, err)
	_, err = r.remoteGit(ctx, repo, "", "update-ref", "refs/verified/unrelated", release.CommitSHA)
	require.NoError(t, err)
	_, _, err = r.ReadProduct(ctx, 7, p.ID, b, release, "LoginCheck")
	require.Error(t, err)
	p.Versions = []catalog.Version{{Version: "1.0", Modules: []catalog.Module{release}}}
	_, err = r.Pull(ctx, 7, p, b, []string{"git.test"})
	require.NoError(t, err)
	_, _, err = r.ReadProduct(ctx, 7, p.ID, b, release, "LoginCheck")
	require.NoError(t, err)
	_, err = r.remoteGit(ctx, repo, "", "show-ref", "--verify", "refs/verified/"+release.CommitSHA)
	require.Error(t, err)
	_, err = r.remoteGit(ctx, repo, "", "show-ref", "--verify", "refs/verified/unrelated")
	require.NoError(t, err)
}
