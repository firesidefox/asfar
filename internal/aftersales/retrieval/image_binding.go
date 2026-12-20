package retrieval

import (
	"slices"
	"strings"
)

// ImageBinding is a requested publication identity, never a retrieval grant.
type ImageBinding struct {
	ProductID, SourceRef, Revision string
}

// ImageBindingReport contains counts only. Available means a matching
// published source exists, not that a particular turn will cite it.
type ImageBindingReport struct {
	Available  int            `json:"available"`
	Mismatched int            `json:"mismatched"`
	Unverified int            `json:"unverified"`
	Reasons    map[string]int `json:"reasons"`
}

// CheckImageBindings checks the requested sources in one pass over the
// publication. Keep the image IDs, source text and file paths out of the report.
func (e *Engine) CheckImageBindings(images []ImageBinding, versions map[string][]string) ImageBindingReport {
	type source struct{ revision, reason string }
	wanted := map[string]map[string]source{}
	for _, im := range images {
		if wanted[im.ProductID] == nil {
			wanted[im.ProductID] = map[string]source{}
		}
		wanted[im.ProductID][im.SourceRef] = source{reason: "product_unavailable"}
	}
	for _, p := range e.products {
		refs := wanted[p.ID]
		if !p.Enabled || len(refs) == 0 {
			continue
		}
		for ref := range refs {
			kb, id, _ := strings.Cut(ref, "/")
			if kb == "" || id == "" || strings.Contains(id, "/") {
				refs[ref] = source{reason: "unsupported_source"}
			} else {
				refs[ref] = source{reason: "not_published"}
			}
		}
		for i := range p.Bindings {
			b := &p.Bindings[i]
			if b.Purpose != "answer" {
				continue
			}
			for j := range b.Items {
				item := &b.Items[j]
				ref := b.ref(item.ID)
				if _, ok := refs[ref]; !ok || !published(item) {
					continue
				}
				// A Wiki hit can cite its underlying document, never the
				// page itself. Only group D is used by the channel service.
				if e.group != "D" || item.Kind != "document" && item.Kind != "faq" {
					refs[ref] = source{reason: "unsupported_source"}
					continue
				}
				refs[ref] = source{revision: item.Revision, reason: imageScopeReason(b.Scope, item.Scope, versions[p.ID])}
			}
		}
	}
	report := ImageBindingReport{Reasons: map[string]int{}}
	for _, im := range images {
		match := wanted[im.ProductID][im.SourceRef]
		reason := match.reason
		if match.revision != "" && match.revision != im.Revision {
			reason = "revision_mismatch"
		}
		switch reason {
		case "":
			report.Available++
			continue
		case "unsupported_source", "scope_unverified":
			report.Unverified++
		default:
			report.Mismatched++
		}
		report.Reasons[reason]++
	}
	return report
}

// Check both scopes for the same version. With no concrete release, only
// universally applicable material can be positively verified.
func imageScopeReason(binding, item Scope, versions []string) string {
	covers := func(v string) bool { return binding.Covers(v) && item.Covers(v) }
	if covers("") || slices.ContainsFunc(versions, covers) {
		return ""
	}
	// An explicit list is exhaustive. For open ranges an unlisted release
	// may still be eligible, so don't report a proven conflict.
	for _, scope := range []Scope{binding, item} {
		if !scope.All && len(scope.Series) == 0 && scope.From == "" && !slices.ContainsFunc(scope.Include, covers) {
			return "scope_mismatch"
		}
	}
	return "scope_unverified"
}
