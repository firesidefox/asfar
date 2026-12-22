package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestGitImagesFollowPublishedCommitAndApproval(t *testing.T) {
	_, _, raw := publicationImageFixture(t)
	repo := t.TempDir()
	git := func(args ...string) string {
		c := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := c.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("config", "user.name", "test")
	git("config", "user.email", "test@example.invalid")
	folder := "00_产品事实/系统"
	file := folder + "/image.png"
	require.NoError(t, os.MkdirAll(filepath.Join(repo, folder), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(repo, file), raw, 0600))
	git("add", ".")
	git("commit", "-qm", "original")
	first := git("rev-parse", "HEAD")
	var replacement bytes.Buffer
	require.NoError(t, png.Encode(&replacement, image.NewGray(image.Rect(0, 0, 3, 3))))
	require.NoError(t, os.WriteFile(filepath.Join(repo, file), replacement.Bytes(), 0600))
	git("add", ".")
	git("commit", "-qm", "changed")
	second := git("rev-parse", "HEAD")
	manifest := filepath.Join(t.TempDir(), "approvals.json")
	encoded, err := json.Marshal(map[string]string{file: fmt.Sprintf("%x", sha256.Sum256(raw))})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifest, encoded, 0600))
	loader, _, err := newGitImages(filepath.Join(repo, ".git"), manifest)
	require.NoError(t, err)
	engine := func(commit string) *retrieval.Engine {
		body := "<img src='image.png'>"
		item := retrieval.Item{ID: "chunk", DocumentID: "doc", GitPath: folder + "/guide.md", GitPart: 1, Original: body, Title: "guide", Content: body, Revision: "r1", Approved: true, Scope: retrieval.Scope{All: true}}
		e, err := retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{KBID: "kb", GitCommit: commit, Scope: retrieval.Scope{All: true}, Items: []retrieval.Item{item}}}}})
		require.NoError(t, err)
		return e
	}
	images := loader.load(t.Context(), "first", engine(first))
	require.Len(t, images, 1)
	require.Equal(t, "kb/chunk", images[0].SourceRef)
	require.Equal(t, 1, loader.report.Approved)
	require.Empty(t, loader.load(t.Context(), "second", engine(second)))
	require.Equal(t, 1, loader.report.NotApproved)
	require.Len(t, loader.load(t.Context(), "restore", engine(first)), 1)
}
