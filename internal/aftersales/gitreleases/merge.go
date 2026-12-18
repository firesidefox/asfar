// Package gitreleases imports verified NSAG release-component-index snapshots.
package gitreleases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
)

// Report counts entries in the index, including previously imported mappings.
type Report struct {
	Versions     int `json:"versions"`
	Released     int `json:"released"`
	Drafts       int `json:"drafts"`
	Repositories int `json:"repositories"`
	Mappings     int `json:"mappings"`
	Unresolved   int `json:"unresolved"`
	Missing      int `json:"missing"`
}

var (
	repositories = []string{"nsag", "console", "trp", "vpn", "rms", "pps", "kms", "netman", "dms", "tunnel-proxy", "ipsecvpn"}
	versionRE    = regexp.MustCompile(`^7\.0\.(0|[1-9][0-9]{0,9})\.(0|[1-9][0-9]{0,9})$`)
)

type indexFile struct {
	Schema     int `json:"schema_version"`
	Deployment struct {
		Repository string `json:"source_repository"`
	} `json:"deployment"`
	Releases map[string]release `json:"releases"`
}

type release struct {
	Distribution string `json:"distribution_status"`
	Evidence     string `json:"distribution_evidence"`
	Ref          string `json:"product_ref"`
	SHA          string `json:"product_commit"`
	Components   map[string]struct {
		Status string `json:"status"`
		Ref    string `json:"source_ref"`
		SHA    string `json:"source_commit"`
	} `json:"components"`
}

// Merge never changes p on failure. New versions have no ID until center
// checks existing children and assigns IDs as part of the save.
func Merge(ctx context.Context, p *catalog.Product, index []byte, sourceRoot string) (Report, error) {
	if p == nil || !strings.EqualFold(p.Code, "NSAG") || p.ID != "" && p.ID != "nsag" || sourceRoot == "" {
		return Report{}, errors.New("需要 NSAG 产品及本地源码根目录")
	}
	var file indexFile
	if json.Unmarshal(index, &file) != nil || file.Schema != 1 || file.Deployment.Repository != "NSAG" || len(file.Releases) == 0 {
		return Report{}, errors.New("无效的 NSAG 版本清单")
	}
	versions, resources := slices.Clone(p.Versions), slices.Clone(p.Resources)
	checks := map[string][]catalog.Module{}
	report := Report{Versions: len(file.Releases)}
	for _, number := range slices.Sorted(maps.Keys(file.Releases)) {
		r := file.Releases[number]
		if !versionRE.MatchString(number) || r.Ref != "refs/tags/"+number {
			return Report{}, errors.New("无效的 NSAG 部署版本或标签")
		}
		for name := range r.Components {
			if !slices.Contains(repositories[1:], name) {
				return Report{}, fmt.Errorf("%s 包含未知组件", number)
			}
		}
		i := slices.IndexFunc(versions, func(v catalog.Version) bool {
			return v.Version == number && v.Model == "" && v.Build == "" && v.Branch == ""
		})
		if i < 0 {
			i = len(versions)
			versions = append(versions, catalog.Version{Version: number, Status: "draft"})
		}
		v := &versions[i]
		if v.Series == "" {
			v.Series = "7.0.x"
		}
		indexRef := "git:release-component-index:" + number
		if v.EvidenceRef == "" {
			v.EvidenceRef = indexRef
		}
		// Legacy status and Git tags alone do not establish delivery.
		switch r.Distribution {
		case "released":
			if strings.TrimSpace(r.Evidence) == "" {
				return Report{}, fmt.Errorf("%s 缺少正式发布依据", number)
			}
			if v.Status == "draft" || v.Status == "" {
				v.Status = "active"
			}
			report.Released++
		case "unknown", "unreleased", "development", "project_branch", "undelivered":
			// A published identity cannot silently return to draft. Stop
			// on contradictory index evidence before changing the catalog.
			if v.EvidenceRef == indexRef && v.Status == "active" {
				return Report{}, fmt.Errorf("%s 的交付状态与既有发布记录冲突，请核实发布依据", number)
			}
			report.Drafts++
		default:
			return Report{}, fmt.Errorf("%s 的发布状态无效", number)
		}
		v.Modules = slices.Clone(v.Modules)
		for _, name := range repositories {
			ref, sha := r.Ref, r.SHA
			if name != "nsag" {
				c, present := r.Components[name]
				switch {
				case !present || c.Status == "absent_from_manifest":
					report.Missing++
					continue
				case c.Status == "unresolved":
					report.Unresolved++
					continue
				case c.Status == "resolved":
					ref, sha = c.Ref, c.SHA
				default:
					return Report{}, fmt.Errorf("%s 组件 %s 的解析状态无效", number, name)
				}
			}
			m := catalog.Module{ModuleID: name, RepositoryRef: name, Ref: ref, CommitSHA: sha}
			if err := mergeModule(v, &resources, m); err != nil {
				return Report{}, err
			}
			checks[name] = append(checks[name], m)
			report.Mappings++
		}
	}
	for _, name := range repositories {
		if pins := checks[name]; len(pins) != 0 {
			if err := verify(ctx, sourceRoot, name, pins); err != nil {
				return Report{}, err
			}
			report.Repositories++
		}
	}
	p.Versions, p.Resources = versions, resources
	return report, nil
}

func mergeModule(v *catalog.Version, resources *[]catalog.Resource, m catalog.Module) error {
	i := slices.IndexFunc(v.Modules, func(pin catalog.Module) bool { return pin.ModuleID == m.ModuleID })
	if i < 0 {
		v.Modules = append(v.Modules, m)
	} else if prior := v.Modules[i]; prior.RepositoryRef != m.RepositoryRef || !strings.EqualFold(prior.CommitSHA, m.CommitSHA) {
		return fmt.Errorf("%s 的 %s 源码快照冲突，拒绝替换", v.Version, m.ModuleID)
	}
	for i := range *resources {
		r := &(*resources)[i]
		if r.Kind != "repository" || r.Ref != m.RepositoryRef {
			continue
		}
		if !r.Scope.Covers(v.Version) {
			r.Scope.Include = append(slices.Clone(r.Scope.Include), v.Version)
			if !r.Scope.Covers(v.Version) {
				return fmt.Errorf("%s 已明确排除版本 %s", r.Ref, v.Version)
			}
		}
		return nil
	}
	*resources = append(*resources, catalog.Resource{Kind: "repository", Ref: m.RepositoryRef, Purpose: "answer",
		Scope: catalog.Scope{Include: []string{v.Version}}})
	return nil
}
