package catalog

import (
	"errors"
	"strings"
)

type Selection struct {
	ProductID string   `json:"product_id"`
	ObjectRef string   `json:"object_ref,omitempty"`
	Version   string   `json:"version,omitempty"`
	Role      string   `json:"version_role,omitempty"`
	Refs      []string `json:"evidence_refs,omitempty"`
}

// An observation is established from a trusted message, image or installation
// record. A catalog lookup and the model's tool arguments never establish one.
type Observation struct {
	ProductID          string `json:"product_id"`
	ObjectRef          string `json:"object_ref"`
	Node               string `json:"node,omitempty"`
	Version            string `json:"observed_version"`
	Role               string `json:"version_role"`
	Source             string `json:"source_ref"`
	At                 int64  `json:"observed_at"`
	Model              string `json:"model,omitempty"`
	Branch             string `json:"branch,omitempty"`
	Build              string `json:"build,omitempty"`
	VersionStatus      string `json:"version_status"`
	VersionGranularity string `json:"version_granularity"`
	ReleaseVersion     string `json:"release_version"`
	ResolvedVersionID  string `json:"resolved_version_id"`
}
type Observations []Observation

// Annotate recomputes derived fields from the observed device and role.
// A catalog edit, user correction or conflict must clear previous mappings.
func (site Observations) Annotate(products []Product) {
	for i := range site {
		o := &site[i]
		o.ReleaseVersion, o.ResolvedVersionID = "", ""
		o.VersionStatus, o.VersionGranularity = "unknown", "unknown"
		if o.Source == "" || o.ObjectRef == "" || o.Version == "" {
			continue
		}
		if _, err := site.Resolve(Selection{ProductID: o.ProductID, Role: o.Role, ObjectRef: o.ObjectRef}); err != nil {
			o.VersionStatus = "conflict"
			continue
		}
		o.VersionStatus = "confirmed"
		if strings.HasSuffix(o.Version, ".x") {
			o.VersionGranularity = "series"
			continue
		}
		o.VersionGranularity = "version"
		p, ok := Find(products, o.ProductID)
		if !ok {
			continue
		}
		if v, ok := o.Release(p); ok {
			o.VersionGranularity = "exact"
			o.ReleaseVersion, o.ResolvedVersionID = v.Version, v.ID
		}
	}
}

var ErrSelection = errors.New("请确认设备、版本角色和实际版本")
var ErrSource = errors.New("现场发布或源码模块没有唯一映射")

func (site Observations) Resolve(q Selection) (Observation, error) {
	role := Role(q.Role)
	if !ValidRole(role) || q.ProductID == "" {
		return Observation{}, ErrSelection
	}
	objects := map[string]bool{}
	for _, o := range site {
		if o.ProductID == q.ProductID {
			objects[o.ObjectRef] = true
		}
	}
	ref := q.ObjectRef
	for _, id := range q.Refs {
		found := false
		for _, o := range site {
			// A single message may describe both the primary and standby.
			// An explicit device must still occur in every cited message.
			if q.ObjectRef != "" && q.ObjectRef != o.ObjectRef {
				continue
			}
			if id != "" && id == o.Source && o.ProductID == q.ProductID && Role(o.Role) == role {
				if ref != "" && ref != o.ObjectRef {
					return Observation{}, ErrSelection
				}
				ref = o.ObjectRef
				found = true
			}
		}
		if !found {
			return Observation{}, ErrSelection
		}
	}
	if ref == "" && len(objects) > 1 {
		return Observation{}, ErrSelection
	}
	var match *Observation
	for i, o := range site {
		if o.ProductID != q.ProductID || Role(o.Role) != role || ref != "" && ref != o.ObjectRef {
			continue
		}
		if match != nil || q.Version != "" && o.Version != q.Version {
			return Observation{}, ErrSelection
		}
		match = &site[i]
	}
	if match == nil {
		if q.Version != "" || role != "current" || ref != "" && !objects[ref] {
			return Observation{}, ErrSelection
		}
		return Observation{ProductID: q.ProductID, Role: role, ObjectRef: ref}, nil
	}
	result := *match
	result.Role = role
	return result, nil
}

func (o Observation) Release(p Product) (Version, bool) {
	if !p.Enabled || o.ProductID != p.ID || !ValidRole(o.Role) || o.VersionStatus == "conflict" || o.Version == "" || strings.HasSuffix(o.Version, ".x") || o.Source == "" || o.ObjectRef == "" {
		return Version{}, false
	}
	var match *Version
	for i, v := range p.Versions {
		if v.Status == "draft" || v.Version != o.Version || o.Build != "" && o.Build != v.Build || o.Model != "" && o.Model != v.Model || o.Branch != "" && o.Branch != v.Branch {
			continue
		}
		if match != nil {
			return Version{}, false
		}
		match = &p.Versions[i]
	}
	if match == nil || match.ID == "" || match.Build != o.Build {
		return Version{}, false
	}
	return *match, true
}

func (site Observations) Source(p Product, q Selection, moduleID string) (Module, error) {
	if Role(q.Role) != "current" {
		return Module{}, ErrSource
	}
	o, err := site.Resolve(q)
	if err != nil {
		return Module{}, err
	}
	v, ok := o.Release(p)
	if !ok || moduleID == "" && len(v.Modules) != 1 {
		return Module{}, ErrSource
	}
	for _, m := range v.Modules {
		if moduleID != "" && m.ModuleID != moduleID {
			continue
		}
		for _, r := range p.Resources {
			if r.Kind == "repository" && !r.SourceDisabled && r.Ref == m.RepositoryRef && r.Scope.Covers(v.Version) && shaPattern.MatchString(m.CommitSHA) {
				return m, nil
			}
		}
	}
	return Module{}, ErrSource
}
