package aftersales

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
)

const displayVersionQuery = "右上角 展示值 升级历史 成功记录"

// A short display label can prompt a version check but cannot select a release.
// Only supplement the last delivered menu's product, in the original scope.
func (tools *turnTools) includeVersionMethod(ctx context.Context, q retrieval.Query, r *retrieval.Result) {
	if tools.displayProduct == "" || q.ProductID != tools.displayProduct || q.Version != "" ||
		q.VersionRole != "current" || q.Purpose != "answer" || len(tools.site) > 1 || tools.probe != unspecified ||
		tools.service.cfg.Handbook != nil || r.Status != "ok" || r.Verification != "clear" {
		return
	}
	tools.includePassage(ctx, q, r, displayVersionQuery, "version_method_lookup", func(hits []retrieval.Evidence) *retrieval.Evidence {
		for i := range hits {
			h := &hits[i]
			if h.Readable && h.SourceType == "document" && h.ReviewStatus == "approved" &&
				strings.Contains(h.Excerpt, "右上角") && strings.Contains(h.Excerpt, "升级历史") && strings.Contains(h.Excerpt, "成功记录") {
				return h
			}
		}
		return nil
	})
}

const captureKeywords = "抓包 网络接口 抓取时间 过滤表达式 复现"
const networkKeywords = "主备机 独立配置 网络诊断 网卡 路由"
const heartbeatKeywords = "主备心跳 IP 互通"
const pairedKeywords = heartbeatKeywords + " " + networkKeywords

// Only a simple, read-only comparison can use the shorter instructions.
// Keep the full workflow for urgent incidents, other requests and cases
// needing additional evidence from a different system.
var extendedProbe = regexp.MustCompile(`(?i)阻断|瘫痪|崩溃|大面积|不可用|无法访问|(?:业务|用户|客户|生产)[^，。！？\n]{0,8}(?:不通|中断|异常|失败|无法|不能|断网|用不了)|数据丢失|双主|脑裂|切换|切主|重启|改动|修改|回退|缺陷|已知问题|工单|源码|研发|历史|命令|日志|脚本|附件|截图|菜单|怎么配|对比版本|版本差异|排班|客户端|登录|端口|VPN|Redis|VRRP|TCP|UDP|[45]\d\d\b`)

// The full passage and its original grant stay available to read_document.
// Only the draft receives a selection of verbatim observations. In
// particular, keep the scope condition and never remove argument markers
// from a command to turn it into executable text.
func heartbeatExcerpt(text string) string {
	start := strings.Index(text, "两节点只读检查")
	if start < 0 {
		return ""
	}
	intro, rest, ok := strings.Cut(text[start:], "：")
	if !ok || !strings.Contains(intro, "未阻断或同步排障时") || strings.ContainsAny(intro, "\r\n<>") {
		return ""
	}
	const route = "到对端心跳 IP 路由是否走心跳网卡"
	if !strings.Contains(rest, route) {
		return ""
	}
	return intro + "……" + route
}

func (tools *turnTools) focusProbe(p *modelInput, text string) bool {
	// A healthy physical port is an observation, not a port lookup.
	scope := tools.question + "\n" + strings.Join(tools.answers, "\n") + "\n" + text
	scope = strings.ReplaceAll(scope, "物理端口", "")
	if p.ProbeTarget == "" || len(p.Matters)+len(p.Images)+len(p.Missing)+len(p.ProductQuestions) != 0 ||
		p.HandoffHint != "" || p.PreviousUsage != "" || p.DiagnosticFocus != "" || tools.skipRecovery(*p) || extendedProbe.MatchString(scope) {
		return false
	}
	if p.Previous != nil && remainingProbe(text) == unspecified && !samePairProbe.MatchString(strings.TrimSpace(text)) {
		return false
	}
	current, ok := probeDevice(p.Site)
	if !ok || len(p.Manual) == 0 || len(p.Manual) > 2 || (tools.probe == bothLinks) != (len(p.Manual) == 2) {
		return false
	}
	for _, page := range p.Manual {
		c := tools.evidence[page.ID]
		if !c.original || c.role != "current" || current.ObjectRef != c.object || current.Version != c.item.ApplicableTo ||
			!approvedNSAGDocument(c.product, &c.item) || page.DocumentID == "" || page.DocumentID != c.item.DocumentID {
			return false
		}
	}
	page := &p.Manual[0]
	switch {
	case tools.probe == peerLink && tools.preloadQuery == heartbeatKeywords,
		tools.probe == bothLinks && tools.preloadQuery == pairedKeywords:
		brief := heartbeatExcerpt(page.Text)
		if brief == "" {
			return false
		}
		page.Text = brief
	case tools.probe == applicationEndpoint && p.ProbeObservations != nil && tools.preloadQuery == captureKeywords:
		var fields []string
		prefixes := []string{"- 网络接口：", "- 抓取时间：", "- 过滤表达式："}
		for line := range strings.SplitSeq(page.Text, "\n") {
			if len(fields) < len(prefixes) && strings.HasPrefix(line, prefixes[len(fields)]) {
				field, _, _ := strings.Cut(line, "，例如")
				fields = append(fields, field)
			}
		}
		if len(fields) != len(prefixes) || !strings.Contains(page.Text, "数据包捕获") {
			return false
		}
		page.Text = "数据包捕获\n" + strings.Join(fields, "\n")
	case tools.probe == applicationEndpoint && p.ProbeObservations != nil && tools.preloadQuery == networkKeywords:
	default:
		return false
	}
	return true
}

// A mixed report needs two independent originals. Share the same search,
// verify both hits against their own pages, and grant neither on a partial
// match. preloadPage validates the version, ID and publication at each read.
func (tools *turnTools) preloadPair(ctx context.Context, p *modelInput) {
	o, ok := probeDevice(tools.site)
	if !ok || tools.service.cfg.Knowledge == nil {
		return
	}
	q := tools.knowledgeQuery(o, "answer", pairedKeywords)
	var peer, network retrieval.Evidence
	match := func(q retrieval.Query, h *retrieval.Evidence) bool {
		return peer.ID == "" && heartbeatSettings(q, h) || network.ID == "" && networkSettings(q, h)
	}
	id := tools.preloadPage(ctx, p, q, "probe_pair_lookup", match, func(page retrieval.DocumentPage) []retrieval.Evidence {
		row := page.Passages[0]
		if heartbeatSettings(q, &row) {
			peer = row
		} else {
			network = row
		}
		if peer.ID == "" || network.ID == "" || peer.ID == network.ID {
			return nil
		}
		return []retrieval.Evidence{peer, network}
	})
	if id != "" {
		tools.preloadQuery = pairedKeywords
		tools.probePair = [2]string{p.Manual[0].ID, p.Manual[1].ID}
		p.ProbeTarget += "心跳与后端各有一份原文。分别写明两项核查，引用两份原文。"
	}
}

// A completed upgrade has two release roles on one object. Only its
// current release can supply probe evidence. Plans, mixed equipment and
// conflicting observations still require ordinary disambiguation.
func probeDevice(site catalog.Observations) (catalog.Observation, bool) {
	current, err := site.Resolve(catalog.Selection{ProductID: "nsag", Role: "current"})
	if err != nil || current.ObjectRef == "" || current.VersionStatus != "confirmed" ||
		current.Version == "" || strings.HasSuffix(current.Version, ".x") {
		return catalog.Observation{}, false
	}
	if len(site) == 1 {
		return current, true
	}
	if len(site) == 2 {
		before, err := site.Resolve(catalog.Selection{ProductID: "nsag", Role: "previous", ObjectRef: current.ObjectRef})
		if err == nil && before.VersionStatus == "confirmed" && before.Version != "" && before.Version != current.Version {
			return current, true
		}
	}
	return catalog.Observation{}, false
}

func captureSettings(q retrieval.Query, h *retrieval.Evidence) bool {
	return approvedNSAGDocument(q.ProductID, h) && h.ApplicableTo == q.Version &&
		strings.Contains(h.Excerpt, "数据包捕获") && strings.Contains(h.Excerpt, "网络接口") &&
		strings.Contains(h.Excerpt, "抓取时间") && strings.Contains(h.Excerpt, "过滤表达式")
}

var independentNetworkRule = regexp.MustCompile(`^主备(?:机|节点)?的?网卡[/、]IP[/、]路由(?:[/、]诊断)?(?:需|须|需要|必须)(?:各自|分别)?独立配置。?$`)
var verifiedNetworkReleases = regexp.MustCompile("^\\s*`([0-9.]+)`(?:–`([0-9.]+)`)?(?:[（/、；]|$)")
var networkEditionNotes = regexp.MustCompile("；源码 `[^`|；]+`）|；国外多语言专供 `[^`|；]+` 及未发布 [^；|]+ 同此$")

// A search match can contain overlapping lines. Require the affirmative
// statement on the verified release row itself, not on a neighboring row.
func independentNetworkRow(excerpt, version string) bool {
	found := false
	for line := range strings.SplitSeq(excerpt, "\n") {
		// Only explicit endpoints of the leading standard release range
		// qualify. Edition notes can name other releases before the first "/".
		_, cell, _ := strings.Cut(line, "已核")
		verified := verifiedNetworkReleases.FindStringSubmatch(cell)
		if version == "" || verified == nil || version != verified[1] && version != verified[2] || !strings.Contains(line, "主备") ||
			!strings.Contains(line, "网卡") && !strings.Contains(line, "路由") {
			continue
		}
		// Source and edition notes can contain semicolons. Do not skip
		// arbitrary qualifiers or a contradictory rule before the last one.
		end := strings.LastIndex(cell, "；")
		if end < 0 {
			return false
		}
		scope, rule := cell[:end], cell[end+len("；"):]
		if strings.ContainsAny(networkEditionNotes.ReplaceAllString(scope, ""), "；|") ||
			strings.Contains(scope, "不含") || strings.Contains(scope, "仅适用") || strings.Contains(scope, "除外") ||
			!independentNetworkRule.MatchString(strings.Trim(rule, " |\t\r")) {
			return false
		}
		found = true
	}
	return found
}

var proxyAsset = regexp.MustCompile(`(?i)样式|脚本|静态(?:文件|资源)|\.css\b|\.js\b`)

func proxyPanelQuestion(text string) bool {
	return capturePanel.MatchString(text) && proxyAsset.MatchString(text) &&
		(strings.Contains(text, "反代") || strings.Contains(text, "反向代理"))
}

// After the operator identifies the device, the latest message can be
// just a version or an image caption. Search from the original symptom,
// never from untrusted OCR text or a version inferred from pixels.
func (tools *turnTools) preloadProxyScreen(ctx context.Context, p *modelInput) {
	if tools.service.cfg.Knowledge == nil || len(p.Images) == 0 || len(p.Images) > 2 || len(p.Site) != 1 ||
		len(p.Manual) != 0 || tools.skipRecovery(*p) || pairedProbe.MatchString(tools.question) ||
		!p.onlyProduct("nsag", tools.question) || otherDiagnosticGateway.MatchString(tools.question) ||
		!proxyPanelQuestion(tools.question) ||
		ticketMention.MatchString(tools.question) || strings.Contains(tools.question, "源码") {
		return
	}
	o, ok := probeDevice(p.Site)
	if !ok || o.Source == "" {
		return
	}
	// One question can supply both the network panel and the resource page.
	// It must explicitly identify a single gateway, independent of the images.
	config := len(p.Images) == 2
	if p.Previous == nil {
		if o.Source != p.MessageRef || config && !strings.Contains(tools.question, "配置") {
			return
		}
	} else if config || o.Source == p.Images[0].MessageRef || o.ObjectRef != p.Images[0].ObjectRef {
		return
	}
	for _, pic := range p.Images {
		if p.Previous == nil && pic.MessageRef != p.MessageRef || !p.onlyProduct("nsag", pic.OCR) ||
			otherDiagnosticGateway.MatchString(pic.OCR) || pairedProbe.MatchString(pic.OCR) {
			return
		}
		for _, v := range panelVersion.FindAllStringSubmatch(pic.OCR, -1) {
			if v[1] != o.Version {
				return
			}
		}
	}
	const title = "反向代理多路径资源与静态路径排查"
	q := tools.knowledgeQuery(o, "answer", title)
	match := func(q retrieval.Query, h *retrieval.Evidence) bool {
		return approvedNSAGDocument(q.ProductID, h) && h.ApplicableTo == q.Version &&
			strings.TrimSuffix(h.Title, ".md") == title && h.MatchStart == 1
	}
	tools.preloadPage(ctx, p, q, "proxy_screen_lookup", match, func(doc retrieval.DocumentPage) []retrieval.Evidence {
		logs := diagnosticBoundary(q.ProductID, doc.Passages, "upstream_status")
		path := diagnosticBoundary(q.ProductID, doc.Passages, "完整失败请求")
		if logs == nil || path == nil || logs.ID == path.ID || !strings.Contains(logs.Excerpt, "F12") ||
			!strings.Contains(path.Excerpt, "URI") {
			return nil
		}
		if config {
			version := diagnosticBoundary(q.ProductID, doc.Passages, "停用该入口")
			if version == nil || !hasDiagnosticTerms(version.Excerpt, "管理发布路径", "location", "7.0.28.2") ||
				!inConsoleRange(o.Version, "7.0.28.2", o.Version) {
				return nil
			}
			return []retrieval.Evidence{*logs, *version, *path}
		}
		return []retrieval.Evidence{*logs, *path}
	})
	if len(p.Manual) > 0 {
		p.ScreenFocus = proxyScreenFocus
		if config {
			p.ScreenFocus += proxyConfigFocus
		}
	}
}

func networkSettings(q retrieval.Query, h *retrieval.Evidence) bool {
	return approvedNSAGDocument(q.ProductID, h) && h.ApplicableTo == q.Version && independentNetworkRow(h.Excerpt, q.Version)
}

// A backend connectivity table or a failover procedure cannot establish
// how to check the peer path. Require the two-node read-only instructions
// and the route interpretation on the same approved original.
func heartbeatSettings(q retrieval.Query, h *retrieval.Evidence) bool {
	return q.VersionRole == "current" && q.Version != "" && approvedNSAGDocument(q.ProductID, h) &&
		h.ApplicableTo == q.Version && strings.Contains(h.Excerpt, "两节点只读检查") &&
		strings.Contains(h.Excerpt, "ip route get <对端心跳IP>") &&
		strings.Contains(h.Excerpt, "ping -c") && strings.Contains(h.Excerpt, "路由是否走心跳网卡")
}

// Spend the usual supplemental lookup before the SDK turn. A search
// overlap is not an original. Recheck the same row on the page itself.
func (tools *turnTools) preloadProbe(ctx context.Context, p *modelInput, capture bool) {
	s := tools.service
	if s.cfg.Knowledge == nil || tools.skipRecovery(*p) || clientEcho.MatchString(tools.question) {
		return
	}
	o, ok := probeDevice(tools.site)
	if !ok {
		return
	}
	keywords, stage, matches := networkKeywords, "probe_network_lookup", networkSettings
	if tools.probe == peerLink {
		keywords, stage, matches = heartbeatKeywords, "probe_heartbeat_lookup", heartbeatSettings
	} else if capture {
		keywords, stage, matches = captureKeywords, "probe_capture_lookup", captureSettings
	}
	q := tools.knowledgeQuery(o, "answer", keywords)
	if id := tools.preloadOriginal(ctx, p, q, stage, matches, ""); id != "" {
		if keywords == networkKeywords {
			tools.probeNetwork = id
		}
		tools.preloadQuery = q.Query
	}
}

// A hit may include text from an adjacent chunk. Grant only the matching
// original at the server-issued position, in the same publication and turn.
func (tools *turnTools) preloadOriginal(ctx context.Context, p *modelInput, q retrieval.Query, stage string,
	matches func(retrieval.Query, *retrieval.Evidence) bool, boundary string) string {
	return tools.preloadPage(ctx, p, q, stage, matches, func(doc retrieval.DocumentPage) []retrieval.Evidence {
		page := doc.Passages
		parts := []retrieval.Evidence{page[0]}
		if other := diagnosticBoundary(q.ProductID, page, boundary); other != nil {
			parts = append(parts, *other)
		}
		return parts
	})
}

// selectParts can require related rows from the same open page. Do not
// grant the hit alone if the requested comparison would be incomplete.
func (tools *turnTools) preloadPage(ctx context.Context, p *modelInput, q retrieval.Query, stage string,
	matches func(retrieval.Query, *retrieval.Evidence) bool, selectParts func(retrieval.DocumentPage) []retrieval.Evidence) string {
	s := tools.service
	if len(q.AllowedKBs) == 0 || !s.publicationCurrent(ctx) {
		return ""
	}
	var id string
	tools.extraLookup.Do(func() {
		start := time.Now()
		r, err := s.cfg.Knowledge.Search(ctx, q)
		if err != nil || r.Status != "ok" || r.Verification != "clear" || r.NoEligibleSources {
			tools.documentsRead("retrieval", "unavailable", start, nil, 0, 0)
			tools.activity(stage, "unavailable")
			return
		}
		tools.documentsRead("retrieval", "ok", start, r.Evidence, len(r.Leads), 0)
		for _, hit := range r.Evidence {
			if !matches(q, &hit) || hit.MatchStart < 1 || tools.probe.unrelatedPassage(hit.Title+"\n"+hit.Excerpt) {
				continue
			}
			start := time.Now()
			page, err := s.cfg.Knowledge.ReadGitDocument(ctx, q, hit.DocumentID, hit.MatchStart)
			if err != nil || len(page.Passages) == 0 || s.current(ctx, tools.turn) != nil || !s.publicationCurrent(ctx) {
				tools.documentsRead("read_document", "unavailable", start, nil, 0, 0)
				return
			}
			original := page.Passages[0]
			if original.ID != hit.ID || !matches(q, &original) || tools.probe.unrelatedPassage(original.Title+"\n"+original.Excerpt) {
				tools.documentsRead("read_document", "no_exact_row", start, page.Passages[:1], 0, 0)
				continue
			}
			parts := selectParts(page)
			// The pair is granted together, but each read opened only its
			// own match, including when the other half never arrives.
			opened := parts
			if len(parts) == 0 || stage == "probe_pair_lookup" {
				opened = page.Passages[:1]
			}
			tools.documentsRead("read_document", "ok", start, opened, 0, 0)
			if len(parts) == 0 {
				continue
			}
			p.Manual = nil
			for _, e := range parts {
				tools.retainOriginal(q, &e)
				p.Manual = append(p.Manual, manualSection{ID: e.ID, DocumentID: e.DocumentID, Title: e.Title, Text: e.Excerpt})
			}
			id = p.Manual[0].ID
			tools.activity(stage, "matched")
			return
		}
		tools.activity(stage, "no_exact_row")
	})
	return id
}

// Pairing a gateway's own ping with its peer's is distinct from forwarding
// client traffic. Once packets have been observed, prefer capture settings
// over configuration tables. Neither passage establishes who sent a reply.
func (tools *turnTools) includeProbePassage(ctx context.Context, q retrieval.Query, r *retrieval.Result) string {
	if tools.probe != applicationEndpoint || tools.service.cfg.Handbook != nil ||
		q.ProductID != "nsag" || q.Purpose != "answer" || q.VersionRole != "current" ||
		q.ObjectRef == "" || q.Version == "" || strings.HasSuffix(q.Version, ".x") ||
		(r.Status != "ok" && r.Status != "empty") || r.NoEligibleSources || r.Verification != "clear" {
		return ""
	}
	o, ok := probeDevice(tools.site)
	if !ok || o.ObjectRef != q.ObjectRef || o.Version != q.Version {
		return ""
	}
	inputs := tools.question + "\n" + strings.Join(tools.answers, "\n")
	if !pairedProbe.MatchString(inputs) || !echoOnly(inputs) || clientEcho.MatchString(inputs) {
		return ""
	}
	check, _ := nextPacketCheck(inputs)
	keywords, stage := networkKeywords, "probe_network_lookup"
	if check != "" {
		keywords, stage = captureKeywords, "probe_capture_lookup"
	}
	var basis string
	tools.includePassage(ctx, q, r, keywords, stage, func(hits []retrieval.Evidence) *retrieval.Evidence {
		for i := range hits {
			h := &hits[i]
			if check != "" {
				if captureSettings(q, h) {
					return h
				}
				continue
			}
			if networkSettings(q, h) {
				basis = h.ID
				return h
			}
		}
		return nil
	})
	return basis
}

// One optional lookup per turn. Copy the host-built query unchanged except
// for the keywords. Only ordinary approved hits can enter the citation pool.
func (tools *turnTools) includePassage(ctx context.Context, q retrieval.Query, r *retrieval.Result,
	keywords, stage string, find func([]retrieval.Evidence) *retrieval.Evidence) {
	tools.includeRankedPassage(ctx, q, r, keywords, stage, func(hits []retrieval.Evidence) (*retrieval.Evidence, *retrieval.Evidence) {
		return find(hits), nil
	})
}

// The second result is an eligible fallback. It must not prevent the one
// scoped lookup for a more specific passage, or disappear if that lookup fails.
func (tools *turnTools) includeRankedPassage(ctx context.Context, q retrieval.Query, r *retrieval.Result,
	keywords, stage string, find func([]retrieval.Evidence) (preferred, fallback *retrieval.Evidence)) *retrieval.Evidence {
	var selected *retrieval.Evidence
	tools.extraLookup.Do(func() {
		row, fallback := find(r.Evidence)
		var extraFallback *retrieval.Evidence
		miss := "no_exact_row"
		if row == nil && q.Query != keywords {
			q.Query = keywords
			extra, err := tools.service.cfg.Knowledge.Search(ctx, q)
			if err != nil || extra.Status != "ok" || extra.Verification != "clear" {
				miss = "unavailable"
			} else {
				row, extraFallback = find(extra.Evidence)
			}
		}
		row = cmp.Or(row, fallback, extraFallback)
		if row == nil {
			tools.activity(stage, miss)
			return
		}
		// compactGitHits keeps the first readable passage per document.
		r.Evidence = append([]retrieval.Evidence{*row}, r.Evidence...)
		r.Status = "ok"
		selected = row
		tools.activity(stage, "matched")
	})
	return selected
}

// Navigation is separate from the citation for the winning excerpt.
type gitNavigation struct {
	start      int
	additional []int
}

func sameGitDocument(hit, other retrieval.Evidence) bool {
	if hit.DocumentID == "" || hit.DocumentID != other.DocumentID || !hit.Readable || !other.Readable ||
		hit.MatchStart < 1 || other.MatchStart < 1 || hit.MatchStart == other.MatchStart ||
		hit.SourceType != "document" || other.SourceType != "document" ||
		hit.ReviewStatus != "approved" || other.ReviewStatus != "approved" ||
		hit.ApplicableTo != other.ApplicableTo || hit.PageRef != "" || other.PageRef != "" ||
		hit.Excerpt == "" || other.Excerpt == "" {
		return false
	}
	kb, _, ok := strings.Cut(hit.SourceRef, "/")
	return ok && kb != "" && strings.HasPrefix(other.SourceRef, kb+"/")
}

func (nav *gitNavigation) include(hit, other retrieval.Evidence) {
	n := other.MatchStart
	// The original lacks the overlap shown in the search excerpt. Open the
	// preceding approved part together with the winner when both fit.
	if n == hit.MatchStart-1 && len(hit.Excerpt)+len(other.Excerpt) <= 8<<10 {
		nav.start = n
	}
	if n >= hit.MatchStart-1 && n <= hit.MatchStart+1 || len(nav.additional) >= 2 {
		return
	}
	// Preserve ranking order. Never guess positions or grant unread text.
	for _, prior := range nav.additional {
		if n >= prior-1 && n <= prior+1 {
			return
		}
	}
	nav.additional = append(nav.additional, n)
}

// Keep the best hit for each readable document. Titles beyond the excerpt
// budget are still navigable, but do not authorize citations until read.
func compactGitHits(result *retrieval.Result, target probeTarget) (int, map[string]gitNavigation) {
	seen := map[string]int{}
	starts := map[string]gitNavigation{}
	omitted := 0
	remaining := 8 << 10
	evidence := result.Evidence[:0]
	links := make([]retrieval.Evidence, 0, len(result.Leads))
	for i, hits := range [][]retrieval.Evidence{result.Evidence, result.Leads} {
		for _, e := range hits {
			if e.Readable {
				if target != unspecified && target.unrelatedPassage(e.Title+"\n"+e.Excerpt) {
					// Skip this hit before reserving the document. A different
					// passage from the same source can still match.
					omitted++
					continue
				}
				if at, exists := seen[e.DocumentID]; exists {
					if i == 0 && at >= 0 && sameGitDocument(evidence[at], e) && !target.unrelatedPassage(e.Excerpt) {
						nav := starts[e.DocumentID]
						nav.include(evidence[at], e)
						if nav.start != 0 || len(nav.additional) != 0 {
							starts[e.DocumentID] = nav
						}
					}
					continue
				}
				remaining -= len(e.Excerpt)
				seen[e.DocumentID] = -1
				if i == 0 && remaining >= 0 {
					seen[e.DocumentID] = len(evidence)
				}
			}
			if i == 1 || e.Readable && remaining < 0 {
				e.Excerpt = ""
				links = append(links, e)
			} else {
				evidence = append(evidence, e)
			}
		}
	}
	result.Evidence, result.Leads = evidence, links
	if omitted > 0 && len(evidence) == 0 && result.Status == "ok" {
		result.Status = "empty"
	}
	return omitted, starts
}

func documentGrant(q retrieval.Query, id string) wikiGrant {
	return wikiGrant{Product: q.ProductID, Role: q.VersionRole, Version: q.Version, Object: q.ObjectRef, Doc: id}
}

// Caller holds tools.mu. Document handles are navigation only; a page read
// still checks the binding and returns fresh, turn-local citation IDs.
func (tools *turnTools) allowDocument(q retrieval.Query, id string) {
	if tools.documents == nil {
		tools.documents = make(map[wikiGrant]bool)
	}
	tools.documents[documentGrant(q, id)] = true
}

func gitTitle(q retrieval.Query, title string) string {
	if q.ProductID == "nsag" && strings.HasPrefix(title, privacy.ClientAuthError) {
		return privacy.PublishedText(title)
	}
	return privacy.Text(title)
}

// A navigation lead grants access to the document, never a citation.
// Hide the index fingerprint in both composed and extractive answers.
func (tools *turnTools) retainLead(q retrieval.Query, e *retrieval.Evidence) {
	if e.Readable && e.DocumentID != "" {
		tools.allowDocument(q, e.DocumentID)
		e.Title = gitTitle(q, e.Title)
	} else {
		e.Title = privacy.Text(e.Title)
	}
	e.ID, e.Excerpt = "", ""
}

// Redaction can consume the closing parenthesis of a Markdown destination.
// Keep the label and the mask in tool text. Navigation comes from the
// approved document, never from a reconstructed path in this excerpt.
var maskedDestination = regexp.MustCompile(`(\[[^\[\]\r\n]{1,160}\])\([^\s()【】\[\]|、，。；]*` +
	regexp.QuoteMeta(types.RedactedMemoryPlaceholder) + `([\s|、，。；：]|$)`)

func publishedGitExcerpt(s string) string {
	if !strings.Contains(s, types.RedactedMemoryPlaceholder) || !strings.Contains(s, "](") {
		return s
	}
	return maskedDestination.ReplaceAllString(s, "$1"+types.RedactedMemoryPlaceholder+"$2")
}

func approvedNSAGDocument(product string, e *retrieval.Evidence) bool {
	return product == "nsag" && e.Readable && e.SourceType == "document" && e.ReviewStatus == "approved"
}

func (tools *turnTools) retainEvidence(q retrieval.Query, e *retrieval.Evidence) {
	if tools.evidenceRefs == nil {
		tools.evidenceRefs = make(map[string]string)
	}
	// The original passage may exclude overlapping lines from the search excerpt.
	// Keep the two grants independent even if they came from the same chunk.
	passageID := e.ID
	key := passageID + "\x00" + e.Excerpt
	// Decimal handles avoid mixed letter/digit transcription errors. These
	// are opaque labels within one turn's exact grant map, not credentials.
	for tools.evidenceRefs[key] == "" {
		var raw [8]byte
		rand.Read(raw[:])
		id := fmt.Sprintf("ev_%015d", binary.BigEndian.Uint64(raw[:])%1_000_000_000_000_000)
		if _, used := tools.evidence[id]; !used && id != e.DocumentID {
			tools.evidenceRefs[key] = id
		}
	}
	ref := sourceHash(*e)
	e.ID = tools.evidenceRefs[key]
	approvedGit := approvedNSAGDocument(q.ProductID, e)
	if approvedGit {
		e.Excerpt = privacy.PublishedText(e.Excerpt)
		e.Title = gitTitle(q, e.Title)
	} else {
		e.Excerpt = privacy.Text(e.Excerpt)
		e.Title = privacy.Text(e.Title)
	}
	if e.Readable && e.DocumentID != "" {
		tools.allowDocument(q, e.DocumentID)
	}
	// Only an identical search hit and original share a handle. Opening
	// another page or a different overlapping excerpt must not boost it.
	prev := tools.evidence[e.ID]
	if prev.original && e.OriginalSpan == nil {
		// A later identical search result must not erase read boundaries.
		e.OriginalSpan = prev.item.OriginalSpan
	}
	opened := prev.openedHit || e.Readable && len(e.MatchedBy) == 0 && len(prev.item.MatchedBy) != 0
	tools.evidence[e.ID] = citation{product: q.ProductID, item: *e, role: q.VersionRole, object: q.ObjectRef, passageID: passageID, sourceHash: ref, openedHit: opened, original: prev.original, standardReference: prev.standardReference, parentOriginal: prev.parentOriginal}
	// replyLink needs the exact masked marker in the retained citation.
	// Only simplify the copy returned to the model.
	if approvedGit {
		e.Excerpt = publishedGitExcerpt(e.Excerpt)
	}
}

func (tools *turnTools) retainOriginal(q retrieval.Query, e *retrieval.Evidence) {
	tools.retainEvidence(q, e)
	c := tools.evidence[e.ID]
	c.original = true
	tools.evidence[e.ID] = c
}

// A Git search hit may include the end of the preceding part. A read of
// the same part excludes that overlap and has a different handle. Resolve
// only the exact, already opened suffix. Never upgrade the search grant.
func (tools *turnTools) openedOriginal(id string) (string, string) {
	hit, ok := tools.evidence[id]
	if !ok {
		return "", "unknown_selection"
	}
	if hit.original {
		return id, ""
	}
	x := hit.item
	if hit.passageID == "" || hit.role != "current" || !approvedNSAGDocument(hit.product, &x) ||
		len(x.MatchedBy) == 0 || x.DocumentID == "" || x.SourceRef == "" || x.SourceRevision == "" || x.MatchStart < 1 {
		return "", "not_opened"
	}
	var found string
	for candidate, c := range tools.evidence {
		y := c.item
		if !c.original || c.passageID != hit.passageID || c.object != hit.object || c.role != hit.role ||
			!approvedNSAGDocument(c.product, &y) || y.DocumentID != x.DocumentID || y.Title != x.Title ||
			y.SourceRef != x.SourceRef || y.SourceRevision != x.SourceRevision || y.MatchStart != x.MatchStart ||
			y.ApplicableTo != x.ApplicableTo || y.Excerpt == "" || !strings.HasSuffix(x.Excerpt, y.Excerpt) {
			continue
		}
		if found != "" {
			return "", "ambiguous"
		}
		found = candidate
	}
	if found == "" {
		return "", "not_opened"
	}
	return found, ""
}

func (tools *turnTools) readGitDocument(ctx context.Context, q retrieval.Query, id string, start int) (*mcp.CallToolResult, error) {
	begin := time.Now()
	page, err := tools.service.cfg.Knowledge.ReadGitDocument(ctx, q, id, start)
	if err != nil {
		tools.mcpActivity("read_document", "unavailable")
		return mcp.NewToolResultError("当前版本或分页没有可读原文"), nil
	}
	tools.mcpDocumentsRead("read_document", "ok", begin, page.Passages, 0, 0)
	tools.mu.Lock()
	defer tools.mu.Unlock()
	type passage struct {
		ID   string `json:"evidence_id"`
		Text string `json:"text"`
	}
	res := struct {
		Title             string                      `json:"title"`
		ID                string                      `json:"document_id"`
		MatchingRows      []passage                   `json:"matching_rows,omitempty"`
		InterfacePassage  *passage                    `json:"interface_passage,omitempty"`
		Passages          []passage                   `json:"passages"`
		Images            map[string][]string         `json:"images_by_evidence,omitempty"`
		Previous          int                         `json:"previous_start,omitempty"`
		Next              int                         `json:"next_start,omitempty"`
		Sections          []retrieval.DocumentSection `json:"section_links,omitempty"`
		Related           []retrieval.RelatedDocument `json:"related_documents,omitempty"`
		RelatedReferences []string                    `json:"related_references,omitempty"`
	}{Title: gitTitle(q, page.Title), ID: id, Next: page.Next, Sections: page.Sections, Related: page.Related, RelatedReferences: page.RelatedReferences, Images: map[string][]string{}}
	if start > 1 {
		res.Previous = start - 1
	}
	var mode string
	if q.ProductID == "nsag" && q.VersionRole == "current" && len(tools.site) <= 1 {
		mode = deploymentMode(tools.question)
	}
	for _, e := range page.Passages {
		tools.retainOriginal(q, &e)
		tools.includeImages(res.Images, e.ID)
		res.Passages = append(res.Passages, passage{ID: e.ID, Text: e.Excerpt})
		// Highlight verbatim rows only after applying the normal page and
		// privacy filters. They confer no additional citation rights.
		if mode == "" {
			continue
		}
		for _, line := range strings.Split(e.Excerpt, "\n") {
			if len(res.MatchingRows) >= 4 {
				break
			}
			row := strings.TrimSpace(line)
			if len(row) > 512 || !strings.HasPrefix(row, "|") || !strings.HasSuffix(row, "|") {
				continue
			}
			cell, _, ok := strings.Cut(row[1:], "|")
			if label := strings.TrimSpace(cell); ok && (label == mode || label == mode+" `"+haModes[mode]+"`") {
				res.MatchingRows = append(res.MatchingRows, passage{ID: e.ID, Text: row})
			}
		}
	}
	if len(res.MatchingRows) > 0 {
		// A highlighted passage can occur beyond the first twelve digests
		// in the ordinary read trace. Count its selection independently.
		var ids []string
		for _, row := range res.MatchingRows {
			ids = append(ids, row.ID)
		}
		tools.citations("deployment_rows", "matched", time.Time{}, ids)
		if mode == "热备" && len(res.MatchingRows) >= 2 {
			if e := tools.nextInterface(ctx, q, id, page, res.MatchingRows[0].Text); e != nil {
				tools.retainOriginal(q, e)
				tools.includeImages(res.Images, e.ID)
				res.InterfacePassage = &passage{ID: e.ID, Text: e.Excerpt}
			}
		}
	}
	tools.allowRelatedDocuments(q, res.Related)
	return toolJSON(res)
}

// Caller holds tools.mu. A navigation link grants a read, never a citation.
func (tools *turnTools) allowRelatedDocuments(q retrieval.Query, links []retrieval.RelatedDocument) {
	for i := range links {
		link := &links[i]
		link.Title, link.Anchor = gitTitle(q, link.Title), privacy.Text(link.Anchor)
		tools.allowDocument(q, link.DocumentID)
	}
}
