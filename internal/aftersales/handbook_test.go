package aftersales

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestLibraryRedactsAddressesAndForgedTokens(t *testing.T) {
	b := Handbook{}
	book, err := b.WithLibrary(map[string]string{
		"AGENTS.md":     "后端 192.168.1.9:8443",
		"00_产品事实/步骤.md": "后端 10.0.1.31:8443 和 [[L[[L2]]1]] 及 [[L3]]",
	})
	require.NoError(t, err)
	require.NotContains(t, book.guide, "192.168.1.9")
	page, err := book.library.ReadFile("00_产品事实/步骤.md", 1, 10)
	require.NoError(t, err)
	require.NotContains(t, page, "10.0.1.31")
	require.NotContains(t, page, "[[L")
	require.False(t, book.library.Contains("10.0.1.31"))
}

func TestDiagnosisIsNotACompatibilityVerdict(t *testing.T) {
	tools := turnTools{service: &Service{cfg: Config{Handbook: &Handbook{ProductID: "gw"}}}, libraryReady: true}
	for _, text := range []string{"需排查协议兼容性问题，请补充日志。", "这是客户端兼容性故障的排查入口。", "检查 CA 证书链。联系技术支持核对时间。", "调查签名兼容性，尚无处理反馈。", "排查算法兼容性问题。"} {
		require.False(t, tools.manualNeedsFact("", text), text)
	}
	for _, text := range []string{"网关兼容 CA 吗？", "网关可以使用 CA 签发的证书登录。", "网关与对端兼容。", "版本已支持 CA 证书。", "检查签名兼容性良好。", "排查算法兼容性问题，网关与对端兼容。"} {
		require.True(t, tools.manualNeedsFact("", text), text)
	}
}

func TestLibraryRepairIdentifiesProblemWithoutReturningDraft(t *testing.T) {
	tools := turnTools{service: &Service{cfg: Config{Handbook: &Handbook{ProductID: "gw"}}}, libraryReady: true,
		manualRefs: map[string]manualSection{"entry": {ID: "H1", Title: "诊断", Text: "请查日志。两者兼容。"}}}
	for _, tc := range []struct{ draft, want string }{
		{"密码=SecretValue", "敏感"},
		{"访问 https://example.org/SecretValue", "域名"},
		{"联系 @SecretValue", "回执"},
		{"此版本已经修复。", "版本"},
		{"7.0.29 支持此方案。", "完整原句"},
		{"两者兼容。", "兼容"},
		{"入口 [[L8]]", "引用"},
	} {
		p := modelInput{Message: "怎么排查异常？"}
		r := codex.Result{AnswerItems: []codex.AnswerItem{{Kind: "guidance", Text: tc.draft, EvidenceIDs: []string{"H1"}}}}
		require.True(t, tools.needsManualRepair(&p, r, nil), tc.draft)
		data, err := json.Marshal(p)
		require.NoError(t, err)
		require.Contains(t, string(data), "repair_hint")
		require.Contains(t, string(data), tc.want)
		require.NotContains(t, string(data), "SecretValue")
	}
	p := modelInput{Message: "两者兼容吗？"}
	r := codex.Result{AnswerItems: []codex.AnswerItem{{Kind: "guidance", Text: "两者兼容。", EvidenceIDs: []string{"H1"}}}}
	require.False(t, tools.needsManualRepair(&p, r, nil))
}

func TestLibraryLookupOnlyGrantsLinksFromFiles(t *testing.T) {
	b := Handbook{ProductID: "gw", KBID: "kb", Index: retrieval.NewPassageIndex(nil)}
	book, err := b.WithLinks([]ManualLink{{Title: "升级说明", Text: "升级流程", URL: "https://docs.example.org/setup"}})
	require.NoError(t, err)
	tools := turnTools{service: &Service{cfg: Config{Handbook: book}}, libraryReady: true}
	q := retrieval.Query{ProductID: "gw", AllowedKBs: []string{"kb"}, Purpose: "answer", Query: "升级说明"}
	require.Empty(t, tools.manualSearch(q))
	tools.libraryReady = false
	require.Len(t, tools.manualSearch(q), 1)
}

func TestLibraryResolvesUniqueDocumentTitleOnlyWithCitedGrant(t *testing.T) {
	const url = "https://docs.example.org/guide"
	book := &Handbook{ProductID: "gw", links: map[string]string{"link:0": url, "link:1": "https://docs.example.org/other"}}
	tools := turnTools{service: &Service{cfg: Config{Handbook: book}}, libraryReady: true,
		manualRefs: map[string]manualSection{
			"file:00_产品事实/指南.md:1:100": {ID: "H1", Title: "操作", Text: "导出指南 [[L1]]"},
			"file:00_产品事实/指南.md:101:5": {ID: "H2", Title: "操作", Text: "导出指南"},
			"search":                   {ID: "H3", Title: "检索", Text: "导出指南 [[L1]]"},
		}}
	const ref = "**入口文档**：《导出指南》，请按原文操作。"
	for _, tc := range []struct {
		text, citation, otherTitle string
		count                      int
	}{
		{ref, "H1", "其他", 1},
		{"有原始数据，请按《导出指南》操作。", "H1", "其他", 1},
		{"资料清单\n- 《导出指南》", "H1", "其他", 1},
		{"不要参考《导出指南》。", "H1", "其他", 0},
		{ref + "\n[[L1]]", "H1", "其他", 1},
		{ref, "H1", "导出指南", 0},
		{ref, "H2", "其他", 0},
		{ref, "H3", "其他", 0},
		{"入口文档：《导出》", "H1", "其他", 0},
		{"不适用《导出指南》。", "H1", "其他", 0},
	} {
		book.linkTitles = []string{"导出指南", tc.otherTitle}
		got, err := tools.manualAnswer(codex.AnswerItem{EvidenceIDs: []string{tc.citation}, Text: tc.text})
		require.NoError(t, err)
		require.Equal(t, tc.count, strings.Count(got, url), tc)
	}
}

func TestLibraryDocumentListRequiresEachCitedGrant(t *testing.T) {
	book := Handbook{linkTitles: []string{"定位指南", "采集指南", "其他"}}
	text := "可参考的图文：《定位指南》，先查状态；《采集指南》，按需采集。\n- 《其他》\n- 《定位指南》"
	got := book.completeReference(text, []string{"定位 [[L1]]", "采集 [[L2]]"})
	require.Equal(t, text+"\n《定位指南》 [[L1]]\n《采集指南》 [[L2]]", got)
	require.Equal(t, got, book.completeReference(got, []string{"[[L3]]"}))
	require.Equal(t, text, book.completeReference(text, nil))
}

func TestLibraryFormattingPreservesLinkAndReleaseChecks(t *testing.T) {
	b := Handbook{links: map[string]string{"link:0": "https://docs.example.org/setup"}, linkTitles: []string{"配置"}}
	for _, text := range []string{"《配置》[[L1]]（第二章）", "详见 **[[L1]]**。", "链接 `[[L1]]`。"} {
		got, err := b.renderResources(text, []string{"配置 [[L1]]"})
		require.NoError(t, err, text)
		require.Contains(t, got, " https://docs.example.org/setup ")
	}
	for _, text := range []string{"**[[L1]]**?a=2", "`[[L1]]`/xx", "[[L1]]#章节", "[[L1]]（说明）[[L2]]"} {
		_, err := b.renderResources(text, []string{"配置 [[L1]]"})
		require.ErrorIs(t, err, ErrUnverified, text)
	}
}

func TestDiagnosticNounsDoNotMakeReleaseClaims(t *testing.T) {
	tools := turnTools{service: &Service{cfg: Config{Handbook: &Handbook{ProductID: "gw"}}}, manualRefs: map[string]manualSection{"entry": {ID: "H1", Title: "排障", Text: "日志核对"}}}
	for _, text := range []string{"请记录网络适配器名称。", "收集版本号后联系技术支持。", "收集版本号交给售后支持团队。", "核实 7.0.29 高可用部署的节点关系。", "调查签名兼容性，核对日志。", "查看 compatible_with_legacy 的值。"} {
		item := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"H1"}, Text: text}
		_, err := tools.manualAnswer(item)
		require.NoError(t, err, text)
		item.Text = strings.TrimSuffix(text, "。") + "，此版本已支持免认证登录。"
		_, err = tools.manualAnswer(item)
		require.ErrorIs(t, err, ErrUnverified)
	}
}

func TestManualTermInsideReleaseClaimNeedsEvidence(t *testing.T) {
	tools := turnTools{manualRefs: map[string]manualSection{"page": {ID: "H1", Title: "排障", Text: "核实节点。"}}}
	for _, text := range []string{"7.0.29 已支持高可用部署。", "7.0.29 高可用部署可用。", "版本 7.0 已修复签名兼容性问题。", "7.0.29 支持该服务。", "This version is compatible with all clients."} {
		_, err := tools.manualAnswer(codex.AnswerItem{EvidenceIDs: []string{"H1"}, Text: text})
		require.ErrorIs(t, err, errManualRelease, text)
	}
}

func TestHandbookBoundToProductAndCurrentTurn(t *testing.T) {
	book := &Handbook{ProductID: "gateway", KBID: "docs", Index: retrieval.NewPassageIndex([]retrieval.Passage{{ID: "p", Title: "排障", Text: "反向代理请求超时，先查上游服务响应。"}})}
	tools := turnTools{service: &Service{cfg: Config{Handbook: book}}}
	q := retrieval.Query{ProductID: "gateway", AllowedKBs: []string{"docs"}, Query: "上游服务响应", Purpose: "answer"}
	other := q
	other.ProductID = "other"
	require.Empty(t, tools.manualSearch(other))
	other = q
	other.Purpose = "identify"
	require.Empty(t, tools.manualSearch(other))
	other = q
	other.AllowedKBs = nil
	require.Empty(t, tools.manualSearch(other))
	docs := tools.manualSearch(q)
	require.Len(t, docs, 1)
	require.Equal(t, docs, tools.manualSearch(q))
	item := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{docs[0].ID}, Text: "请先查看上游服务的响应时间。"}
	line, err := tools.manualAnswer(item)
	require.NoError(t, err)
	require.Equal(t, "请先查看上游服务的响应时间。〔gateway · 排障〕", line)
	long := item
	long.Text = strings.Repeat("诊断", 550)
	_, err = tools.manualAnswer(long)
	require.NoError(t, err)
	long.Text = strings.Repeat("诊断", 1550)
	_, err = tools.manualAnswer(long)
	require.ErrorIs(t, err, ErrUnverified)
	_, err = (&turnTools{}).manualAnswer(item)
	require.ErrorIs(t, err, ErrUnverified)
	for _, bad := range []string{"伪造〔来源〕", "请打开 https://unverified.invalid/path", "私钥：abc", "已通知研发 @全员", "此版本已支持并且已修复。", "7.0.29支持此功能。", "7.0.29 可以直接登录。", ""} {
		item.Text = bad
		_, err = tools.manualAnswer(item)
		require.ErrorIs(t, err, ErrUnverified)
	}
	item.Text = "查看上游耗时"
	item.EvidenceIDs = append(item.EvidenceIDs, "fake")
	_, err = tools.manualAnswer(item)
	require.ErrorIs(t, err, ErrUnverified)
}

func TestManualReleaseCitationPreservesConditionsAcrossMarkdown(t *testing.T) {
	tools := turnTools{service: &Service{cfg: Config{Handbook: &Handbook{ProductID: "gw"}}}, manualRefs: map[string]manualSection{}}
	const quote = "仅企业版 7.0.29 已支持证书登录"
	for _, tc := range []struct {
		source, answer string
		allow          bool
	}{
		{"- 仅企业版 `7.0.29` **已支持**证书登录。", quote + "。", true},
		{quote + "。", "1. 仅企业版 **7.0.29** 已支持证书登录。", true},
		{quote + "。", "**" + quote + "**。", true},
		{"- 仅企业版 `7.0.29` **已支持**证书登录。", "7.0.29 已支持证书登录。", false},
		{"仅企业版 `7.0.29` 尚未支持证书登录。", quote + "。", false},
		{quote + "，还须启用插件。", quote + "。", false},
		{quote + "；仅限内网。", quote + "。", false},
		{"| 特定型号 | " + quote + " |", quote + "。", false},
		{"- " + quote + "？", quote + "。", false},
		{"仅企业版 7.0.28 已支持证书登录。", quote + "。", false},
		{"版本可查。", "该型号已**支持**证书登录。", false},
		{"版本可查。", "该型号**已**支持证书登录。", false},
		{"验证 " + quote + "。", quote + "。", false},
		{"该型号【已隐藏】已支持证书登录。", "该型号【已隐藏】已支持证书登录。", false},
	} {
		tools.manualRefs["one"] = manualSection{ID: "H1", Title: "变更说明", Text: tc.source}
		item := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"H1"}, Text: tc.answer}
		_, err := tools.manualAnswer(item)
		if tc.allow {
			require.NoError(t, err, tc)
		} else {
			require.ErrorIs(t, err, ErrUnverified, tc)
		}
	}
}

func TestManualQuestionDoesNotProveAReleaseClaim(t *testing.T) {
	tools := turnTools{service: &Service{cfg: Config{Handbook: &Handbook{ProductID: "gw"}}}, manualRefs: map[string]manualSection{}}
	item := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"H1"}, Text: "7.0.29 支持证书登录。"}
	for _, text := range []string{"7.0.29 支持证书登录？", "7.0.29 支持证书登录?", "是否 7.0.29 支持证书登录。"} {
		tools.manualRefs["one"] = manualSection{ID: "H1", Title: "问答", Text: text}
		_, err := tools.manualAnswer(item)
		require.ErrorIs(t, err, ErrUnverified)
	}
	tools.manualRefs["one"] = manualSection{ID: "H1", Title: "说明", Text: item.Text}
	_, err := tools.manualAnswer(item)
	require.NoError(t, err)
}

func TestExplicitManualSearchCanChangeTopic(t *testing.T) {
	book := &Handbook{ProductID: "gw", KBID: "kb", Index: retrieval.NewPassageIndex([]retrieval.Passage{
		{ID: "one", Title: "网关", Text: "检查证书"},
		{ID: "two", Title: "隧道", Text: "检查封装协议"},
	})}
	tools := turnTools{service: &Service{cfg: Config{Handbook: book}}}
	q := retrieval.Query{ProductID: "gw", AllowedKBs: []string{"kb"}, Purpose: "answer", OriginalQuestion: "检查证书", Query: "封装协议"}
	require.Len(t, tools.manualSearch(q), 2)
	tools.called = true
	rows := tools.manualSearch(q)
	require.Len(t, rows, 1)
	require.Equal(t, "隧道", rows[0].Title)
}

func TestRecentManualMessagesAreOnlyHints(t *testing.T) {
	prior := conversation{Recent: []string{"前一轮", "NSAG 7.0.23.1 登录慢"}, AskedAt: 1000, ReplyID: "reply"}
	m := ingress.Message{Text: "只有办公室那台机器这样。", CreatedAt: 1200}
	var p modelInput
	var next conversation
	p.remember(m, prior, &next)
	require.Equal(t, prior.Recent, p.Recent)
	require.Empty(t, p.Previous)
	require.Empty(t, next.Site)
	require.Empty(t, next.Facts)
	require.Equal(t, []string{"前一轮", "NSAG 7.0.23.1 登录慢", m.Text}, next.Recent)
	for _, row := range []ingress.Message{
		{CreatedAt: 900}, {CreatedAt: 1000000}, {CreatedAt: 1200, Quoted: true, QuotedID: "other"},
	} {
		p = modelInput{}
		p.remember(row, prior, &next)
		require.Empty(t, p.Recent)
	}
}

func TestOnlyCitedHandbookLinksAreDelivered(t *testing.T) {
	b := &Handbook{ProductID: "gw", KBID: "library", Revision: "first"}
	const target = "https://docs.example.org/upgrade"
	resources := []ManualLink{{Title: "升级路线查询", URL: target, Text: "输入当前版本和目标版本，查升级路径。"}}
	book, err := b.WithLinks(resources)
	require.NoError(t, err)
	tools := turnTools{service: &Service{cfg: Config{Handbook: book}}}
	docs := tools.manualSearch(retrieval.Query{Query: "怎么查升级路线", ProductID: "gw", AllowedKBs: []string{"library"}, Purpose: "answer"})
	require.Len(t, docs, 1)
	require.True(t, docs[0].HasLink)
	require.NotContains(t, docs[0].Text, target)
	line, err := tools.manualAnswer(codex.AnswerItem{Kind: "guidance", Text: "先确认升级起止版本。", EvidenceIDs: []string{docs[0].ID}})
	require.NoError(t, err)
	require.Contains(t, line, target)
	require.NotEqual(t, b.Revision, book.Revision)
	for _, bad := range []string{"http://docs.example.org", "https://me:password@docs.example.org", "https://docs.example.org/?token=abc", "javascript:alert(1)", "https://docs.example.org/x\n@all"} {
		resources[0].URL = bad
		_, err = b.WithLinks(resources)
		require.ErrorIs(t, err, ErrInput)
	}
}
