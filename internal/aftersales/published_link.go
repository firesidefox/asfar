package aftersales

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/types"
)

// PublishedLink is a pinned delivery resource. Only the operator supplies
// addresses. Neither a URL in a document nor an SDK reply registers a link.
type PublishedLink struct {
	ProductID string `json:"product_id"`
	SourceRef string `json:"source_ref"`
	Revision  string `json:"revision"`
	Title     string `json:"title"`
	URL       string `json:"url"`
}

var (
	publishedURL = regexp.MustCompile(`^https://(?:[A-Za-z0-9][A-Za-z0-9-]*\.)+[a-zA-Z]{2,}/[A-Za-z0-9._~/-]+$`)
	teamSpaceURL = regexp.MustCompile(`^https://alidocs\.dingtalk\.com/i/nodes/[A-Za-z0-9_-]+\?utm_scene=team_space$`)
	linkTitle    = regexp.MustCompile(`^[\p{Han}A-Za-z0-9][\p{Han}A-Za-z0-9 ._（）·+&-]{0,99}$`)
)

func (l PublishedLink) Valid() bool {
	if l.ProductID == "" || l.SourceRef == "" || l.Revision == "" || !linkTitle.MatchString(l.Title) ||
		privacy.Text(l.Title) != l.Title || len(l.URL) > 1024 || !(publishedURL.MatchString(l.URL) || teamSpaceURL.MatchString(l.URL)) {
		return false
	}
	u, err := url.Parse(l.URL)
	return err == nil && u.JoinPath().String() == l.URL
}

func validLinks(links []PublishedLink) bool {
	seen := make(map[[4]string]bool)
	for _, l := range links {
		key := [4]string{l.ProductID, l.SourceRef, l.Revision, l.Title}
		if !l.Valid() || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

func LoadPublishedLinks(path string) ([]PublishedLink, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrInput
	}
	defer f.Close()
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) > limit {
		return nil, ErrInput
	}
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	var links []PublishedLink
	if decoder.Decode(&links) != nil || links == nil || decoder.Decode(new(any)) != io.EOF || !validLinks(links) {
		return nil, ErrInput
	}
	return links, nil
}

// Store a one-based index only. The immutable manifest participates in
// the same snapshot check as publication changes and repeated replies.
func (tools *turnTools) replyLink(ids []string) int {
	selected := 0
	for _, id := range ids {
		c := tools.evidence[id]
		e := c.item
		if !e.Readable || e.SourceType != "document" || e.ReviewStatus != "approved" {
			continue
		}
		for i, l := range tools.service.cfg.ReplyLinks {
			const suffix = "](" + types.RedactedMemoryPlaceholder
			if l.ProductID != c.product || l.SourceRef != e.SourceRef || l.Revision != e.SourceRevision ||
				!(strings.Contains(e.Excerpt, "["+l.Title+suffix) || strings.Contains(e.Excerpt, "[《"+l.Title+"》"+suffix)) {
				continue
			}
			if selected != 0 && selected != i+1 && tools.service.cfg.ReplyLinks[selected-1].URL != l.URL {
				return 0
			}
			selected = i + 1
		}
	}
	return selected
}
