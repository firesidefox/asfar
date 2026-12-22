package source

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"golang.org/x/sys/unix"
)

type PullResult struct {
	Ref             string `json:"ref"`
	GitRef          string `json:"git_ref"`
	Commit          string `json:"commit"`
	VerifiedModules int    `json:"verified_modules"`
}

var pulling sync.Map

func remoteName(tenant uint64, productID string, b catalog.Resource) string {
	// Changing the remote or ref cannot silently reuse another binding's last pull.
	return fmt.Sprintf("product-%x", sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s", tenant, productID, b.Ref, b.GitURL, remoteRef(b)))))
}

func remoteRef(b catalog.Resource) string {
	if b.GitRef == "" {
		return "HEAD"
	}
	return b.GitRef
}

// A commit can be shared by several release tags and branches. Bind each
// verified ref independently, including its namespace. The prefix separates
// these markers from older caches that only recorded a commit.
func verifiedRef(ref string) string {
	return fmt.Sprintf("refs/verified/ref-%x", sha256.Sum256([]byte(ref)))
}

func online(b catalog.Resource) bool {
	return b.Kind == "repository" && !b.SourceDisabled && b.Ref != "" && b.GitURL != "" && b.ValidRepository()
}

func (r *Reader) remoteGit(ctx context.Context, repo, input string, args ...string) (string, error) {
	options := []string{"-c", "core.hooksPath=/dev/null", "-c", "protocol.allow=never", "-c", "protocol.ssh.allow=always", "-c", "protocol.https.allow=always", "-c", "http.followRedirects=false", "--git-dir=" + repo}
	cmd := exec.CommandContext(ctx, r.git, append(options, args...)...)
	cmd.Dir = r.root
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "SSH_AUTH_SOCK=" + os.Getenv("SSH_AUTH_SOCK"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -o UpdateHostKeys=no -o ConnectTimeout=12"}
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		return "", unavailable
	}
	return strings.TrimSpace(string(out)), nil
}

// Pull is an explicit admin action. It never checks out files or executes
// repository scripts. Readers only see refs that passed the entire pin check.
func (r *Reader) Pull(ctx context.Context, tenant uint64, p catalog.Product, b catalog.Resource, hosts []string) (PullResult, error) {
	var result PullResult
	if tenant == 0 || !p.Enabled || p.ID == "" || !online(b) || !slices.ContainsFunc(hosts, func(h string) bool { return strings.EqualFold(strings.TrimSpace(h), b.GitHost()) }) {
		return result, errors.New("未配置可拉取的仓库或 Git 主机未启用")
	}
	repo := filepath.Join(r.root, remoteName(tenant, p.ID, b)+".git")
	if _, busy := pulling.LoadOrStore(repo, true); busy {
		return result, errors.New("该仓库正在拉取")
	}
	defer pulling.Delete(repo)
	// Scheduled pulls and admin requests may live in different processes.
	// Lock the stable per-repository path before touching incoming refs.
	fd, err := unix.Open(repo+".lock", unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return result, unavailable
	}
	defer unix.Close(fd)
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return result, errors.New("该仓库正在拉取")
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	ctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	git := func(args ...string) (string, error) { return r.remoteGit(ctx, repo, "", args...) }
	pins, count, err := p.ReleasePins(b.Ref)
	if err != nil {
		return result, err
	}
	if _, err := os.Lstat(repo); os.IsNotExist(err) {
		if _, err = git("init", "--quiet", "--bare", "--template="); err != nil {
			return result, unavailable
		}
	}
	if !directory(repo) || !directory(filepath.Join(repo, "objects")) {
		return result, unavailable
	}
	if info, err := os.Lstat(filepath.Join(repo, "config")); err != nil || !info.Mode().IsRegular() {
		return result, unavailable
	}
	args := []string{"fetch", "--quiet", "--atomic", "--depth=1", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--no-auto-maintenance", b.GitURL}
	refs := []string{remoteRef(b)}
	for ref := range pins {
		if ref != refs[0] {
			refs = append(refs, ref)
		}
	}
	slices.Sort(refs[1:])
	var check strings.Builder
	for i, ref := range refs {
		stage := fmt.Sprintf("refs/incoming/%d", i)
		args = append(args, "+"+ref+":"+stage)
		fmt.Fprintln(&check, stage+"^{commit}")
	}
	if _, err := git(args...); err != nil {
		return result, errors.New("Git 拉取失败，请检查仓库权限、网络和引用")
	}
	output, err := r.remoteGit(ctx, repo, check.String(), "cat-file", "--batch-check=%(objectname)")
	shas := strings.Split(output, "\n")
	if err != nil || len(shas) != len(refs) {
		return result, unavailable
	}
	var publish strings.Builder
	verified := make(map[string]bool)
	for i, sha := range shas {
		if !commit.MatchString(sha) {
			return result, unavailable
		}
		if expected, ok := pins[refs[i]]; ok {
			if sha != expected {
				return result, errors.New("远端提交与版本登记不符，已保留原快照")
			}
			marker := verifiedRef(refs[i])
			fmt.Fprintf(&publish, "update %s %s\n", marker, sha)
			verified[marker] = true
		}
	}
	// Drop obsolete release grants in the same transaction as the new
	// branch snapshot. A failed fetch or pin check leaves all grants intact.
	previous, err := git("for-each-ref", "--format=%(refname)", "refs/verified/")
	if err != nil {
		return result, unavailable
	}
	for _, marker := range strings.Fields(previous) {
		key := strings.TrimPrefix(marker, "refs/verified/")
		if !verified[marker] && commit.MatchString(strings.TrimPrefix(key, "ref-")) {
			fmt.Fprintf(&publish, "delete %s\n", marker)
		}
	}
	fmt.Fprintf(&publish, "update refs/published/current %s\n", shas[0])
	if _, err := r.remoteGit(ctx, repo, publish.String(), "update-ref", "--stdin"); err != nil {
		return result, unavailable
	}
	return PullResult{Ref: b.Ref, GitRef: refs[0], Commit: shas[0], VerifiedModules: count}, nil
}

// ReadProduct never contacts the remote. Only a repository-only request
// may use the configured snapshot. A partial release must not fall back.
func (r *Reader) ReadProduct(ctx context.Context, tenant uint64, productID string, b catalog.Resource, m catalog.Module, query string) (string, []Location, error) {
	return r.readProduct(ctx, tenant, productID, b, m, query)
}
func (r *Reader) ReadProductContext(ctx context.Context, tenant uint64, productID string, b catalog.Resource, m catalog.Module, query string) (string, []ContextLocation, error) {
	var hits []ContextLocation
	sha, _, err := r.readProduct(ctx, tenant, productID, b, m, query, &hits)
	return sha, hits, err
}
func (r *Reader) readProduct(ctx context.Context, tenant uint64, productID string, b catalog.Resource, m catalog.Module, query string, snippets ...*[]ContextLocation) (string, []Location, error) {
	if tenant == 0 || productID == "" || !online(b) || m.RepositoryRef != b.Ref {
		return "", nil, unavailable
	}
	name := remoteName(tenant, productID, b)
	repo := filepath.Join(r.root, name+".git")
	if !directory(repo) {
		return "", nil, unavailable
	}
	ref := "refs/published/current"
	pin := strings.ToLower(m.CommitSHA)
	if pin != "" {
		if !catalog.ValidGitRef(m.Ref) || !commit.MatchString(pin) {
			return "", nil, unavailable
		}
		ref = verifiedRef(m.Ref)
	} else if m.Ref != "" || m.ModuleID != "" || !b.Scope.Covers("") {
		return "", nil, unavailable
	}
	sha, err := r.remoteGit(ctx, repo, "", "rev-parse", "--verify", ref+"^{commit}")
	if err != nil || !commit.MatchString(sha) || pin != "" && sha != pin {
		return "", nil, unavailable
	}
	rows, err := r.read(ctx, name, sha, query, false, snippets...)
	return sha, rows, err
}
