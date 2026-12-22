package aftersales

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/types"
)

// PublishedLink is a pinned delivery resource. Only the operator supplies
// addresses. Neither a URL in a document nor an SDK reply registers a link.
type PublishedLink struct {
	ProductID string `json:"product_id"`
	SourceRef string `json:"source_ref"`
	Revision  string `json:"revision"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Version   string `json:"version,omitempty"`
	Section   string `json:"section,omitempty"`
}

var (
	publishedURL = regexp.MustCompile(`^https://(?:[A-Za-z0-9][A-Za-z0-9-]*\.)+[a-zA-Z]{2,}/[A-Za-z0-9._~/-]+$`)
	teamSpaceURL = regexp.MustCompile(`^https://alidocs\.dingtalk\.com/i/nodes/[A-Za-z0-9_-]+\?utm_scene=team_space$`)
	linkTitle    = regexp.MustCompile(`^[\p{Han}A-Za-z0-9][\p{Han}A-Za-z0-9 ._（）·+&-]{0,99}$`)
	linkVersion  = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+){1,6}$`)
	linkRequest  = regexp.MustCompile(`资料|文档|手册|指标|对照表|链接|发一下|发给|发我|说明书|操作卡`)
)

func (l PublishedLink) Valid() bool {
	if l.Version != "" && !linkVersion.MatchString(l.Version) ||
		l.Section != "" && (!linkTitle.MatchString(l.Section) || privacy.Text(l.Section) != l.Section) {
		return false
	}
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

// A document can mention a deployment guide and an unrelated fault on
// the same page. Match the quoted section in both the passage and the
// final answer, never the previous draft or a generated source label.
func quotesSection(text, section string) bool {
	for _, label := range quotedMenu.FindAllString(inlineText(text), -1) {
		if menuLabelFormat.Replace(label) == "「"+menuLabelFormat.Replace(section)+"」" {
			return true
		}
	}
	return false
}

// Store a one-based index only. The immutable manifest participates in
// the same snapshot check as publication changes and repeated replies.
func (tools *turnTools) replyLink(ids []string, text string) int {
	selected, ambiguous := tools.linkFromCitations(ids, text)
	if selected != 0 || ambiguous || !linkRequest.MatchString(tools.question+"\n"+tools.message) {
		return selected
	}
	// A user asking for a document or reference can be given the unique
	// approved link in the same already opened original. The model may
	// have cited its table or procedure instead of the adjacent link line.
	var related []string
	for id, candidate := range tools.evidence {
		if !candidate.original || candidate.item.DocumentID == "" {
			continue
		}
		for _, usedID := range ids {
			used := tools.evidence[usedID]
			if used.original && used.product == candidate.product && used.role == candidate.role && used.object == candidate.object &&
				used.item.DocumentID == candidate.item.DocumentID && used.item.ApplicableTo == candidate.item.ApplicableTo {
				related = append(related, id)
				break
			}
		}
	}
	slices.Sort(related)
	selected, _ = tools.linkFromCitations(related, text)
	return selected
}

func (tools *turnTools) linkFromCitations(ids []string, text string) (int, bool) {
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
				l.Version != "" && (c.role != "current" || l.Version != e.ApplicableTo) ||
				l.Section != "" && (!quotesSection(e.Excerpt, l.Section) || !quotesSection(text, l.Section)) ||
				!(strings.Contains(e.Excerpt, "["+l.Title+suffix) || strings.Contains(e.Excerpt, "[《"+l.Title+"》"+suffix)) {
				continue
			}
			if selected != 0 && selected != i+1 && tools.service.cfg.ReplyLinks[selected-1].URL != l.URL {
				return 0, true
			}
			selected = i + 1
		}
	}
	return selected, false
}
