package catalog

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/google/uuid"
)

var (
	codePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	refPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	shaPattern  = regexp.MustCompile(`^[a-fA-F0-9]{40}([a-fA-F0-9]{24})?$`)
	nsagVersion = regexp.MustCompile(`^7\.0\.(0|[1-9][0-9]{0,9})\.(0|[1-9][0-9]{0,9})$`)
)

// NSAGIndexRef identifies a standard release in the NSAG distribution manifest.
func NSAGIndexRef(version string) string {
	if !nsagVersion.MatchString(version) {
		return ""
	}
	return "git:release-component-index:" + version
}

func dateOK(s string) bool     { _, err := time.Parse(time.DateOnly, s); return err == nil }
func ValidUsage(s string) bool { return refPattern.MatchString(s) }
func safe(s string) bool       { return !strings.ContainsRune(s, 0) && privacy.Text(s) == s }
func cleanList(items []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range items {
		v = strings.TrimSpace(v)
		if v == "" || !safe(v) {
			return nil, errors.New("请移除空白项或敏感内容")
		}
		if k := strings.ToLower(v); !seen[k] {
			seen[k] = true
			out = append(out, v)
		}
	}
	return out, nil
}
func claimID(id *string, seen map[string]bool) bool {
	if *id == "" {
		*id = uuid.NewString()
	}
	if !refPattern.MatchString(*id) || seen[*id] {
		return false
	}
	seen[*id] = true
	return true
}

// Normalize validates a complete edit. No release, source or review is
// inferred from the ordering of the records.
func Normalize(p *Product) error {
	p.Code = strings.ToUpper(strings.TrimSpace(p.Code))
	p.Name = strings.TrimSpace(p.Name)
	key := strings.ToLower(p.Code)
	if !codePattern.MatchString(key) || p.ID != "" && p.ID != key || p.Name == "" || len([]rune(p.Name)) > 120 {
		return errors.New("请填写有效的产品编码及名称，已有编码不可更改")
	}
	p.ID = key
	if !safe(p.Name) || !safe(p.Owner) || !safe(p.Description) {
		return errors.New("档案不能包含凭据、地址或其他敏感内容")
	}
	var err error
	if p.Aliases, err = cleanList(p.Aliases); err != nil {
		return err
	}
	if p.Models, err = cleanList(p.Models); err != nil {
		return err
	}
	if p.Versions == nil {
		p.Versions = []Version{}
	}
	if p.Resources == nil {
		p.Resources = []Resource{}
	}
	if p.Signatures == nil {
		p.Signatures = []Signature{}
	}
	if p.Compatibilities == nil {
		p.Compatibilities = []Compatibility{}
	}
	bindings := map[[3]string]bool{}
	repos := map[string]Scope{}
	for i := range p.Resources {
		r := &p.Resources[i]
		if !r.ValidRepository() {
			return fmt.Errorf("第 %d 条资源的 Git 地址或引用无效，请使用不含凭据的 HTTPS 或 git@ 地址，以及 HEAD、refs/heads/… 或 refs/tags/…", i+1)
		}
		if r.Purpose == "" {
			r.Purpose = "answer"
		}
		k := [3]string{r.Kind, r.Ref, r.Purpose}
		if !slices.Contains([]string{"document", "faq", "repository", "issue"}, r.Kind) || !refPattern.MatchString(r.Ref) || bindings[k] || r.Purpose != "answer" && !(r.Kind == "document" && r.Purpose == "identify") || r.Scope.Validate() != nil {
			return fmt.Errorf("第 %d 条资源重复，或引用、用途、适用范围无效", i+1)
		}
		bindings[k] = true
		if r.Kind == "repository" {
			repos[r.Ref] = r.Scope
		}
	}
	for i, s := range p.Signatures {
		if !slices.Contains([]string{"menu", "log", "model", "image"}, s.Kind) || strings.TrimSpace(s.Pattern) == "" || !safe(s.Pattern) || s.Scope.Validate() != nil || s.Kind == "image" && !refPattern.MatchString(s.Pattern) || s.EvidenceRef != "" && !refPattern.MatchString(s.EvidenceRef) {
			return fmt.Errorf("第 %d 条识别特征无效", i+1)
		}
	}
	seen := map[string]bool{}
	keys := map[[4]string]bool{}
	for i := range p.Versions {
		v := &p.Versions[i]
		if v.Status == "" {
			v.Status = "draft"
		}
		k := [4]string{v.Version, v.Model, v.Branch, v.Build}
		if !claimID(&v.ID, seen) || keys[k] || (Scope{Include: []string{v.Version}}).Validate() != nil {
			return fmt.Errorf("第 %d 个版本标识无效或重复", i+1)
		}
		keys[k] = true
		if err := validateVersion(v, repos, p.ID); err != nil {
			return fmt.Errorf("版本 %s 的%s", v.Version, err)
		}
	}
	for i := range p.Compatibilities {
		r := &p.Compatibilities[i]
		if r.Status == "" {
			r.Status = "draft"
		}
		if r.Conditions, err = cleanList(r.Conditions); err != nil {
			return err
		}
		if !claimID(&r.ID, seen) || r.RelatedProductID == p.ID || !codePattern.MatchString(r.RelatedProductID) || !ValidUsage(r.Usage) || r.Scope.Validate() != nil || r.RelatedScope.Validate() != nil {
			return fmt.Errorf("第 %d 条兼容关系的产品、用途或范围无效", i+1)
		}
		if !slices.Contains([]string{"draft", "published", "withdrawn"}, r.Status) || !slices.Contains([]string{"supported", "conditional", "unsupported"}, r.Result) || r.Result == "conditional" && len(r.Conditions) == 0 {
			return errors.New("请核对兼容结论并填写适用条件")
		}
		if (r.Status == "published" || r.VerifiedAt != "") && !dateOK(r.VerifiedAt) || (r.Status == "published" || r.EvidenceRef != "") && !refPattern.MatchString(r.EvidenceRef) {
			return errors.New("兼容关系需要有效的验证日期和依据标识")
		}
	}
	return nil
}

func validateVersion(v *Version, repos map[string]Scope, productID string) error {
	if !slices.Contains([]string{"draft", "active", "retired"}, v.Status) || !safe(v.Changes) || !safe(v.Model) || !safe(v.Branch) || !safe(v.Build) {
		return errors.New("状态或说明无效")
	}
	if v.Status != "draft" || v.Series != "" {
		series := Scope{Series: []string{v.Series}}
		if series.Validate() != nil || (Scope{All: true}).Covers(v.Version) && !series.Covers(v.Version) {
			return errors.New("系列与版本不匹配")
		}
	}
	// The NSAG release index can attest distribution without a date or a source binding.
	// Git commit and tag timestamps are not release dates.
	indexed := productID == "nsag" && v.Model == "" && v.Branch == "" && v.Build == "" &&
		v.EvidenceRef != "" && v.EvidenceRef == NSAGIndexRef(v.Version)
	pinnedDeployment := slices.ContainsFunc(v.Modules, func(m Module) bool {
		return m.ModuleID == productID && m.RepositoryRef == productID && m.Ref == "refs/tags/"+v.Version
	})
	needsDate := v.ReleasedAt != "" || v.Status != "draft" && !pinnedDeployment && !indexed
	if needsDate && !dateOK(v.ReleasedAt) || (v.Status != "draft" || v.EvidenceRef != "") && !refPattern.MatchString(v.EvidenceRef) {
		return errors.New("发布日期或依据标识无效")
	}
	seen := map[string]bool{}
	if v.Modules == nil {
		v.Modules = []Module{}
	}
	for _, m := range v.Modules {
		if seen[m.ModuleID] || !refPattern.MatchString(m.ModuleID) || !repos[m.RepositoryRef].Covers(v.Version) || strings.TrimSpace(m.Ref) == "" || strings.ContainsAny(m.Ref, " \r\n:") || !shaPattern.MatchString(m.CommitSHA) {
			return errors.New("模块需要唯一标识、有效仓库绑定、发布标签或分支及完整提交 SHA")
		}
		seen[m.ModuleID] = true
	}
	return nil
}
