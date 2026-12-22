package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
)

type gitImages struct {
	repo      string
	approvals map[string]string
	mu        sync.Mutex
	snapshot  string
	images    []aftersales.PublishedImage
	report    gitImageReport
}

type gitImageReport struct {
	Linked      int `json:"linked"`
	Approved    int `json:"approved"`
	NotApproved int `json:"not_approved"`
	Unavailable int `json:"unavailable"`
}

var gitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
var imageSHA = regexp.MustCompile(`^[0-9a-f]{64}$`)

func newGitImages(repo, manifest string) (*gitImages, string, error) {
	if !filepath.IsAbs(repo) || !filepath.IsAbs(manifest) {
		return nil, "", aftersales.ErrInput
	}
	raw, err := readPublicationFile(manifest, 1<<20)
	if err != nil {
		return nil, "", err
	}
	var approved map[string]string
	if err = json.Unmarshal(raw, &approved); err != nil || approved == nil {
		return nil, "", aftersales.ErrInput
	}
	for p, hash := range approved {
		if p == "" || !imageSHA.MatchString(hash) {
			return nil, "", aftersales.ErrInput
		}
	}
	return &gitImages{repo: repo, approvals: approved}, fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func (g *gitImages) git(ctx context.Context, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "--git-dir=" + g.repo}, args...)...)
	c.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0"}
	c.WaitDelay = time.Second
	return c.Output()
}

func (g *gitImages) read(ctx context.Context, link retrieval.GitImageLink, expected string, remaining int) ([]byte, bool) {
	if !gitSHA.MatchString(link.Commit) {
		return nil, false
	}
	ref := link.Commit + ":" + link.Path
	// Limit before allocating a blob, and require the exact reviewed content.
	size, err := g.git(ctx, "cat-file", "-s", ref)
	n, parseErr := strconv.Atoi(strings.TrimSpace(string(size)))
	if err != nil || parseErr != nil || n <= 0 || n > min(5<<20, remaining) {
		return nil, false
	}
	data, err := g.git(ctx, "cat-file", "blob", ref)
	if err != nil || len(data) != n {
		return nil, false
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != expected {
		return nil, true
	}
	return data, false
}

func (g *gitImages) load(ctx context.Context, id string, e *retrieval.Engine) []aftersales.PublishedImage {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.snapshot == id && id != "" {
		return g.images
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var images []aftersales.PublishedImage
	var report gitImageReport
	remaining := 32 << 20
	for _, link := range e.GitImageLinks() {
		report.Linked++
		expected, ok := g.approvals[link.Path]
		if !ok {
			report.NotApproved++
			continue
		}
		data, changed := g.read(ctx, link, expected, remaining)
		if changed {
			report.NotApproved++
			continue
		}
		base := strings.TrimSuffix(filepath.Base(link.Path), filepath.Ext(link.Path))
		if !publishedImageID.MatchString(base) || len(base) > 64 {
			base = "image"
		}
		id := fmt.Sprintf("gitimg-%s-%x", base, sha256.Sum256([]byte(link.SourceRef+"\x00"+link.Path+"\x00"+link.Commit)))
		im := aftersales.PublishedImage{ID: id, ProductID: link.ProductID, SourceRef: link.SourceRef, Revision: link.Revision, Expires: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), Data: data}
		im.Data = im.SanitizedData()
		if len(im.Data) == 0 || len(im.Data) > remaining {
			report.Unavailable++
			continue
		}
		images = append(images, im)
		remaining -= len(im.Data)
		report.Approved++
	}
	// Retry transient local failures on the next question without withholding
	// otherwise verified images. Unreviewed paths are stable for this snapshot.
	if report.Unavailable == 0 {
		g.snapshot = id
	} else {
		g.snapshot = ""
	}
	g.images, g.report = images, report
	return images
}
