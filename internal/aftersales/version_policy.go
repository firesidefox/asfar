package aftersales

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
)

var versionPolicyIntent = regexp.MustCompile(`发布了[没吗么]|(?:正式|是否|已经)发布|通用(?:主线)?版本|(?:推荐|建议|马上|立即).{0,8}升级|(?:升级|发布)[吗么]`)
var policyVersion = regexp.MustCompile(`\b7\.0\.\d+\.\d+(?:-patch\d+)?\b`)
var policyOtherTask = regexp.MustCompile(`源码|文件|行号|配置|菜单|命令|步骤|端口|登录|报错|故障|日志|兼容|适配|修复|缺陷|(?:如何|怎么|怎样)升级`)

func policyRows(text, version string) [][2]string {
	var result [][2]string
	for line := range strings.SplitSeq(text, "\n") {
		cols := strings.Split(strings.TrimSpace(line), "|")
		if len(cols) != 5 || cols[0] != "" || cols[4] != "" || !strings.Contains(cols[1], "`"+version+"`") {
			continue
		}
		status, note := strings.TrimSpace(cols[2]), strings.TrimSpace(cols[3])
		if status != "" && note != "" {
			result = append(result, [2]string{status, note})
		}
	}
	return result
}

// Use the reviewed support baseline for release policy questions. A feature
// manual can establish a capability without establishing distribution status
// or whether upgrading is currently recommended.
func (tools *turnTools) preloadVersionPolicy(ctx context.Context, p *modelInput) {
	text := tools.message
	versions := policyVersion.FindAllString(text, -1)
	if len(versions) == 0 || !versionPolicyIntent.MatchString(text) || tools.service.cfg.Knowledge == nil ||
		len(p.Manual) > 0 || tools.sourceRequested() || tools.skipRecovery(*p) || !p.onlyProduct("nsag", text) {
		return
	}
	selected := len(p.Defaults) == 1 && p.Defaults[0] == "nsag" || strings.Contains(strings.ToLower(text), "nsag")
	for _, o := range p.Site {
		if o.ProductID != "nsag" {
			return
		}
		selected = true
	}
	if !selected {
		return
	}
	// Product policy is applicable across supported versions. A comparison
	// of releases does not assert that either is installed on a device.
	o := catalog.Observation{ProductID: "nsag", Role: "current"}
	if len(p.Site) == 1 && p.Site[0].VersionStatus != "conflict" && catalog.Role(p.Site[0].Role) == "current" {
		o = p.Site[0]
	}
	q := tools.knowledgeQuery(o, "answer", "版本支持基线")
	match := func(e *retrieval.Evidence) bool {
		if !approvedNSAGDocument(q.ProductID, e) {
			return false
		}
		for _, version := range versions {
			if len(policyRows(e.Excerpt, version)) > 0 {
				return true
			}
		}
		return false
	}
	if len(q.AllowedKBs) == 0 || !tools.service.publicationCurrent(ctx) {
		return
	}
	tools.extraLookup.Do(func() {
		start := time.Now()
		const baseline = "00_产品事实/通用技术/版本支持基线.md"
		page, err := tools.service.cfg.Knowledge.ReadGitDocumentByPath(ctx, q, baseline, 1)
		if err != nil || tools.service.current(ctx, tools.turn) != nil || !tools.service.publicationCurrent(ctx) {
			tools.activity("version_policy_lookup", "unavailable")
			return
		}
		var parts []retrieval.Evidence
		for _, e := range page.Passages {
			if match(&e) {
				parts = append(parts, e)
			}
		}
		tools.documentsRead("read_document", "ok", start, parts, 0, 0)
		for _, e := range parts {
			tools.retainOriginal(q, &e)
			p.Manual = append(p.Manual, manualSection{ID: e.ID, DocumentID: e.DocumentID, Title: e.Title, Text: e.Excerpt})
		}
		if len(parts) == 0 {
			tools.activity("version_policy_lookup", "no_exact_row")
			return
		}
		tools.activity("version_policy_lookup", "matched")
	})
}

// Release status and support policy are structured facts. Return the exact
// visible table rows for a policy-only question, without allowing a model's
// paraphrase to introduce an unverified release recommendation.
func (tools *turnTools) checkedVersionPolicy(p modelInput) string {
	text := tools.message
	if !versionPolicyIntent.MatchString(text) || policyOtherTask.MatchString(text) ||
		strings.Contains(text, "支持") && !strings.Contains(text, "抗量子") && !strings.Contains(text, "版本支持") {
		return ""
	}
	versions := policyVersion.FindAllString(text, -1)
	if len(versions) == 0 || len(versions) > 5 || len(p.Manual) == 0 {
		return ""
	}
	seen := map[string]bool{}
	var lines, ids []string
	for _, version := range versions {
		if seen[version] {
			continue
		}
		seen[version] = true
		var row [2]string
		var ref string
		for _, part := range p.Manual {
			c, ok := tools.evidence[part.ID]
			if !ok || !c.original || !approvedNSAGDocument(c.product, &c.item) || !strings.Contains(c.item.Title, "版本支持基线") {
				return ""
			}
			for _, next := range policyRows(c.item.Excerpt, version) {
				if row != [2]string{} && row != next {
					return ""
				}
				row, ref = next, part.ID
			}
		}
		if ref == "" {
			return ""
		}
		lines = append(lines, "**"+version+"**　"+row[0]+"。"+row[1])
		ids = append(ids, ref)
	}
	tools.citations("version_policy_check", "accepted", time.Time{}, ids)
	return strings.Join(lines, "\n\n") + "〔nsag · 版本支持基线.md〕"
}
