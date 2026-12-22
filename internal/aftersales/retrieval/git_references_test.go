package retrieval_test

import (
	"path"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/gitlinks"
	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestGitReferencePageFollowsPublishedSkillLinksOnly(t *testing.T) {
	const skill = ".agents/skills/nsag-admin/SKILL.md"
	const own = ".agents/skills/nsag-admin/references/guide.md"
	const peer = ".agents/skills/nsag-version/references/check.md"
	lib, err := r.NewLibrary(map[string]string{
		skill: "[步骤](references/guide.md) [重复](references/guide.md#步骤) [缺失](references/missing.md)\n" +
			"[版本](../nsag-version/references/check.md#确认) [伪造](../nsag-version/references/../SKILL.md)\n" +
			"[未发布技能](../nsag-other/references/test.md) [越界](../../../AGENTS.md) [脚本](references/run.sh)",
		own: "步骤", peer: "版本", "AGENTS.md": "入口",
		".agents/skills/nsag-version/SKILL.md":         "版本核查",
		".agents/skills/nsag-admin/references/run.sh":  "不可运行",
		".agents/skills/nsag-other/references/test.md": "未登记",
		"other/SKILL.md": "[步骤](references/guide.md)",
	})
	require.NoError(t, err)
	page, err := lib.ReadReference("./"+skill, 1, 1)
	require.NoError(t, err)
	require.Equal(t, skill, page.SkillPath)
	require.Equal(t, []string{own}, page.Related)
	require.Equal(t, 2, page.NextStart)
	page, err = lib.ReadReference(skill, page.NextStart, 120)
	require.NoError(t, err)
	require.Equal(t, []string{peer}, page.Related)
	require.Zero(t, page.NextStart)
	for _, name := range []string{own, peer, "other/SKILL.md", "AGENTS.md"} {
		page, err = lib.ReadReference(name, 1, 120)
		require.NoError(t, err)
		require.Empty(t, page.SkillPath)
		require.Empty(t, page.Related)
	}
	_, err = lib.ReadReference(".agents/skills/nsag-admin/../nsag-version/references/check.md", 1, 120)
	require.Error(t, err)
}

func TestReferenceGuidesFollowVisibleMarkdownOnly(t *testing.T) {
	const dir = ".agents/skills/nsag-admin/"
	const target = dir + "references/check.md"
	for _, tc := range []struct{ file, prefix string }{
		{dir + "SKILL.md", "references/"},
		{dir + "references/guide.md", "./"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			link := "[核对](" + tc.prefix + "check.md)"
			files := map[string]string{dir + "SKILL.md": "入口", target: "检查项"}
			files[tc.file] = strings.Join([]string{
				"~~~", link, "~~~", "`" + link + "`", "!" + link,
				"缺少标签](" + tc.prefix + "check.md)", "\\" + link,
				"[越界](../references/check.md) `" + link + "`",
				link, link + " " + link,
			}, "\n")
			lib, err := r.NewLibrary(files)
			require.NoError(t, err)
			for start := 2; start <= 10; start++ {
				page, err := lib.ReadReference(tc.file, start, 1)
				require.NoError(t, err)
				if start < 9 {
					require.Empty(t, page.Related, "unexpected navigation on line %d", start)
				} else {
					require.Equal(t, []string{target}, page.Related)
				}
			}
		})
	}
}

func TestReferenceCatalogAndGuidesRequireReadableEntrypoints(t *testing.T) {
	const dir = ".agents/skills/nsag-admin/"
	const peer = ".agents/skills/nsag-peer/"
	b := gitReferenceBinding("git")
	oversized := strings.Repeat("甲", 12000)
	b.GitReferences[dir+"SKILL.md"] = "[太长](references/long.md) [同级](references/ok.md) [其他](../nsag-peer/references/other.md)"
	b.GitReferences[dir+"references/long.md"] = oversized
	b.GitReferences[dir+"references/ok.md"] = "正常"
	b.GitReferences[peer+"SKILL.md"] = oversized
	b.GitReferences[peer+"references/other.md"] = "正常"
	e, err := r.New([]r.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	q := r.Query{ProductID: "nsag", Purpose: "answer"}
	t.Run("catalog", func(t *testing.T) {
		_, skills := e.GitGuide(q)
		require.Equal(t, []string{"nsag-admin"}, skills)
		require.Equal(t, skills, e.GitPublication().Skills)
	})
	t.Run("targets", func(t *testing.T) {
		page, err := e.ReadGitReference(q, dir+"SKILL.md", 1, 120)
		require.NoError(t, err)
		require.Equal(t, []string{dir + "references/ok.md"}, page.Related)
	})
}

func TestGitReferenceSkillOpensModuleRegistryOnVisiblePageOnly(t *testing.T) {
	const skill = ".agents/skills/nsag-diagnostic-next-action/SKILL.md"
	const registry = "00_产品事实/产品模块/_MODULE_REGISTRY.toml"
	const link = "[模块事实](../../../" + registry + ")"
	for _, tc := range []struct {
		body string
		want []string
	}{
		{"可用登记表", []string{registry}},
		{"", nil},
		{strings.Repeat("甲", 12000), nil},
	} {
		lib, err := r.NewLibrary(map[string]string{
			skill:    "~~~\n" + link + "\n~~~\n" + link + " " + link,
			registry: tc.body,
		})
		require.NoError(t, err)
		first, err := lib.ReadReference(skill, 1, 3)
		require.NoError(t, err)
		require.Empty(t, first.Related)
		second, err := lib.ReadReference(skill, first.NextStart, 1)
		require.NoError(t, err)
		require.Equal(t, tc.want, second.Related)
		require.Empty(t, second.Documents)
	}
}

func TestGitReferenceRegistryResolvesOnlyVisiblePublishedFactFiles(t *testing.T) {
	const base = "00_产品事实/产品模块/"
	const registry = base + "_MODULE_REGISTRY.toml"
	const spa = base + "SPA/_FACTS.toml"
	const pps = base + "PPS/_FACTS.toml"
	const link = "fact_file = \"" + spa + "\""
	lib, err := r.NewLibrary(map[string]string{
		registry: strings.Join([]string{
			"# " + link, "sample = \"" + spa + "\"", "fact_file = \"" + base + "Spa/_FACTS.toml\"",
			"fact_file = \"" + base + "SPA/../SPA/_FACTS.toml\"", "fact_file = \"" + base + "RMS/_FACTS.toml\"",
			"summary = \"【已隐藏】", link, link, "fact_file = \"" + pps + "\"",
		}, "\n"),
		spa: "SPA", pps: "PPS", base + "RMS/_FACTS.toml": "",
		"00_产品事实/其他/_MODULE_REGISTRY.toml": link,
	})
	require.NoError(t, err)
	page, err := lib.ReadReference(registry, 1, 6)
	require.NoError(t, err)
	require.Empty(t, page.Related)
	page, err = lib.ReadReference(registry, page.NextStart, 2)
	require.NoError(t, err)
	require.Equal(t, []string{spa}, page.Related)
	require.Empty(t, page.Documents)
	page, err = lib.ReadReference(registry, page.NextStart, 1)
	require.NoError(t, err)
	require.Equal(t, []string{pps}, page.Related)
	page, err = lib.ReadReference("00_产品事实/其他/_MODULE_REGISTRY.toml", 1, 1)
	require.NoError(t, err)
	require.Empty(t, page.Related)
}

func TestGitReferencePageLinksPublishedGuidesWithinOneSkill(t *testing.T) {
	const skill = ".agents/skills/nsag-version-capability-verification/"
	const refs = skill + "references/"
	const playbook = refs + "claim-evidence-playbook.md"
	const release = refs + "source-and-release-identity.md"
	const acquire = refs + "version-evidence-acquisition.md"
	lib, err := r.NewLibrary(map[string]string{
		skill + "SKILL.md": "版本核查",
		playbook: "[身份](source-and-release-identity.md) [重复](source-and-release-identity.md)\n" +
			"[身份](source-and-release-identity.md) [补丁](version-evidence-acquisition.md#某个补丁是否安装过)",
		release: "[取证](version-evidence-acquisition.md) [部署](claim-evidence-playbook.md#部署安装与升级能力) " +
			"[重复](claim-evidence-playbook.md#共同-git-取证) [重复](claim-evidence-playbook.md)",
		acquire: "[组件](source-and-release-identity.md#设备当前组件)",
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		file string
		want []string
	}{
		{playbook, []string{release, acquire}},
		{release, []string{acquire, playbook}},
		{acquire, []string{release}},
	} {
		page, err := lib.ReadReference(tc.file, 1, 120)
		require.NoError(t, err)
		require.Empty(t, page.SkillPath)
		require.Equal(t, tc.want, page.Related)
	}
	first, err := lib.ReadReference(playbook, 1, 1)
	require.NoError(t, err)
	require.Equal(t, []string{release}, first.Related)
	require.Equal(t, 2, first.NextStart)
}

func TestGitReferenceGuideLinksRejectOtherScopesAndUnpublishedFiles(t *testing.T) {
	const dir = ".agents/skills/nsag-admin/references/"
	const peer = ".agents/skills/nsag-peer/"
	const link = "[同级](./check.md)"
	lib, err := r.NewLibrary(map[string]string{
		".agents/skills/nsag-admin/SKILL.md": "入口",
		dir + "guide.md": "[自身](guide.md) [缺失](missing.md) [空](empty.md) [脚本](tool.sh) " +
			"[越界](../SKILL.md) [跨技能](../../nsag-peer/references/peer.md) " +
			"[子目录](sub/check.md) [返回](../references/check.md)",
		dir + "other.md": link, dir + "check.md": "已发布", dir + "empty.md": "",
		dir + "tool.sh": link, dir + "sub/guide.md": link, dir + "sub/check.md": "子目录",
		peer + "SKILL.md": "另一个技能", peer + "references/peer.md": "其他手册",
		".agents/skills/nsag-orphan/references/guide.md": link,
		".agents/skills/nsag-orphan/references/check.md": "无技能入口",
	})
	require.NoError(t, err)
	for _, file := range []string{dir + "guide.md", dir + "tool.sh", dir + "sub/guide.md",
		".agents/skills/nsag-orphan/references/guide.md"} {
		page, err := lib.ReadReference(file, 1, 120)
		require.NoError(t, err)
		require.Empty(t, page.Related, file)
	}
	page, err := lib.ReadReference(dir+"other.md", 1, 120)
	require.NoError(t, err)
	require.Equal(t, []string{dir + "check.md"}, page.Related)
}

func TestGitReferencePageResumesAtFirstOmittedLine(t *testing.T) {
	long := strings.Repeat("甲", 11995)
	lib, err := r.NewLibrary(map[string]string{"guide": long + "\r\n内容\n\n末尾", "exact": strings.Repeat("文", 11998) + "\n"})
	require.NoError(t, err)
	first, err := lib.ReadReference("guide", 1, 120)
	require.NoError(t, err)
	require.Equal(t, "1 "+long, first.Text)
	require.Equal(t, 2, first.NextStart)
	second, err := lib.ReadReference("guide", first.NextStart, 2)
	require.NoError(t, err)
	require.Equal(t, "2 内容\n3 ", second.Text)
	require.Equal(t, 4, second.NextStart)
	last, err := lib.ReadReference("guide", second.NextStart, 120)
	require.NoError(t, err)
	require.Equal(t, "4 末尾", last.Text)
	require.Zero(t, last.NextStart)
	for _, start := range []int{1, 2} {
		page, err := lib.ReadReference("exact", start, 120)
		require.NoError(t, err)
		require.Zero(t, page.NextStart)
	}
}

func gitReferenceBinding(kb string) r.Binding {
	return r.Binding{KBID: kb, Scope: all,
		Items:         []r.Item{gitPart("part", "manual", "00_产品事实/说明.md", "正常发布的操作说明")},
		GitReferences: map[string]string{"AGENTS.md": kb + " 规则", "00_产品事实/模块.toml": "referenceonly"},
	}
}

func TestGitReferenceOpensVerifiedAnchorAndHeadingAliases(t *testing.T) {
	b := gitReferenceBinding("git")
	const guide = ".agents/skills/nsag-check/SKILL.md"
	b.GitReferences[guide] = "[显式](../../../guide.md#menu-1) [章节](../../../guide.md#管理---host) [简写](../../../guide.md#管理-host) [另一节](../../../guide.md#验证--回退) [未确认](../../../guide.md#管理--host)"
	a := gitPart("a", "ops", "guide.md", "## 概述\n\n")
	x := gitPart("x", "ops", "guide.md", "<a id=\"menu-1\"></a>\n\n## 管理 - HOST\n")
	y := gitPart("y", "ops", "guide.md", "## 验证 & 回退\n")
	a.GitPart, x.GitPart, y.GitPart = 1, 2, 3
	b.Items = append(b.Items, a, x, y)
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	q := r.Query{ProductID: "nsag", Purpose: "answer"}
	page, err := e.ReadGitReference(q, guide, 1, 120)
	require.NoError(t, err)
	require.Equal(t, []r.RelatedDocument{
		{DocumentID: "ops", Title: "ops.md", Anchor: "menu-1", Start: 2},
		{DocumentID: "ops", Title: "ops.md", Anchor: "管理---host", Start: 2},
		{DocumentID: "ops", Title: "ops.md", Anchor: "管理-host", Start: 2},
		{DocumentID: "ops", Title: "ops.md", Anchor: "验证--回退", Start: 3},
		{DocumentID: "ops", Title: "ops.md"},
	}, page.Documents)
}

func TestGitReferenceLinksOpenOnlyVisibleOriginals(t *testing.T) {
	const skill = ".agents/skills/nsag-check/SKILL.md"
	const guide = ".agents/skills/nsag-check/references/guide.md"
	const doc = "00_产品事实/认证与登录.md"
	const dest = "../../../../" + doc
	b := gitReferenceBinding("git")
	b.GitReferences[skill] = "[登录](../../../" + doc + ")"
	b.GitReferences[guide] = "准备\n~~~\n[示例](" + dest + ")\n~~~\n[入口](" + dest + "#用户登录) [重复](" + dest + "#用户登录)\n[全文](" + dest + ")"
	b.GitReferences["AGENTS.md"] = "[登录](" + doc + ")"
	a := gitPart("a", "auth", doc, "第一段。\n")
	z := gitPart("z", "auth", doc, "## 用户登录\n第二段。")
	a.GitPart, z.GitPart = 1, 2
	a.Scope = r.Scope{Include: []string{"7.0.29.2"}}
	z.Scope = a.Scope
	b.Items = append(b.Items, a, z)
	build := func(bindings ...r.Binding) *r.Engine {
		e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: bindings}})
		require.NoError(t, err)
		return e
	}
	e := build(b)
	q := r.Query{ProductID: "nsag", Version: "7.0.29.2", Purpose: "answer"}
	read := func(e *r.Engine, file string, start, limit int) []r.RelatedDocument {
		page, err := e.ReadGitReference(q, file, start, limit)
		require.NoError(t, err)
		return page.Documents
	}
	full := r.RelatedDocument{DocumentID: "auth", Title: "auth.md"}
	section := r.RelatedDocument{DocumentID: "auth", Title: "auth.md", Anchor: "用户登录", Start: 2}
	require.Equal(t, []r.RelatedDocument{full}, read(e, "./"+skill, 1, 1))
	require.Equal(t, []r.RelatedDocument{full}, read(e, "AGENTS.md", 1, 1))
	require.Empty(t, read(e, guide, 3, 1), "start inside a code block")
	require.Empty(t, read(e, guide, 1, 4))
	require.Equal(t, []r.RelatedDocument{section}, read(e, guide, 5, 1))
	require.Equal(t, []r.RelatedDocument{section, full}, read(e, guide, 1, 120))
	page, err := e.ReadGitDocument(t.Context(), q, "auth", 2)
	require.NoError(t, err)
	require.Equal(t, z.Original, page.Passages[0].Excerpt)
	for _, v := range []string{"", "7.0.28.9", "7.0.x"} {
		q.Version = v
		require.Empty(t, read(e, "AGENTS.md", 1, 1))
		require.Empty(t, read(e, guide, 1, 120))
	}
	q.Version = "7.0.29.2"
	q.AllowedKBs = []string{}
	_, err = e.ReadGitReference(q, skill, 1, 1)
	require.Error(t, err)
	q.AllowedKBs = nil
	other := r.Binding{KBID: "other", Scope: all, Items: []r.Item{gitPart("other", "auth", "other.md", "同 ID 异库")}}
	require.Empty(t, read(build(other, b), skill, 1, 1), "ambiguous read_document ID")
	q.AllowedKBs = []string{"git"}
	require.Equal(t, []r.RelatedDocument{full}, read(build(other, b), skill, 1, 1))
	q.AllowedKBs = nil
	other.Items = []r.Item{gitPart("id", "neighbor", doc, "另一库同名")}
	base := b
	base.Items = b.Items[:1]
	require.Empty(t, read(build(base, other), skill, 1, 1))
	copy := b
	copy.Items = append(append([]r.Item(nil), b.Items...), other.Items...)
	require.Empty(t, read(build(copy), skill, 1, 1), "ambiguous path")
	b.Items[2].Approved = false
	require.Empty(t, read(build(b), skill, 1, 1), "partial approval")
	require.Empty(t, read(build(b), "AGENTS.md", 1, 1), "partial approval")
	b.Items[2].Approved = true
	b.Items[2].Original = ""
	require.Empty(t, read(build(b), skill, 1, 1), "no original")
}

func TestGitReferenceMaterialNavigation(t *testing.T) {
	const doc = "00_产品事实/产品模块/TRP/HTTP反向代理资源配置项.md"
	const material = "10_现场支持/售后支持/Runbook/代理与访问/_素材/反向代理切换慢深层执行素材.md"
	const design = "00_产品事实/产品模块/TRP/source-material/需求/历史配置.md"
	const registry = "00_产品事实/产品模块/_MODULE_REGISTRY.toml"
	b := gitReferenceBinding("git")
	part := gitPart("field", "trp", doc, "## 后端请求头\n核对实际生效的请求头。")
	part.Scope = r.Scope{Include: []string{"7.0.29.2"}}
	b.Items = append(b.Items, part)
	link := "[字段](../../../../../" + doc + "#后端请求头)"
	b.GitReferences[material] = strings.Join([]string{
		"~~~", link, "~~~", "!" + link, "`" + link + "`", "[外部](https://example.com/" + doc + ")",
		"[越界](../../../../../../" + doc + ")", "[脚本](run.sh)", "[同级线索](其他素材.md)", link + " " + link,
	}, "\n")
	b.GitReferences[path.Dir(material)+"/其他素材.md"] = "原始记录"
	b.GitReferences[design] = "[字段](../../HTTP反向代理资源配置项.md)"
	b.GitReferences[registry] = "登记表"
	b.GitReferences["AGENTS.md"] = "[登记表](" + registry + ") [字段](" + doc + ")"
	// A valid destination alone cannot turn another source into a navigator.
	for _, file := range []string{"README.md", "other/_素材/说明.md", "00_产品事实/示例.md", "10_现场支持/_素材/数据.json"} {
		b.GitReferences[file] = "[字段](" + strings.Repeat("../", strings.Count(file, "/")) + doc + ")"
	}
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	q := r.Query{ProductID: "nsag", Purpose: "answer", Version: "7.0.29.2"}
	read := func(file string, start, limit int) r.ReferencePage {
		t.Helper()
		page, err := e.ReadGitReference(q, file, start, limit)
		require.NoError(t, err)
		require.Empty(t, page.SkillPath)
		return page
	}
	for file := range b.GitReferences {
		if file != "AGENTS.md" && file != material && file != design {
			require.Empty(t, read(file, 1, 120).Documents, file)
		}
	}
	require.Equal(t, []string{registry}, read("AGENTS.md", 1, 120).Related)
	require.Equal(t, []r.RelatedDocument{{DocumentID: "trp", Title: "trp.md"}}, read(design, 1, 120).Documents)
	first := read(material, 2, 8)
	require.Empty(t, first.Documents)
	require.Empty(t, first.Related)
	require.Equal(t, 10, first.NextStart)
	page := read(material, first.NextStart, 1)
	require.Equal(t, []r.RelatedDocument{{DocumentID: "trp", Title: "trp.md", Start: 1, Anchor: "后端请求头"}}, page.Documents)
	require.NotContains(t, page.Text, "核对实际生效")
	q.Version = "7.0.21.27"
	require.Empty(t, read(material, 1, 120).Documents)
	q.Version, q.AllowedKBs = "7.0.29.2", []string{"other"}
	_, err = e.ReadGitReference(q, material, 1, 120)
	require.ErrorIs(t, err, r.ErrGitReferences)
}

func TestLinkedSupportingMaterialRequiresPublishedParent(t *testing.T) {
	const material = "10_现场支持/Runbook/_素材/日志导出.md"
	const raw = "---\ntitle: 导出操作卡\nquality: high\nlast_verified: 2026-08-04\nstatus: 素材\n---\n先按 UTC 时间范围计数，再导出 CSV。"
	b := gitReferenceBinding("git")
	b.GitCommit = "0123456789012345678901234567890123456789"
	b.Items[0].GitPart = 1
	b.Items[0].GitLinks = []gitlinks.Link{{Target: gitlinks.Key(material)}}
	b.GitReferences[material] = raw
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	q := r.Query{ProductID: "nsag", Purpose: "answer", Version: "7.0.29.2"}
	page, err := e.ReadGitReference(q, material, 1, 120)
	require.NoError(t, err)
	doc, err := e.ReadGitDocument(t.Context(), q, "manual", 1)
	require.NoError(t, err)
	require.Equal(t, []string{material}, doc.RelatedReferences)
	evidence, ok := e.LinkedSupportingMaterial(q, material, "manual", 1, page)
	require.True(t, ok)
	require.Equal(t, "reference_verified", evidence.ReviewStatus)
	require.Contains(t, evidence.Excerpt, "UTC")
	_, ok = e.LinkedSupportingMaterial(q, material, "unrelated", 1, page)
	require.False(t, ok)
	b.Items[0].GitLinks = nil
	e, err = r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	_, ok = e.LinkedSupportingMaterial(q, material, "manual", 1, page)
	require.False(t, ok)
}

// Opt in with the same read-only SQLite snapshot as the published NSAG
// retrieval checks. Enumerate inputs independently of the navigation code.
func TestPublishedNSAGMaterialNavigation(t *testing.T) {
	e := publishedNSAG(t)
	q := r.Query{ProductID: "nsag", Purpose: "answer", VersionRole: "current"}
	lib, err := e.GitReferences(q)
	require.NoError(t, err)
	var files []string
	var leaves int
	queue := []string{"."}
	for i := 0; i < len(queue); i++ {
		name := queue[i]
		children, err := lib.ListFiles(name, 10000)
		require.NoError(t, err)
		if children == "" {
			leaves++
			if name == "AGENTS.md" || strings.HasSuffix(name, ".md") && (strings.Contains(name, "/_素材/") || strings.Contains(name, "/source-material/")) {
				files = append(files, name)
			}
			continue
		}
		for child := range strings.SplitSeq(children, "\n") {
			queue = append(queue, path.Join(name, child))
		}
	}
	require.Equal(t, e.GitPublication().References, leaves, "the inventory must not be truncated")
	for _, version := range []string{"", "7.0.21.27", "7.0.29.2"} {
		t.Run("version="+version, func(t *testing.T) {
			q.Version = version
			docs := make(map[string]bool)
			var pages, sources, links, rootLinks int
			for _, file := range files {
				seen := make(map[r.RelatedDocument]bool)
				for start := 1; start != 0; {
					page, err := e.ReadGitReference(q, file, start, r.ReferencePageLines)
					require.NoError(t, err)
					require.True(t, page.NextStart == 0 || page.NextStart > start)
					pages++
					start = page.NextStart
					for _, link := range page.Documents {
						if seen[link] {
							continue
						}
						seen[link], docs[link.DocumentID] = true, true
						doc, err := e.ReadGitDocument(t.Context(), q, link.DocumentID, max(1, link.Start))
						require.NoError(t, err)
						require.Equal(t, link.Title, doc.Title)
						require.NotEmpty(t, doc.Passages)
						require.NotNil(t, doc.Passages[0].OriginalSpan)
					}
				}
				if file == "AGENTS.md" {
					rootLinks = len(seen)
				}
				if len(seen) > 0 {
					sources++
					links += len(seen)
				}
			}
			t.Logf("inputs=%d pages=%d linked_sources=%d root_links=%d links=%d originals=%d", len(files), pages, sources, rootLinks, links, len(docs))
			require.Positive(t, rootLinks)
			require.Greater(t, links, rootLinks)
		})
	}
}

func TestGitReferenceFactsOpenOnlyVisibleOriginalsAndKeepMaterialsSeparate(t *testing.T) {
	const facts = "00_产品事实/产品模块/SPA/_FACTS.toml"
	const manual = "00_产品事实/产品模块/SPA/SPA管理员启用与配置闭环.md"
	const runbook = "10_现场支持/售后支持/Runbook/VPN与客户端/SPA单包认证故障分诊.md"
	const material = "10_现场支持/售后支持/Runbook/VPN与客户端/_素材/SPA-BPF挂载缺失案例.md"
	b := gitReferenceBinding("git")
	b.GitReferences[material] = "仅作线索"
	b.GitReferences[facts] = strings.Join([]string{
		`administrator_guide = "` + manual + `"`,
		`runbook = "` + runbook + `#异常定位"`,
		`specialized_docs = ["` + manual + `", "` + manual + `", "` + material + `"]`,
		`verified_from = [`,
		`    "` + manual + `",`,
		`    "` + runbook + `",`,
		`]`,
	}, "\n")
	doc := gitPart("a", "admin", manual, "管理设置")
	doc.Scope = r.Scope{Include: []string{"7.0.29.2"}}
	first, last := gitPart("b", "check", runbook, "基本检查\n"), gitPart("c", "check", runbook, "## 异常定位\n继续检查")
	first.GitPart, last.GitPart = 1, 2
	b.Items = append(b.Items, doc, first, last)
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	q := r.Query{ProductID: "nsag", Version: "7.0.29.2", Purpose: "answer"}
	read := func(start, limit int) r.ReferencePage {
		page, err := e.ReadGitReference(q, facts, start, limit)
		require.NoError(t, err)
		return page
	}
	full := r.RelatedDocument{DocumentID: "admin", Title: "admin.md"}
	section := r.RelatedDocument{DocumentID: "check", Title: "check.md", Anchor: "异常定位", Start: 2}
	require.Equal(t, []r.RelatedDocument{full}, read(1, 1).Documents)
	require.Equal(t, []r.RelatedDocument{section}, read(2, 1).Documents)
	page := read(3, 2)
	require.Equal(t, []r.RelatedDocument{full}, page.Documents)
	require.Equal(t, []string{material}, page.Related)
	require.Equal(t, []r.RelatedDocument{full}, read(page.NextStart, 1).Documents)
	require.Equal(t, []r.RelatedDocument{{DocumentID: "check", Title: "check.md"}}, read(6, 2).Documents)
	q.Version = "7.0.21.27"
	require.Empty(t, read(1, 1).Documents)
	require.Empty(t, read(3, 3).Documents)
}

func TestGitReferenceIgnoresExamplePathsAndIncompleteFields(t *testing.T) {
	const registry = "00_产品事实/产品模块/_MODULE_REGISTRY.toml"
	const facts = "00_产品事实/产品模块/SPA/_FACTS.toml"
	const original = "00_产品事实/说明.md"
	b := gitReferenceBinding("git")
	b.GitReferences[registry] = "sample = '''\nfact_file = \"" + facts + "\"\n'''"
	b.GitReferences[facts] = strings.Join([]string{
		`sample = """`, `runbook = "` + original + `"`, `"""`,
		`# guide = "` + original + `"`, `guide = "` + original,
		`other = ["` + original + `", "【已隐藏】`,
		`guide = "00_产品事实/SPA/../说明.md"`,
		`guide = "00_产品事实/\u8bf4明.md"`,
		`guide = ["` + original + `"]`,
	}, "\n")
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	q := r.Query{ProductID: "nsag", Purpose: "answer"}
	page, err := e.ReadGitReference(q, registry, 2, 1)
	require.NoError(t, err)
	require.Empty(t, page.Related)
	page, err = e.ReadGitReference(q, facts, 2, 7)
	require.NoError(t, err)
	require.Empty(t, page.Documents)
	page, err = e.ReadGitReference(q, facts, page.NextStart, 1)
	require.NoError(t, err)
	require.Equal(t, []r.RelatedDocument{{DocumentID: "manual", Title: "manual.md"}}, page.Documents)
}

func TestGitReferenceMaskedFactListPreservesOnlyCompleteNeighbours(t *testing.T) {
	const facts = "00_产品事实/产品模块/PPS/_FACTS.toml"
	const a, b = "00_产品事实/第一份.md", "00_产品事实/第二份.md"
	binding := gitReferenceBinding("git")
	binding.GitReferences[facts] = strings.Join([]string{
		`specialized_docs = ["` + a + `", "00_产品事实/登录【已隐藏】, "` + b + `"]`,
		`specialized_docs = ["` + a + `", "00_产品事实/不完整, "` + b + `"]`,
		`specialized_docs = ["` + a + `", "00_产品事实/登录【已隐藏】, "` + b + `"`,
		`specialized_docs = ["00_产品事实/登录【已隐藏】.md"]`,
	}, "\n")
	binding.Items = append(binding.Items, gitPart("first", "first", a, "甲"), gitPart("last", "last", b, "乙"),
		gitPart("masked", "masked", "00_产品事实/登录【已隐藏】.md", "丙"))
	engine, err := r.New([]r.Product{{ID: "nsag", Enabled: true, Name: "NSAG", Bindings: []r.Binding{binding}}})
	require.NoError(t, err)
	q := r.Query{ProductID: "nsag", Purpose: "answer"}
	for i := 1; i <= 4; i++ {
		page, err := engine.ReadGitReference(q, facts, i, 1)
		require.NoError(t, err)
		if i == 1 {
			require.Len(t, page.Documents, 2)
			require.Equal(t, "first", page.Documents[0].DocumentID)
			require.Equal(t, "last", page.Documents[1].DocumentID)
			continue
		}
		require.Empty(t, page.Documents)
	}
}

func TestGitReferencesStayOutsidePublishedEvidence(t *testing.T) {
	b := gitReferenceBinding("git")
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	clear(b.GitReferences)
	q := r.Query{ProductID: "nsag", Purpose: "answer", Query: "referenceonly"}
	lib, err := e.GitReferences(q)
	require.NoError(t, err)
	match, err := lib.SearchFiles("", q.Query, 5)
	require.NoError(t, err)
	require.Equal(t, "00_产品事实/模块.toml:1: referenceonly", match)
	require.False(t, lib.Contains("正常发布的操作说明"))
	again, err := e.GitReferences(q)
	require.NoError(t, err)
	require.Same(t, lib, again)

	answer, err := e.Search(t.Context(), q)
	require.NoError(t, err)
	require.Empty(t, answer.Evidence)
	require.Empty(t, answer.Leads)
	_, err = e.ReadGitDocument(t.Context(), q, "00_产品事实/模块.toml", 1)
	require.Error(t, err)
}

func TestGitGuideUsesOnlyRootAndDirectNSAGSkills(t *testing.T) {
	b := gitReferenceBinding("git")
	const guide = "第一行\n第二行\n"
	b.GitReferences["AGENTS.md"] = guide
	for _, path := range []string{
		"subdir/AGENTS.md", ".agents/skills/other/SKILL.md",
		".agents/skills/nsag-z/SKILL.md", ".agents/skills/nsag-a/SKILL.md", ".agents/skills/nsag-a-more/SKILL.md",
		".agents/skills/nsag-deep/sub/SKILL.md", ".agents/skills/nsag-refs/references/guide.md",
		".agents/skills/nsag-/SKILL.md", ".agents/skills/nsag-lower/skill.md",
	} {
		b.GitReferences[path] = "说明"
	}
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	q := r.Query{ProductID: "nsag", Purpose: "answer"}
	root, skills := e.GitGuide(q)
	require.Equal(t, guide, root)
	require.Equal(t, []string{"nsag-a", "nsag-a-more", "nsag-z"}, skills)
	skills[0] = "changed"
	_, next := e.GitGuide(q)
	require.Equal(t, []string{"nsag-a", "nsag-a-more", "nsag-z"}, next)
}

func TestGitWorkflowExposesBoundedMetadataOnly(t *testing.T) {
	b := gitReferenceBinding("git")
	for name, content := range map[string]string{
		"a": "---\r\nname: nsag-a\r\ndescription: \"核对菜单，可见性和身份。\"\r\npath: ../other\r\n---\r\n内部正文",
		"b": "---\nname: nsag-another\ndescription: 别的技能\n---\n",
		"c": "---\nname: nsag-c\ndescription: " + strings.Repeat("过长", 300) + "\n---\n",
		"d": "普通正文\n---\nname: nsag-d\ndescription: 正文片段\n---\n",
		"e": "---\nname: nsag-e\ndescription: 未闭合",
		"f": "---\nname: nsag-f\ndescription: [不可用\n---\n",
		"g": "---\nname: nsag-g\ndescription: 定位故障\n---\n查证说明",
		"h": "---\nname: nsag-h\ndescription: \"示例 10\\u002e1\\u002e2\\u002e3\"\n---\n",
		"i": "---\nname: nsag-i\ndescription: >\n  核对版本\n---\n",
	} {
		b.GitReferences[".agents/skills/nsag-"+name+"/SKILL.md"] = content
	}
	e, err := r.New([]r.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []r.Binding{b}}})
	require.NoError(t, err)
	guide, skills := e.GitWorkflow(r.Query{ProductID: "nsag", Purpose: "answer"})
	require.Equal(t, "git 规则", guide)
	require.Len(t, skills, 9)
	for i, s := range skills {
		require.Equal(t, ".agents/skills/"+s.Name+"/SKILL.md", s.Path)
		require.Equal(t, map[int]string{0: "核对菜单，可见性和身份。", 6: "定位故障", 8: "核对版本"}[i], s.Description)
	}
}

func requireNoReferences(t *testing.T, e *r.Engine, q r.Query) {
	t.Helper()
	lib, err := e.GitReferences(q)
	require.Error(t, err)
	require.Nil(t, lib)
	root, skills := e.GitGuide(q)
	require.Empty(t, root)
	require.Empty(t, skills)
	_, entries := e.GitWorkflow(q)
	require.Empty(t, entries)
}

func TestGitReferencesRequireOneMatchingBinding(t *testing.T) {
	first, second := gitReferenceBinding("first"), gitReferenceBinding("second")
	second.Scope = r.Scope{Series: []string{"7.x"}}
	second.Items[0].Scope = r.Scope{All: true, Exclude: []string{"7.1"}}
	e, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{first, second}}})
	require.NoError(t, err)
	q := r.Query{ProductID: "nsag", Purpose: "answer", Version: "7.0"}
	requireNoReferences(t, e, q) // Both libraries match. Never merge or pick one.
	q.AllowedKBs = []string{}
	requireNoReferences(t, e, q)
	q.AllowedKBs = []string{"second"}
	root, _ := e.GitGuide(q)
	require.Equal(t, "second 规则", root)
	lib, err := e.GitReferences(q)
	require.NoError(t, err)
	require.False(t, lib.Contains("first 规则"))
	for _, v := range []string{"", "8.0", "7.1"} {
		q.Version = v
		requireNoReferences(t, e, q)
		allKB := q
		allKB.AllowedKBs = nil
		root, _ = e.GitGuide(allKB)
		require.Equal(t, "first 规则", root)
	}
}

func TestGitReferencesRequireVisibleGitDocument(t *testing.T) {
	for _, tc := range []string{"group B", "disabled", "other product", "other query", "identify binding", "identify query", "manual", "draft", "wiki", "empty"} {
		t.Run(tc, func(t *testing.T) {
			p := r.Product{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{gitReferenceBinding("git")}}
			q := r.Query{ProductID: "nsag", Purpose: "answer"}
			b := &p.Bindings[0]
			group := "D"
			switch tc {
			case "group B":
				group = "B"
			case "disabled":
				p.Enabled = false
			case "other product":
				p.ID, q.ProductID = "aisg", "aisg"
			case "other query":
				q.ProductID = "aisg"
			case "identify binding":
				b.Purpose = "identify"
			case "identify query":
				q.Purpose = "identify"
			case "manual":
				b.Items[0].GitPath = ""
			case "draft":
				b.Items[0].Approved = false
				b.Items = append(b.Items, manual("other"))
			case "wiki":
				b.Items[0].Kind = "wiki"
			case "empty":
				b.GitReferences = nil
			}
			e, err := r.New([]r.Product{p}, r.WithGroup(group))
			require.NoError(t, err)
			requireNoReferences(t, e, q)
		})
	}
}
