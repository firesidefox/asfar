// Package gitreleases imports verified NSAG release-component-index snapshots.
package gitreleases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
)

// Mappings counts in-scope bindings, including previous imports. Repositories
// counts only the local mirrors verified during this run.
type Report struct {
	Versions     int `json:"versions"`
	Released     int `json:"released"`
	Drafts       int `json:"drafts"`
	Repositories int `json:"repositories"`
	Mappings     int `json:"mappings"`
	Unresolved   int `json:"unresolved"`
	Missing      int `json:"missing"`
}

var repositories = []string{"nsag", "console", "trp", "vpn", "rms", "pps", "kms", "netman", "dms", "tunnel-proxy", "ipsecvpn"}

func bindings(p catalog.Product) map[string]catalog.Resource {
	result := map[string]catalog.Resource{}
	for _, r := range p.Resources {
		if r.Kind == "repository" && !r.SourceDisabled && slices.Contains(repositories, r.Ref) {
			result[r.Ref] = r
		}
	}
	return result
}

// LocalModules selects the fixed mirrors for the fetch step. Product-managed
// remotes are fetched separately by an explicit admin action.
func LocalModules(p catalog.Product) []string {
	modules := []string{}
	for name, r := range bindings(p) {
		if r.GitURL == "" {
			modules = append(modules, name)
		}
	}
	slices.Sort(modules)
	return modules
}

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

func readIndex(index []byte) (indexFile, error) {
	var file indexFile
	if json.Unmarshal(index, &file) != nil || file.Schema != 1 || file.Deployment.Repository != "NSAG" || len(file.Releases) == 0 {
		return indexFile{}, errors.New("无效的 NSAG 版本清单")
	}
	for number, r := range file.Releases {
		if catalog.NSAGIndexRef(number) == "" || r.Ref != "refs/tags/"+number || !shaRE.MatchString(r.SHA) {
			return indexFile{}, errors.New("无效的 NSAG 部署版本、标签或提交")
		}
		for name := range r.Components {
			if !slices.Contains(repositories[1:], name) {
				return indexFile{}, fmt.Errorf("%s 包含未知组件", number)
			}
		}
	}
	return file, nil
}

// LocalVersions applies the importer's scope rules to the incoming releases,
// including versions not yet in the product catalog. Keep empty selections
// explicit so the fetcher can distinguish them from a missing binding.
func LocalVersions(p catalog.Product, index []byte) (map[string][]string, error) {
	file, err := readIndex(index)
	if err != nil {
		return nil, err
	}
	versions := slices.Sorted(maps.Keys(file.Releases))
	result := map[string][]string{}
	for name, r := range bindings(p) {
		if r.GitURL != "" {
			continue
		}
		if err := r.Scope.Validate(); err != nil {
			return nil, err
		}
		result[name] = []string{}
		for _, version := range versions {
			if r.Scope.Covers(version) {
				result[name] = append(result[name], version)
			}
		}
	}
	return result, nil
}

// Merge never changes p on failure. New versions have no ID until center
// checks existing children and assigns IDs as part of the save.
func Merge(ctx context.Context, p *catalog.Product, index []byte, sourceRoot string) (Report, error) {
	if p == nil || !strings.EqualFold(p.Code, "NSAG") || p.ID != "" && p.ID != "nsag" {
		return Report{}, errors.New("需要 NSAG 产品")
	}
	file, err := readIndex(index)
	if err != nil {
		return Report{}, err
	}
	versions, resources := slices.Clone(p.Versions), bindings(*p)
	checks := map[string][]catalog.Module{}
	// A remote pull must be able to verify every version of a tag against one
	// commit. Do not publish a new immutable mapping that would prevent a pull.
	remotePins := map[[2]string]string{}
	for _, v := range versions {
		for _, pin := range v.Modules {
			if resources[pin.RepositoryRef].GitURL != "" {
				remotePins[[2]string{pin.RepositoryRef, pin.Ref}] = pin.CommitSHA
			}
		}
	}
	report := Report{Versions: len(file.Releases)}
	for _, number := range slices.Sorted(maps.Keys(file.Releases)) {
		r := file.Releases[number]
		indexRef := catalog.NSAGIndexRef(number)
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
			binding, ok := resources[name]
			if !ok || !binding.Scope.Covers(number) {
				continue
			}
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
			prior := slices.IndexFunc(v.Modules, func(pin catalog.Module) bool { return pin.ModuleID == name })
			if prior >= 0 {
				pin := v.Modules[prior]
				// The index does not manage a custom repository or remote ref.
				if pin.RepositoryRef != name || binding.GitURL != "" && pin.Ref != ref {
					continue
				}
				if !strings.EqualFold(pin.CommitSHA, sha) {
					return Report{}, fmt.Errorf("%s 的 %s 源码快照冲突，拒绝替换", number, name)
				}
			}
			if binding.GitURL == "" {
				checks[name] = append(checks[name], m)
			} else if prior < 0 {
				key := [2]string{name, ref}
				if existing := remotePins[key]; existing != "" && !strings.EqualFold(existing, sha) {
					return Report{}, fmt.Errorf("%s 的 %s 远程标签与已登记提交冲突", number, name)
				}
				remotePins[key] = sha
			}
			if prior < 0 {
				if !tagRE.MatchString(ref) || !catalog.ValidGitRef(ref) || !shaRE.MatchString(sha) {
					return Report{}, fmt.Errorf("%s 包含无效标签或提交 SHA", name)
				}
				v.Modules = append(v.Modules, m)
			}
			report.Mappings++
		}
	}
	for _, name := range repositories {
		if pins := checks[name]; len(pins) != 0 {
			if sourceRoot == "" {
				return Report{}, errors.New("请指定已绑定仓库的本地源码根目录")
			}
			if err := verify(ctx, sourceRoot, name, pins); err != nil {
				return Report{}, err
			}
			report.Repositories++
		}
	}
	p.Versions = versions
	return report, nil
}
