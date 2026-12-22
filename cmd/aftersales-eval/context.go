package main

import (
	"errors"
	"strconv"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
)

type turn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// Keep the current question as OriginalQuestion for FAQ exclusions. Only the
// search terms receive OCR and prior user text, with newest questions first.
func (c evalCase) contextualQuery(products []catalog.Product, q retrieval.Query) (retrieval.Query, error) {
	add := func(text string) bool {
		remaining := 4096 - len(q.Query) - 1
		if remaining <= 0 || text == "" {
			return false
		}
		if len(text) > remaining {
			q.Query += "\n" + strings.ToValidUTF8(text[:remaining], "")
			return false // Never infer a version from a truncated user message.
		}
		q.Query += "\n" + text
		return true
	}
	switch c.ImageStatus {
	case "", "none", "unavailable":
	case "ocr":
		add(strings.TrimSpace(privacy.Text(c.ImageText)))
	default:
		return q, errors.New("截图字段无效")
	}
	var history []string
	for i := len(c.History) - 1; i >= 0; i-- {
		h := c.History[i]
		switch h.Role {
		case "user":
			text := strings.TrimSpace(privacy.Text(h.Text))
			if add(text) {
				history = append(history, text)
			}
		case "assistant":
		default:
			return q, errors.New("历史消息角色无效")
		}
	}
	if len(history) > 0 && q.Version == "" && catalog.Role(q.VersionRole) == "current" {
		q.Version = currentVersion(products, q.ProductID, history, q.OriginalQuestion)
	}
	return q, nil
}

// A history export has no trusted device binding. Require a single current
// version of the requested product, with no unresolved change of device.
func currentVersion(products []catalog.Product, id string, newestFirst []string, question string) string {
	var site catalog.Observations
	want := catalog.Selection{ProductID: id, Role: "current"}
	for i := len(newestFirst) - 1; i >= 0; i-- {
		text, at := newestFirst[i], int64(len(newestFirst)-i)
		source := strconv.Itoa(i + 1)
		if corrected, ok := site.Correct(products, text, source, at); ok {
			site = corrected
			continue
		}
		prior, err := site.Resolve(want)
		if err != nil {
			return ""
		}
		observed := catalog.Observe(products, text, source, at)
		for _, o := range observed {
			if o.ProductID == id && o.Role == "current" && o.Version != "" && prior.Version != "" && o.Version != prior.Version {
				return ""
			}
		}
		site = site.Merge(observed)
	}
	o, err := site.Resolve(want)
	if err != nil || o.Source == "" || strings.HasSuffix(o.Version, ".x") {
		return ""
	}
	// A current-turn version belongs in the case's explicit version field.
	// Do not silently carry over a prior version after a new mention or edit.
	if _, corrected := site.Correct(products, question, "current", int64(len(newestFirst)+1)); corrected {
		return ""
	}
	for _, latest := range catalog.Observe(products, question, "current", int64(len(newestFirst)+1)) {
		if latest.ProductID == id && (latest.ObjectRef != o.ObjectRef || latest.Version != "") {
			return ""
		}
	}
	return o.Version
}
