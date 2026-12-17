package catalog

import "slices"

type Pair struct {
	ProductID          string `json:"product_id"`
	RelatedProductID   string `json:"related_product_id"`
	Usage              string `json:"usage"`
	Version            string `json:"version,omitempty"`
	VersionRole        string `json:"version_role,omitempty"`
	ObjectRef          string `json:"object_ref,omitempty"`
	RelatedVersion     string `json:"related_version,omitempty"`
	RelatedVersionRole string `json:"related_version_role,omitempty"`
	RelatedObjectRef   string `json:"related_object_ref,omitempty"`
}

type Verification struct {
	Pair
	Status     string   `json:"status"`
	Result     string   `json:"result,omitempty"`
	Conditions []string `json:"conditions,omitempty"`
	Evidence   []Proof  `json:"evidence,omitempty"`
	Missing    []string `json:"missing,omitempty"`
}

type Proof struct {
	Ref        string `json:"evidence_ref"`
	VerifiedAt string `json:"verified_at"`
}

func Find(products []Product, id string) (Product, bool) {
	for _, p := range products {
		if p.ID == id && p.Enabled {
			return p, true
		}
	}
	return Product{}, false
}

func Role(role string) string {
	if role == "" {
		return "current"
	}
	return role
}
func ValidRole(role string) bool {
	return slices.Contains([]string{"current", "previous", "target"}, Role(role))
}

// Check scans the complete authoritative set before any ranking or budget.
// Neither a reverse relation nor a FAQ about a similar case can verify a pair.
func Check(products []Product, q Pair) Verification {
	q.VersionRole = Role(q.VersionRole)
	q.RelatedVersionRole = Role(q.RelatedVersionRole)
	v := Verification{Pair: q, Status: "needs_verification"}
	p, ok := Find(products, q.ProductID)
	_, related := Find(products, q.RelatedProductID)
	if !ok || !related || q.ProductID == q.RelatedProductID || q.Usage == "" || !ValidRole(q.VersionRole) || !ValidRole(q.RelatedVersionRole) {
		v.Missing = []string{"product_or_usage"}
		return v
	}
	var coverage, partial []Compatibility
	for _, record := range p.Compatibilities {
		if record.Status != "published" || record.Usage != q.Usage || record.RelatedProductID != q.RelatedProductID {
			continue
		}
		if !record.Scope.Overlaps(q.Version) || !record.RelatedScope.Overlaps(q.RelatedVersion) {
			continue
		}
		v.Evidence = append(v.Evidence, Proof{record.EvidenceRef, record.VerifiedAt})
		if record.Scope.Covers(q.Version) && record.RelatedScope.Covers(q.RelatedVersion) {
			coverage = append(coverage, record)
		} else {
			partial = append(partial, record)
		}
	}
	if len(v.Evidence) == 0 {
		v.Missing = []string{"verified_report"}
		return v
	}
	agrees := func(a, b Compatibility) bool { return a.Result == b.Result && slices.Equal(a.Conditions, b.Conditions) }
	for _, record := range coverage {
		if !agrees(record, coverage[0]) {
			v.Status = "conflict"
			return v
		}
	}
	for _, record := range partial {
		if len(coverage) > 0 && agrees(record, coverage[0]) {
			continue
		}
		if !record.Scope.Covers(q.Version) && !slices.Contains(v.Missing, "version") {
			v.Missing = append(v.Missing, "version")
		}
		if !record.RelatedScope.Covers(q.RelatedVersion) && !slices.Contains(v.Missing, "related_version") {
			v.Missing = append(v.Missing, "related_version")
		}
	}
	if len(v.Missing) == 0 && len(coverage) > 0 {
		v.Status = "verified"
		v.Result = coverage[0].Result
		v.Conditions = coverage[0].Conditions
	}
	return v
}
