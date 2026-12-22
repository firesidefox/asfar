package aftersales

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"regexp"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/clientsource"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
)

type sourceEvidence struct {
	ID           string `json:"evidence_id"`
	Product      string `json:"product_id"`
	Version      string `json:"version"`
	Module       string `json:"module_id"`
	Commit       string `json:"commit"`
	Scope        string `json:"scope"`
	statusText   string
	coverageNote string
	source.Location
}

func (e sourceEvidence) label() string {
	if e.statusText != "" {
		return e.statusText
	}
	return fmt.Sprintf("%s %s · %s · 提交 %s · %s 第 %d 行", strings.ToUpper(e.Product), e.Version, e.Module, e.Commit, e.File, e.Line) + e.coverageNote
}

const (
	clientSnapshots = "nsag-client-sources"
	moduleSnapshots = "nsag-module-sources"
)

// These two local readers are bound to NSAG's supplemental snapshots.
// An unrelated Git repository must not enable either reader.
func snapshotBinding(p catalog.Product, ref, version string) bool {
	return p.ID == "nsag" && slices.ContainsFunc(p.Resources, func(r catalog.Resource) bool {
		return r.Kind == "repository" && !r.SourceDisabled && r.GitURL == "" && r.Ref == ref && r.Scope.Covers(version)
	})
}

func (tools *turnTools) releaseReader(p catalog.Product, m catalog.Module, version, object string) bool {
	if !tools.nodeAllowed(p.ID, version, object) || !tools.releaseAllowed(version) || !tools.moduleAllowed(p, m.ModuleID) || !tools.branchAllowed(m.Ref) {
		return false
	}
	ref := m.RepositoryRef
	if repo, limited := tools.repositoryLimit(); limited && !strings.EqualFold(ref, repo) {
		return false
	}
	cfg := tools.service.cfg
	return slices.ContainsFunc(p.Resources, func(r catalog.Resource) bool {
		if r.Kind != "repository" || r.SourceDisabled || r.Ref != ref || !r.Scope.Covers(version) {
			return false
		}
		if r.GitURL != "" {
			return cfg.ProductSource != nil
		}
		return ref != clientSnapshots && ref != moduleSnapshots && cfg.ReadSource != nil
	})
}

func (tools *turnTools) sourceTools() (release, client, module bool) {
	if !tools.sourceRequested() {
		return
	}
	for _, p := range tools.service.cfg.Products {
		if !p.Enabled || len(tools.site) > 0 && !slices.ContainsFunc(tools.site, func(o catalog.Observation) bool { return o.ProductID == p.ID }) {
			continue
		}
		for _, v := range p.Versions {
			if v.Status != "draft" && slices.ContainsFunc(v.Modules, func(m catalog.Module) bool {
				return tools.releaseReader(p, m, v.Version, "")
			}) {
				release = true
				break
			}
		}
		if p.ID == "nsag" && tools.snapshotAllowed(false) && tools.branchAllowed("") {
			inScope := func(ref string) bool {
				if len(tools.site) == 0 {
					return snapshotBinding(p, ref, "")
				}
				return slices.ContainsFunc(tools.site, func(o catalog.Observation) bool {
					return o.ProductID == p.ID && catalog.Role(o.Role) == "current" && snapshotBinding(p, ref, o.Version)
				})
			}
			client, module = inScope(clientSnapshots), inScope(moduleSnapshots)
		}
	}
	return
}

var sourceRequest = regexp.MustCompile(`(?i)源码|源代码|代码(?:里|中|位置|定位|行号|文件|仓库|路径)|(?:查找|定位|查询|检索)代码|\bsource code\b`)
var namedModule = regexp.MustCompile(`(?i:\b(?:apisix|pps|vpn|spa)\b)`)
var moduleCorrection = correctionPattern(namedModule)

const (
	sourceDecline = `(?:不(?:要|用|需要|必|许|能)?|别|无需|无须|勿|禁止)\s*(?:再)?(?:去)?\s*`
	lookupVerb    = `(?:查(?:询|看|找|阅)?|看(?:看|下)?|翻(?:看|阅)?|读取?|访问|搜(?:索)?|检索|定位)`
	lookupOnly    = `(?:只|仅)(?:需要|需)?`
	onlyLookup    = lookupOnly + lookupVerb + `(?:一下)?`
	declineLookup = sourceDecline + lookupVerb + `(?:一下)?`

	// Source requests and their restrictions must recognize the same verbs.
	// Keep the client manual and gateway selectors on the general lookup verbs.
	sourceLookup        = `(?:` + lookupVerb + `|核对|核实|分析|参考|比对|对照)(?:一下)?`
	onlySourceLookup    = lookupOnly + sourceLookup
	declineSourceLookup = sourceDecline + sourceLookup
	declineEdit         = sourceDecline + `(?:修改|更改|改动?|编辑)`
	sourceNoun          = `(?:源码|源代码|代码)`
	sourcePrefix        = `\s*(?:[a-z0-9_.-]+\s*)?(?:网关|客户端|服务端|模块)?\s*的?\s*`
	sourceTarget        = sourcePrefix + sourceNoun
	moduleName          = `[a-z0-9][a-z0-9_.:-]*`
	// A comma after "模块" can start a new clause about a different component.
	moduleJoin    = `\s*(?:(?:模块\s*)?(?:、|/|和|与|以及|及|跟)|[，,])\s*`
	moduleIDs     = `\s*((?:` + moduleName + moduleJoin + `)*` + moduleName + `)\s*`
	moduleList    = moduleIDs + `(?:这?[一二两三四五六七八九十0-9]+个)?模块`
	moduleTarget  = moduleList + `(?:的?\s*` + sourceNoun + `)?(?:快照)?`
	shortSource   = moduleIDs + `的?\s*` + sourceNoun + `(?:快照)?`
	releaseLabel  = `(?:发布版|发行版|(?:现场|当前|本机)(?:已?安装|对应)?的?版本?)`
	releaseDigits = `[0-9]+(?:\.[0-9]+){2,}`
	releaseNumber = `(?:(?:现场|当前|本机)\s*)?v?` + releaseDigits + `\b\s*(?:版本?)?`
	releaseSuffix = `(?:所?对应)?的?`
)

var declinedSource = regexp.MustCompile(`(?i)` + declineSourceLookup + sourceTarget + `|` +
	sourceNoun + `\s*(?:先|暂时)?` + declineSourceLookup +
	`|\b(?:do not|don't) (?:search|read|check) (?:the )?source code\b`)
var declinedSourceEdit = regexp.MustCompile(`(?i)` + declineEdit + sourceTarget + `|` + sourceNoun + `\s*(?:先|暂时)?` + declineEdit)
var locateSymbol = regexp.MustCompile(`(?:只|仅)定位\s*[a-zA-Z_][a-zA-Z0-9_.]+`)
var manualOnly = regexp.MustCompile(`(?:只|仅)(?:需要|需)?(?:按|根据|参考|查阅?|查看|看|用)\s*(?:产品|使用|操作)?(?:手册|文档|知识库)`)
var releaseOnly = regexp.MustCompile(`(?i)` + onlySourceLookup + `\s*(?:` + moduleName + `\s+)?(?:` + releaseLabel + `|(` +
	releaseNumber + `)` + releaseSuffix + `(?:` + sourceTarget + `|` + moduleList + `|` + shortSource + `))`)
var sourceVersion = regexp.MustCompile(releaseDigits)
var declinedRelease = regexp.MustCompile(`(?i)` + declineSourceLookup + `\s*(?:` + moduleName + `\s+)?(?:` + releaseLabel + `|` +
	releaseNumber + `)` + releaseSuffix + `\s*` + sourceNoun)
var declinedSnapshot = regexp.MustCompile(`(?i)` + declineSourceLookup + sourcePrefix + `(?:` + sourceNoun + `)?快照|(?:源码)?快照\s*(?:先|暂时)?` + declineSourceLookup)
var moduleNames = regexp.MustCompile(`(?i)` + moduleName)

// An explicit but unparseable list ("只查刚才说的两个模块") grants no module.
var onlyModule = regexp.MustCompile(`(?i)` + onlySourceLookup + `\s*(?:(?:(` + moduleName + `)\s+)?(?:` + releaseLabel + `|` + releaseNumber + `)` +
	releaseSuffix + `)?(?:` + moduleList + `|` + shortSource + `|[^，。；,;\n]*模块|\s*(` + sourceNoun + `))`)
var excludedModule = regexp.MustCompile(`(?i)` + declineSourceLookup + moduleTarget + `|` + moduleTarget + `\s*(?:先|暂时)?` + declineSourceLookup +
	`|` + declineSourceLookup + shortSource + `|` + shortSource + `\s*(?:先|暂时)?` + declineSourceLookup +
	`|` + declineSourceLookup + moduleIDs + `(?:[，。；,;\n！？?!]|$)`)
var onlyRepository = regexp.MustCompile(`(?i)` + onlySourceLookup + `\s*(?:(` + moduleName + `)\s*(?:的)?仓库|[^，。；,;\n]*仓库)`)
var declinedRepository = regexp.MustCompile(`(?i)` + declineSourceLookup + `[^，。；,;\n]*仓库|仓库\s*(?:先|暂时)?` + declineSourceLookup)

// Bind a node only when it qualifies a source request or is the complete
// selection. "只查主机日志" must not narrow a separate source request.
var sourceNode = regexp.MustCompile(`(?i)(?:(` + onlySourceLookup + `)|` + declineSourceLookup + `)\s*(主机|备机)\s*` +
	`(?:(?:当前|现场|安装)?版本?)?` + releaseSuffix + `\s*((?:` + releaseNumber + releaseSuffix + `)?(?:` +
	moduleList + `|` + shortSource + `|` + sourceNoun + `)|[，。；,;\n！？?!]|$)`)

// Return the latest explicit node selection. An exclusion alone can
// select only a positively identified opposite node. Conflicts select none.
func (tools *turnTools) sourceNodeLimit() (string, bool) {
	for text := range tools.sourceInstructions() {
		var selected string
		for _, match := range sourceNode.FindAllStringSubmatch(text, -1) {
			node := match[2]
			if match[1] == "" {
				if node == "主机" {
					node = "备机"
				} else {
					node = "主机"
				}
			}
			if selected != "" && selected != node {
				return "", true
			}
			selected = node
		}
		if selected != "" {
			return selected, true
		}
	}
	return "", false
}

func (tools *turnTools) nodeAllowed(product, version, object string) bool {
	node, limited := tools.sourceNodeLimit()
	if !limited {
		return true
	}
	return node != "" && slices.ContainsFunc(tools.site, func(o catalog.Observation) bool {
		return o.ProductID == product && o.Node == node && catalog.Role(o.Role) == "current" &&
			o.Source != "" && o.ObjectRef != "" && (object == "" || o.ObjectRef == object) &&
			o.VersionStatus != "conflict" && o.Version == version
	})
}

// Only carry observations from a verified pair, not locations, evidence
// handles or the prior SDK thread. The new message must request a lookup.
func (p *modelInput) continuesNodeSource(m ingress.Message, prior conversation) bool {
	if !prior.SourceNodes || !prior.recentReply(m) || len(prior.Facts) >= 8 || len(prior.Site) != 2 ||
		len(p.Site)+len(m.Images)+len(m.QuotedImages) > 0 || requestsHandoff(m) ||
		newTopic.MatchString(m.Text) || ticketMention.MatchString(m.Text) || directTransfer.MatchString(handoffText(m.Text)) {
		return false
	}
	text := strings.TrimSpace(m.Text)
	if !m.Quoted && !strings.HasPrefix(text, "接着") && !strings.HasPrefix(text, "这次") && !strings.HasPrefix(text, "改为") {
		return false
	}
	a, b := prior.Site[0], prior.Site[1]
	if a.ProductID != b.ProductID || a.ObjectRef == b.ObjectRef || a.Node == "" || b.Node == "" || a.Node == b.Node ||
		a.Role != "current" || b.Role != "current" || a.VersionStatus != "confirmed" || b.VersionStatus != "confirmed" {
		return false
	}
	current := turnTools{question: text}
	node, limited := current.sourceNodeLimit()
	return limited && node != "" && current.sourceRequested()
}

var sameDeviceSource = regexp.MustCompile(`(?:这台|该台|该设备|该网关|刚才的设备|刚才的网关)`)
var exactSourceLocation = regexp.MustCompile(`文件|行号|源码位置|代码位置`)

// An explicit reference to the single previously confirmed device can carry
// its version into a new source lookup, without carrying any source evidence.
func (p *modelInput) continuesDeviceSource(m ingress.Message, prior conversation) bool {
	if !prior.recentReply(m) || !prior.LastComposed || len(prior.Facts) >= 8 || len(prior.Site) != 1 ||
		len(p.Site)+len(m.Images)+len(m.QuotedImages) > 0 || requestsHandoff(m) ||
		newTopic.MatchString(m.Text) || ticketMention.MatchString(m.Text) || sourceVersion.MatchString(m.Text) || !sameDeviceSource.MatchString(m.Text) {
		return false
	}
	o := prior.Site[0]
	if o.Role != "current" || o.VersionStatus != "confirmed" || o.Version == "" || o.Source == "" || o.ObjectRef == "" ||
		strings.HasSuffix(o.Version, ".x") || !p.onlyProduct(o.ProductID, m.Text) {
		return false
	}
	current := turnTools{question: m.Text}
	return current.sourceRequested() && current.releaseAllowed(o.Version)
}

// A configured product can have a confirmed release without a matching
// source snapshot. Report this independently of any other release's pins.
func (tools *turnTools) missingReleaseSource(p modelInput) string {
	if len(p.Site) != 1 || !exactSourceLocation.MatchString(tools.message) || !tools.sourceRequested() ||
		tools.snapshotAllowed(true) || tools.skipRecovery(p) {
		return ""
	}
	o := p.Site[0]
	product, ok := catalog.Find(tools.service.cfg.Products, o.ProductID)
	if !ok || o.VersionStatus != "confirmed" || o.Role != "current" {
		return ""
	}
	v, ok := o.Release(product)
	if !ok || len(v.Modules) != 0 {
		return ""
	}
	tools.activity("release_source", "not_configured")
	return "**" + product.Code + " " + v.Version + " 已确认版本，但该版本尚未配置对应的已核实源码快照。**\n\n无法给出该安装版本的准确源码文件和行号。可按该版本已发布的资料核对功能入口，或补齐实际安装构建对应的源码提交后再查证。〔" + product.ID + " · 产品中心版本及源码绑定〕"
}

// Keep the other selectors on a positive request, e.g. "只查备机的 admin
// 源码". Excluding one node cannot initiate a new lookup on its own.
func withoutSourceNode(text string) string {
	return sourceNode.ReplaceAllStringFunc(text, func(clause string) string {
		match := sourceNode.FindStringSubmatch(clause)
		if match[1] == "" {
			return " "
		}
		return match[1] + " " + match[3]
	})
}

// Pasted configuration may contain an example request, but never selects
// a reader. sourceTerm still checks symbols against the original messages.
func (tools *turnTools) sourceInstructions() iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, answer := range slices.Backward(tools.answers) {
			if !yield(catalog.WithoutConfigExamples(answer)) {
				return
			}
		}
		yield(catalog.WithoutConfigExamples(tools.question))
	}
}

// An exclusive version narrows the already confirmed current devices.
// It never establishes a new site observation.
func (tools *turnTools) releaseAllowed(version string) bool {
	for text := range tools.sourceInstructions() {
		if match := releaseOnly.FindStringSubmatch(withoutSourceNode(text)); match != nil && match[1] != "" {
			return sourceVersion.FindString(match[1]) == version
		}
	}
	return true
}

// A short follow-up retains the last exclusive selection. An ambiguous
// selection must not authorize the full family just because "spa" matched.
func (tools *turnTools) repositoryLimit() (string, bool) {
	for text := range tools.sourceInstructions() {
		if match := onlyRepository.FindStringSubmatch(text); match != nil {
			return match[1], true
		}
	}
	return "", false
}

// Require a request in the same clause as the subject. Reporting that the
// site has no source or snapshot is not a request to inspect one.
func lookupIntent(subject string) *regexp.Regexp {
	subject = "(?:" + subject + ")"
	const clause = `[^，。；,;\n]*`
	const action = `(?:` + sourceLookup + `|\b(?:check|read|search|find|locate)\b)`
	return regexp.MustCompile(`(?i)` + action + clause + subject + `|` + subject + clause + `(?:` + action + `|位置|行号|路径|在哪|哪里|哪行|如何|怎么)`)
}

var readSource = lookupIntent(sourceNoun + `|\bsource code\b`)
var readSnapshot = lookupIntent("快照")
var releaseSourceRequest = lookupIntent(`(?:最新(?:发布|发行)?版|发布版|发行版|正式版|已安装版本)`)

const branchName = `([a-zA-Z0-9_./-]+)`

var namedBranch = regexp.MustCompile(branchName + `\s*分支|分支\s*[：:]?\s*` + branchName)
var declinedBranch = regexp.MustCompile(declineSourceLookup + `[^，。；,;\n]*分支|分支\s*(?:先|暂时)?` + declineSourceLookup)

// Neither a tag of the same name nor an unlabelled HEAD proves which
// branch was read. Short follow-ups retain the last explicit branch.
func (tools *turnTools) branchAllowed(ref string) bool {
	for text := range tools.sourceInstructions() {
		if !strings.Contains(text, "分支") {
			continue
		}
		if declinedBranch.MatchString(text) {
			return false
		}
		matches := namedBranch.FindAllStringSubmatch(text, -1)
		if len(matches) == 0 {
			continue
		}
		for _, match := range matches {
			want := "refs/heads/" + strings.TrimPrefix(match[1]+match[2], "refs/heads/")
			if ref != want {
				return false
			}
		}
		return true
	}
	return true
}

// “不要修改源码” alone neither asks for a lookup nor retracts a previous
// read request. Keep an independent request to locate a named symbol.
func sourceReadRequest(text string) bool {
	if !sourceRequest.MatchString(text) {
		return false
	}
	rest := declinedSourceEdit.ReplaceAllString(text, " ")
	return readSource.MatchString(rest) || locateSymbol.MatchString(rest)
}

func (tools *turnTools) sourceRequested() bool {
	// A later withdrawal overrides the original request. A short reply
	// with just an error code or a corrected name preserves that decision.
	for answer := range tools.sourceInstructions() {
		answer = withoutSourceNode(answer)
		// Declining a snapshot or one module still permits a separate request.
		if declinedRelease.MatchString(answer) {
			return false
		}
		answer = excludedModule.ReplaceAllString(answer, " ")
		answer = declinedSnapshot.ReplaceAllString(answer, " ")
		if manualOnly.MatchString(answer) || declinedSource.MatchString(answer) || declinedRepository.MatchString(answer) {
			return false
		}
		if sourceReadRequest(answer) {
			return true
		}
	}
	return false
}

// A versioned module needs explicit consent to use a non-release snapshot.
// Short follow-ups preserve the most recent decision about snapshots.
func (tools *turnTools) snapshotAllowed(requireExplicit bool) bool {
	if _, limited := tools.sourceNodeLimit(); limited {
		return false
	}
	for text := range tools.sourceInstructions() {
		// A module-specific exclusion is neither a snapshot request for
		// other modules nor a withdrawal of an independent request.
		text = excludedModule.ReplaceAllString(text, " ")
		if declinedSnapshot.MatchString(text) || releaseOnly.MatchString(text) {
			return false
		}
		if readSnapshot.MatchString(text) {
			return true
		}
		if releaseSourceRequest.MatchString(text) {
			return false
		}
	}
	return !requireExplicit
}

// Mentioning where an error occurred does not restrict the lookup to that module.
// An unversioned repository has no module mapping (empty ID), so it cannot
// satisfy an explicit inclusion or exclusion.
func (tools *turnTools) moduleAllowed(p catalog.Product, module string) bool {
	// "只查 NSAG 源码" selects the product, while "只查 NSAG 模块"
	// selects a specific module. Never infer a module from a version.
	listed := func(list string, shorthand bool) bool {
		return slices.ContainsFunc(moduleNames.FindAllString(list, -1), func(id string) bool {
			if shorthand && strings.EqualFold(id, p.ID) {
				return true
			}
			return strings.EqualFold(id, module)
		})
	}
	for text := range tools.sourceInstructions() {
		text = withoutSourceNode(text)
		for _, match := range excludedModule.FindAllStringSubmatch(text, -1) {
			if module == "" || listed(match[1], false) || listed(match[2], false) ||
				slices.ContainsFunc(match[3:], func(list string) bool { return listed(list, true) }) {
				return false
			}
		}
		for _, match := range onlyModule.FindAllStringSubmatch(text, -1) {
			if match[1] != "" && !strings.EqualFold(match[1], p.ID) {
				return false
			}
			// A bare request for source narrows no module by itself.
			if match[4] != "" {
				continue
			}
			return listed(match[2], false) || listed(match[3], true)
		}
	}
	return true
}

func (tools *turnTools) querySource(ctx context.Context, req mcp.CallToolRequest, product catalog.Product, q catalog.Selection) (*mcp.CallToolResult, error) {
	for k := range req.GetArguments() {
		switch k {
		case "product_id", "version", "version_role", "module_id", "query", "object_ref", "evidence_refs":
		default:
			return mcp.NewToolResultError("不支持的源码查询字段"), nil
		}
	}
	module := req.GetString("module_id", "")
	m, err := tools.site.Source(product, q, module)
	if !tools.sourceRequested() || err != nil || q.Version == "" || module == "" || !tools.releaseReader(product, m, q.Version, q.ObjectRef) {
		return mcp.NewToolResultError("没有可读取的唯一现场源码快照"), nil
	}
	query, failure := tools.sourceTerm(req)
	if failure != nil {
		return failure, nil
	}
	locations, err := tools.readProductSource(ctx, product, m, query)
	subject := strings.ToUpper(product.ID) + " " + q.Version + " · " + m.ModuleID
	if tools.service.current(ctx, tools.turn) != nil || err != nil && !errors.Is(err, source.ErrNoSourceFiles) {
		tools.activity("source", "unavailable")
		return mcp.NewToolResultError("源码不可用"), nil
	}
	if err != nil {
		return tools.emptySource(subject)
	}
	var hits []sourceEvidence
	for _, loc := range locations {
		hits = append(hits, sourceEvidence{Product: product.ID, Version: q.Version, Module: m.ModuleID, Commit: m.CommitSHA[:12], Scope: "release", Location: loc})
	}
	return tools.sourceLocations(hits, nil, subject)
}

func (tools *turnTools) sourceTerm(req mcp.CallToolRequest) (string, *mcp.CallToolResult) {
	query := strings.TrimSpace(req.GetString("query", ""))
	// Restrict both readers to literal terms supplied by the user.
	if query == "" || privacy.Text(query) != query || !strings.Contains(tools.question+"\n"+strings.Join(tools.answers, "\n"), query) {
		return "", mcp.NewToolResultError("请使用提问中的函数名、错误码或日志原文")
	}
	tools.mu.Lock()
	defer tools.mu.Unlock()
	tools.sourceCalls++
	if tools.sourceCalls > 4 {
		return "", mcp.NewToolResultError("本轮源码查询次数已达上限")
	}
	return query, nil
}

func (tools *turnTools) snapshotSource(ctx context.Context, req mcp.CallToolRequest, product catalog.Product) (*mcp.CallToolResult, error) {
	cfg := tools.service.cfg
	o, err := tools.site.Resolve(selection(req, ""))
	if err != nil || o.Role != "current" || !cfg.ComposeGuidance || cfg.Knowledge == nil || !tools.sourceRequested() {
		return mcp.NewToolResultError("请明确要定位源码的产品范围"), nil
	}
	if _, err := cfg.Knowledge.GitReferences(tools.knowledgeQuery(o, "answer", "")); err != nil {
		return mcp.NewToolResultError("没有可用的关联快照"), nil
	}
	read, name, binding := cfg.ClientSource, req.GetString("client", ""), clientSnapshots
	inventory, reader := cfg.ClientCoverage, cfg.clientReader
	var named bool
	if req.Params.Name == "query_module_source" {
		read, name, binding = cfg.ModuleSource, req.GetString("module", ""), moduleSnapshots
		inventory, reader = cfg.ModuleCoverage, cfg.moduleReader
		named = slices.Contains(tools.latestNames(namedModule, moduleCorrection), name)
	} else {
		// A correction replaces prior clients. A comparison can name several,
		// but a substring of an error code is not a client selection.
		named = slices.Contains(tools.clientContext(), name)
	}
	if !tools.branchAllowed("") {
		return mcp.NewToolResultError("无法用未标注分支的快照核对指定分支"), nil
	}
	if !tools.snapshotAllowed(binding == moduleSnapshots && o.Version != "") {
		return mcp.NewToolResultError("指定版本请查该发布版登记的模块"), nil
	}
	if read == nil || !snapshotBinding(product, binding, o.Version) || name == "" || !named || !tools.moduleAllowed(product, name) {
		return mcp.NewToolResultError("请明确要定位源码的模块或客户端名称"), nil
	}
	subject := strings.ToUpper(name)
	if repo, limited := tools.repositoryLimit(); limited {
		view, err := reader.OnlyRepository(name, repo)
		if err != nil {
			return mcp.NewToolResultError("无法在当前范围核对指定仓库，请确认仓库名和所属模块"), nil
		}
		read, inventory = view.Lookup, view.Coverage
		subject += " · " + repo
	}
	term, failure := tools.sourceTerm(req)
	if failure != nil {
		return failure, nil
	}
	var coverage *clientsource.Coverage
	if inventory != nil {
		info, err := inventory(name)
		if err != nil {
			tools.activity("source", "unavailable")
			return mcp.NewToolResultError("未识别该快照范围"), nil
		}
		coverage = &info
		if len(info.Available) == 0 {
			return tools.sourceLocations(nil, coverage, subject)
		}
	}
	hits, err := read(ctx, name, term)
	if err != nil {
		tools.activity("source", "unavailable")
		return mcp.NewToolResultError("未取得该源码快照"), nil
	}
	var entries []sourceEvidence
	for _, h := range hits {
		scope, label := "snapshot", "源码"
		if coverage != nil {
			scope = coverage.Scope(h.Repo)
			switch scope {
			case "main":
				label = "主仓"
			case "companion":
				label = "专属组件"
			case "shared":
				label = "共用组件"
			default:
				continue
			}
		}
		entries = append(entries, sourceEvidence{Product: name, Version: label + "快照（未关联发布版）", Scope: scope, Module: h.Repo, Commit: h.Commit, Location: source.Location{File: h.File, Line: h.Line}})
	}
	return tools.sourceLocations(entries, coverage, subject)
}

func (tools *turnTools) emptySource(subject string) (*mcp.CallToolResult, error) {
	return tools.sourceStatus(map[string]any{"evidence": []sourceEvidence{}}, "no_source_files",
		subject+" 的当前快照没有可检索的源码文本。不能据此判断功能是否存在。")
}

func (tools *turnTools) sourceStatus(result map[string]any, status, note string) (*mcp.CallToolResult, error) {
	id := uuid.NewString()
	tools.mu.Lock()
	if tools.sources == nil {
		tools.sources = make(map[string]sourceEvidence)
	}
	tools.sources[id] = sourceEvidence{statusText: note}
	tools.mu.Unlock()
	result["status_evidence_id"], result["status"] = id, status
	tools.activity("source", status)
	return toolJSON(result)
}

func (tools *turnTools) sourceLocations(hits []sourceEvidence, coverage *clientsource.Coverage, subject string) (*mcp.CallToolResult, error) {
	var warning string
	if coverage != nil && len(coverage.Unavailable) > 0 {
		warning = "部分源码仓库已配置但当前不可读。"
		if slices.Contains(coverage.Unavailable, coverage.Primary) {
			warning = "主仓已配置但当前不可读。"
		}
	}
	if coverage != nil && len(coverage.NoSourceFiles) > 0 {
		switch {
		case slices.Contains(coverage.NoSourceFiles, coverage.Primary):
			warning += "主仓快照没有可检索的源码文本。"
		case len(coverage.Available)+len(coverage.Unavailable) == 0:
			warning += "当前可读的专属快照没有可检索的源码文本。"
		default:
			warning += "部分已配置仓库没有可检索的源码文本。"
		}
	}
	tools.mu.Lock()
	if tools.sources == nil {
		tools.sources = make(map[string]sourceEvidence)
	}
	evidence := make([]sourceEvidence, 0, len(hits))
	for _, e := range hits {
		if !e.Location.Valid() {
			continue
		}
		e.ID = uuid.NewString()
		if warning != "" {
			e.coverageNote = "。" + warning
		}
		tools.sources[e.ID] = e
		evidence = append(evidence, e)
	}
	tools.mu.Unlock()
	result := map[string]any{"evidence": evidence}
	if coverage != nil {
		// Preset family lists describe possible repositories, not mandatory
		// product configuration. Publish only the configured inventory.
		details := map[string]any{"available": coverage.Available, "shared": coverage.Shared}
		if len(coverage.Unavailable) > 0 {
			details["unavailable"] = coverage.Unavailable
		}
		if len(coverage.NoSourceFiles) > 0 {
			details["no_source_files"] = coverage.NoSourceFiles
		}
		result["coverage"] = details
	}
	if len(evidence) == 0 {
		status := "no_match"
		note := subject + " 在已查源码中未找到可显示的匹配位置。请核对模块和关键词，不能据此判断功能是否存在。"
		if coverage != nil && len(coverage.Available) == 0 {
			status = "missing_snapshot"
			note = subject + " 当前配置没有可查的专属源码快照。"
			if len(coverage.Unavailable) > 0 {
				status = "unavailable"
				note = subject + " " + warning
			} else if len(coverage.NoSourceFiles) > 0 {
				status = "no_source_files"
				note = subject + " " + warning + "不能据此判断功能是否存在。"
			}
			if coverage.SharedOnly {
				note += "仅有共用组件，无法据此定位该产品的实现。"
			}
		} else if warning != "" {
			note += warning
		}
		return tools.sourceStatus(result, status, note)
	}
	result["status"] = "matched"
	tools.activity("source", "matched")
	return toolJSON(result)
}
