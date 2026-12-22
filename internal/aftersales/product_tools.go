package aftersales

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

type fact struct {
	catalog.Verification
	VerificationRef string `json:"verification_ref"`
	Outcome         string `json:"outcome"`
}

func (tools *turnTools) registerProducts(srv *server.MCPServer, readOnly, product mcp.ToolOption) {
	common := []mcp.ToolOption{readOnly, product, mcp.WithString("version_role", mcp.Enum("current", "target", "previous")),
		mcp.WithString("object_ref"), mcp.WithArray("evidence_refs", mcp.WithStringItems(), mcp.Description("仅用于区分多台设备，取 observations 中的 source_ref，不能传检索结果的 evidence_id。单台设备省略。"))}
	add := func(name, desc string, opts ...mcp.ToolOption) {
		args := slices.Concat(common, []mcp.ToolOption{mcp.WithDescription(desc)}, opts)
		srv.AddTool(mcp.NewTool(name, args...), tools.call)
	}
	if cfg := &tools.service.cfg; cfg.ComposeGuidance && cfg.Knowledge != nil && len(cfg.Products) > 0 {
		add("get_product", "核对产品及适用的 product_skills。多台设备分别传 observations 中的 object_ref 和 version_role，读取技能时沿用同一范围。")
	} else {
		srv.AddTool(mcp.NewTool("get_product", readOnly, mcp.WithDescription("核对一个产品 ID"), product), tools.call)
	}
	version := mcp.WithString("version")
	description := "在该产品已审核资料中查证。仅 evidence 可引用。省略版本参数仍使用本对象已确认的版本。"
	if tools.service.cfg.Handbook != nil {
		description = "用产品关键词、错误原文或字段名查询手册 manual 和审核摘录 evidence。只引用直接相关且适用的证据。"
	}
	add("search_product_knowledge", description, version, mcp.WithString("query"), mcp.WithString("purpose", mcp.Enum("answer", "identify")), mcp.WithString("image_ref"))
	if len(tools.service.cfg.Products) == 0 {
		return
	}
	add("wiki_index", "列出版本范围内已审核的专题。", version)
	add("wiki_search", "检索版本范围内的专题。", version, mcp.WithString("query", mcp.Required()))
	add("wiki_read_page", "展开已审核专题和原文引用。", version, mcp.WithString("page_ref", mcp.Required()))
	readDesc := "读取范围内的原文。B 组请传本轮已读专题的 source_ref。"
	if tools.service.cfg.ComposeGuidance {
		readDesc = "读本轮 evidence 或 leads 中 readable=true 的 Git 文档或 related_documents 关联原文。传 product_id 和 document_id。start 默认 1，可传 match_start 或 additional_starts 中的位置。本篇目录 section_links 命中时沿用 document_id，传该节 start，续读传 next_start。关联文档用其 document_id 和 start。只引用实际读到的 passages 的 evidence_id。Wiki 原文另传已读专题 source_ref。"
	}
	readOpts := []mcp.ToolOption{version, mcp.WithString("document_id", mcp.Required()), mcp.WithString("source_ref"), mcp.WithNumber("start")}
	if tools.service.cfg.Handbook != nil {
		readDesc += "手册需续读时用本轮返回的 manual: 开头的 document_id，direction 选 previous 查上文或 next 查下文，不传 source_ref。只引用返回的 evidence_id。"
		readOpts = append(readOpts, mcp.WithString("direction", mcp.Enum("previous", "next")))
	}
	add("read_document", readDesc, readOpts...)
	releaseSource, clientSource, moduleSource := tools.sourceTools()
	repository := slices.ContainsFunc(tools.service.cfg.Products, func(p catalog.Product) bool { return len(tools.sourceRepositories(p)) > 0 })
	offeredSource := false
	offer := func(kind string) {
		offeredSource = true
		tools.activity("source_tool", kind)
	}
	const location = " 命中只证明关键词位置，按 evidence_id 引用。无命中时以 status_evidence_id 作为 guidance 的唯一引用。"
	if tools.service.cfg.ComposeGuidance && tools.service.cfg.Knowledge != nil {
		if tools.service.cfg.ModuleSource != nil && moduleSource {
			offer("module")
			add("query_module_source", "仅用户明确查 NSAG 辅助模块快照源码时定位原文关键词。与发行版本无关联，严禁代替 query_source 查询现场版。"+location, version, mcp.WithString("module", mcp.Required(), mcp.Enum("apisix", "pps", "vpn", "spa")), mcp.WithString("query", mcp.Required()))
		}
		if tools.service.cfg.ClientSource != nil && clientSource {
			offer("client")
			add("query_client_source", "明确要求 NSAG 客户端源码时，在关联客户端已镜像的提交中定位原文关键词。不能证明发行版本、安装状态或原因。"+location, version, mcp.WithString("client", mcp.Required(), mcp.Enum("sslclient", "oneconnect", "sslproxy", "scp")), mcp.WithString("query", mcp.Required()))
		}
		if tools.service.cfg.ClientKnowledge != nil {
			client := mcp.Enum("sslclient", "oneconnect", "sslproxy", "scp", "tbsg")
			add("search_client_knowledge", "在 NSAG 关联客户端库按故障、错误码或字段检索。可省略 client 消歧。结果仅作线索，id 只用于读页。优先读取同一客户端中直接相关且 answerable=true 的资料，有 match_start 时传给 read_client_document 的 start。", version, mcp.WithString("client", client), mcp.WithString("query", mcp.Required()))
			add("read_client_document", "按本轮命中的 product（传给 client）和 id 读客户端资料。start 为正整数页号，优先传 match_start，默认 1，续读传 page.next。仅返回 evidence_id 时可用于一般操作指导。reference_only=true 时按 next_step 继续查证。", version, mcp.WithString("client", mcp.Required(), client), mcp.WithString("id", mcp.Required()), mcp.WithNumber("start"))
		}
		add("search_product_references", "查产品技能、模块事实表和原始素材。query 先查短语，未命中时按空格分词，match_mode=terms 仅表示同一页或路径含全部词。备选词用 | 分隔。path 可选。保持产品和设备范围，按 locations 的 path 和 start 调用 read_product_reference。结果只作线索，不能引用。未命中请改查正式资料。", version, mcp.WithString("query", mcp.Required()), mcp.WithString("path"))
		add("read_product_reference", "读取查证参考。产品指引用 AGENTS.md，技能用 .agents/skills/技能名/SKILL.md，原始素材用检索返回的 path，配套手册、模块注册表和事实表用 related_references 返回的路径。start 默认 1，用 next_start 续读。从 related_documents 取 document_id 和可选 start 调用 read_document，引用正式原文。", version, mcp.WithString("path", mcp.Required()), mcp.WithNumber("start"))
	}
	add("get_version", "查询发布记录。发布版本不能证明设备已安装此版。", mcp.WithString("version", mcp.Required()))
	if tools.service.cfg.HistoricalIssues {
		add("search_historical_issues", "具体错误或现场处理经验不足时按实际报错词搜索历史工单，最多两次。结果仅为候选。", version, mcp.WithString("query", mcp.Required()))
		add("read_historical_issue", "读取本轮历史候选正文及公开处理记录，引用仅证明历史记录。", version, mcp.WithString("issue_id", mcp.Required()))
	}
	if tools.service.cfg.ReadIssues != nil {
		add("search_issues", "按单号或完整补丁号查询。NSAG 离线索引仅收录范围和部分补丁目录，不含工单正文。start 从 1 开始，每次最多 20 条，NSAG 补丁目录最多 50 条。", version, mcp.WithString("query", mcp.Required()), mcp.WithNumber("start"))
		add("get_issue", "使用检索返回的 issue_id 查项目内记录。verified=false 不能证明正文或附件。若返回 evidence_id，查询状态时单独用 guidance 引用该 ID，服务会回显实际查到的范围和状态。", version, mcp.WithString("issue_id", mcp.Required()))
	}
	if tools.offerSourceVerification() {
		offer("verification")
		add("verify_release_source", "核实匹配版本的默认设置、告警触发条件、代码实现或资料冲突。返回固定提交的源码上下文，仅证明标准实现。已知模块时指定 module_id，可分别查询具体字段、界面标签、路径或生效方法，不要求提问人预先知道实现标识；若生成模块未知，按现场错误原文在当前版本已配置模块中精确查找一次。现场版本未知但需要先给标准参考时，从 get_product 选择已登记的 release_version 与 module_ids，传 standard_reference=true 和 module_id；答复明确现场版本尚未确认。query 使用具体技术标识或错误原文。", mcp.WithString("version", mcp.Required()), mcp.WithString("module_id"), mcp.WithString("query", mcp.Required()), mcp.WithBoolean("standard_reference"))
	}
	if releaseSource {
		offer("release")
		add("query_source", "仅按唯一现场版本与已登记模块定位用户原文中的关键词。指定主机或备机时按 observations 的 node 选择 object_ref 和现用版本，未明确对应关系先追问，不能按顺序猜。source_reader_configured 只表示配置了读取器，不能证明提交可读。"+location, mcp.WithString("version", mcp.Required()), mcp.WithString("module_id", mcp.Required()), mcp.WithString("query", mcp.Required()))
	}
	if repository {
		offer("repository")
		srv.AddTool(mcp.NewTool("query_repository", readOnly, product,
			mcp.WithDescription("仅明确请求源码且未指定版本时，按 get_product 返回的 repositories 名称定位提问中的原文。仓库快照未关联发布版。"+location),
			mcp.WithString("repository_ref", mcp.Required()), mcp.WithString("query", mcp.Required())), tools.call)
	}
	if !offeredSource && tools.sourceRequested() {
		tools.activity("source_tool", "none")
	}
	add("query_compatibility", "按产品方向、用途和各自角色核验。两个版本角色省略时分别使用现场版本。", version,
		mcp.WithString("related_product_id", mcp.Required()), mcp.WithString("usage", mcp.Required()),
		mcp.WithString("related_version"), mcp.WithString("related_version_role", mcp.Enum("current", "previous", "target")),
		mcp.WithString("related_object_ref"), mcp.WithArray("related_evidence_refs", mcp.WithStringItems()))
}

func selection(req mcp.CallToolRequest, prefix string) catalog.Selection {
	return catalog.Selection{ProductID: req.GetString(prefix+"product_id", ""), Version: req.GetString(prefix+"version", ""),
		Role: catalog.Role(req.GetString(prefix+"version_role", "")), ObjectRef: req.GetString(prefix+"object_ref", ""), Refs: req.GetStringSlice(prefix+"evidence_refs", nil)}
}

func (tools *turnTools) product(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	cfg := tools.service.cfg
	q := selection(req, "")
	product, ok := catalog.Find(cfg.Products, q.ProductID)
	if !ok {
		return mcp.NewToolResultError("产品未启用"), nil
	}
	switch req.Params.Name {
	case "query_module_source", "query_client_source":
		return tools.snapshotSource(ctx, req, product)
	case "search_client_knowledge", "read_client_document":
		return tools.clientTool(ctx, req)
	case "search_product_references", "read_product_reference":
		return tools.productReference(req)
	case "wiki_index", "wiki_search", "wiki_read_page", "read_document":
		return tools.browse(ctx, req)
	case "search_historical_issues", "read_historical_issue":
		return tools.historyTool(ctx, req, product, q)
	case "search_issues", "get_issue":
		return tools.issues(ctx, req, product)
	case "get_product", "get_version":
		// Module pins, repositories and owner identities stay on the server.
		var releases []map[string]any
		requested := tools.sourceRequested()
		v := q.Version
		if req.Params.Name == "get_version" {
			if v == "" || !catalog.ValidRole(q.Role) {
				return mcp.NewToolResultError("需要明确的发布版本"), nil
			}
			q.Version = ""
			if _, err := tools.site.Resolve(q); err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
		}
		for _, r := range product.Versions {
			if r.Status == "draft" || v != "" && r.Version != v {
				continue
			}
			release := map[string]any{"id": r.ID, "release_version": r.Version, "series": r.Series, "model": r.Model, "build": r.Build, "status": r.Status, "released_at": r.ReleasedAt, "changes": r.Changes, "evidence_ref": r.EvidenceRef}
			var modules []string
			observation, obsErr := tools.site.Resolve(catalog.Selection{ProductID: product.ID, Role: "current", ObjectRef: q.ObjectRef})
			for _, m := range r.Modules {
				proactive := obsErr == nil && observation.VersionStatus == "confirmed" && observation.ReleaseVersion == r.Version && tools.canVerifySource(product, catalog.Selection{ProductID: product.ID, Version: r.Version, Role: "current", ObjectRef: observation.ObjectRef}, m)
				refQuery := catalog.Selection{ProductID: product.ID, Version: r.Version, Role: "current", ObjectRef: q.ObjectRef}
				_, refObservation, reference := tools.referenceRelease(product, refQuery)
				refQuery.ObjectRef = refObservation.ObjectRef
				if (requested && tools.releaseReader(product, m, r.Version, q.ObjectRef)) || proactive || reference && tools.canVerifySource(product, refQuery, m) {
					modules = append(modules, m.ModuleID)
				}
			}
			if len(modules) > 0 {
				release["module_ids"], release["source_reader_configured"] = modules, true
			}
			releases = append(releases, release)
		}
		info := map[string]any{"id": product.ID, "name": product.Name, "description": product.Description, "aliases": product.Aliases, "models": product.Models, "signatures": product.Signatures, "releases": releases}
		if req.Params.Name == "get_product" {
			var refs []string
			for _, repo := range tools.sourceRepositories(product) {
				refs = append(refs, repo.Ref)
			}
			if len(refs) > 0 {
				info["repositories"] = refs
			}
		}
		if req.Params.Name == "get_product" && cfg.ComposeGuidance && cfg.Knowledge != nil {
			if o, err := tools.site.Resolve(q); err != nil {
				info["scope_hint"] = "无法确定查证范围。请从 observations 选取同一条记录的 object_ref 和 version_role，不要猜测版本。"
			} else if guide, skills, documents, references := tools.productGuide(o); guide != "" || len(skills) > 0 {
				info["product_guide"], info["product_skills"] = guide, skills
				if len(documents) > 0 {
					info["product_guide_documents"] = documents
				}
				if len(references) > 0 {
					info["product_guide_references"] = references
				}
			}
		}
		return toolJSON(info)
	case "verify_release_source":
		return tools.verifySource(ctx, req, product, q)
	case "query_source":
		return tools.querySource(ctx, req, product, q)
	case "query_repository":
		return tools.queryRepository(ctx, req, product)
	case "query_compatibility":
		related := selection(req, "related_")
		a, err := tools.site.Resolve(q)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		b, err := tools.site.Resolve(related)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		usage := req.GetString("usage", "")
		if _, ok := catalog.Find(cfg.Products, b.ProductID); !ok || a.ProductID == b.ProductID || !catalog.ValidUsage(usage) {
			return mcp.NewToolResultError("请指定启用的产品对和用途"), nil
		}
		check := catalog.Check(cfg.Products, catalog.Pair{ProductID: a.ProductID, Version: a.Version, VersionRole: a.Role, ObjectRef: a.ObjectRef,
			RelatedProductID: b.ProductID, RelatedVersion: b.Version, RelatedVersionRole: b.Role, RelatedObjectRef: b.ObjectRef, Usage: usage})
		// Both product identities and the usage must follow the case, not just
		// exist in the release catalog. A CA could refer to an external issuer.
		if a.Source == "" || b.Source == "" || !tools.confirmedUsage(usage) {
			check = catalog.Verification{Pair: check.Pair, Status: "needs_verification", Missing: []string{"product_or_usage"}}
		}
		f := fact{Verification: check, VerificationRef: uuid.NewString(), Outcome: "unresolved"}
		if check.Status == "verified" {
			f.Outcome = "verified"
		}
		tools.mu.Lock()
		tools.facts[f.VerificationRef] = f
		tools.mu.Unlock()
		return toolJSON(f)
	}
	return mcp.NewToolResultError("工具不可用"), nil
}

func (tools *turnTools) confirmedUsage(usage string) bool {
	if tools.previousUsage == usage && usage != "" {
		return true
	}
	text := strings.ToLower(tools.question + " " + strings.Join(tools.answers, " "))
	switch usage {
	case "client_certificate_login":
		return strings.Contains(text, "登录") || strings.Contains(text, "client_certificate_login")
	case "https":
		return strings.Contains(text, "https")
	default:
		return strings.Contains(text, strings.ToLower(usage))
	}
}

// Render the complete server-verified combination and its conditions. A
// model cannot replace an unresolved result or omit a required condition.
func (tools *turnTools) renderFact(item codex.AnswerItem) (string, error) {
	f, ok := tools.facts[item.VerificationRef]
	if !ok || f.Outcome != item.Outcome || f.Result != item.Result || !slices.Equal(f.Conditions, item.Conditions) {
		return "", ErrUnverified
	}
	endpoint := func(id, role, version string) string {
		if version == "" {
			version = "版本未知"
		}
		return fmt.Sprintf("%s %s %s", strings.ToUpper(id), map[string]string{"current": "现场", "previous": "升级前", "target": "目标"}[role], version)
	}
	usage := f.Usage
	if usage == "client_certificate_login" {
		usage = "客户端证书登录"
	}
	line := endpoint(f.ProductID, f.VersionRole, f.Version) + " → " + endpoint(f.RelatedProductID, f.RelatedVersionRole, f.RelatedVersion) + " · " + usage + "，"
	if f.Outcome != "verified" {
		if f.Status == "conflict" {
			return line + "验证记录冲突，尚无法确认兼容性。", nil
		}
		if slices.Contains(f.Missing, "product_or_usage") {
			return line + "请明确两端产品及证书用途。", nil
		}
		var missing []string
		if slices.Contains(f.Missing, "version") {
			missing = append(missing, strings.ToUpper(f.ProductID))
		}
		if slices.Contains(f.Missing, "related_version") {
			missing = append(missing, strings.ToUpper(f.RelatedProductID))
		}
		if len(missing) > 0 {
			return line + "尚无法确认，请补充 " + strings.Join(missing, "、") + " 的完整版本号（含补丁）。", nil
		}
		return line + "暂无覆盖该组合的有效验证报告。", nil
	}
	line += map[string]string{"supported": "已验证兼容", "conditional": "满足条件时兼容", "unsupported": "已验证不兼容"}[f.Result]
	if len(f.Conditions) > 0 {
		line += "。条件为" + strings.Join(f.Conditions, "、")
	}
	for _, e := range f.Evidence {
		line += "〔" + e.Ref + " · " + e.VerifiedAt + "〕"
	}
	return line, nil
}

type versionQuestion struct {
	slot catalog.Selection
	text string
}

func (f fact) followUp(text string) (versionQuestion, bool) {
	if len(f.Missing) != 1 || f.Status != "needs_verification" {
		return versionQuestion{}, false
	}
	var slot catalog.Selection
	switch f.Missing[0] {
	case "version":
		slot = catalog.Selection{ProductID: f.ProductID, Role: f.VersionRole, ObjectRef: f.ObjectRef}
	case "related_version":
		slot = catalog.Selection{ProductID: f.RelatedProductID, Role: f.RelatedVersionRole, ObjectRef: f.RelatedObjectRef}
	default:
		return versionQuestion{}, false
	}
	return versionQuestion{slot, text}, true
}
