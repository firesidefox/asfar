package aftersales

import (
	"cmp"
	"regexp"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

// A direct-login example and both roles must form one complete sentence
// immediately after the affirmative statement for the named client. A
// conditional, truncated or negative statement must not supply the example.
var loginModes = regexp.MustCompile(`(?m)^(?:据 \d{4}-\d{2}-\d{2} 产品侧确认，)?([A-Za-z]+) 新版支持([\p{Han}]{2,8})认证。` +
	`(([\p{Han}]{2,12}验证码)可(?:以)?作为主要认证（([\p{Han}]{2,12}加[\p{Han}]{2,12}验证码)登录），也可(?:以)?作为二次认证。)` +
	`(?:新版同时支持[\p{Han}、]+认证。)?\n+(?:当前知识库尚未接入 [A-Za-z]+ 客户端源码。)?` +
	`开始支持的具体版本号和客户端界面配置项，(以目标平台实际发布包(?:或客户端研发确认)?为准。)`)

// Only a question about the order of these inputs, not a particular
// release, platform, failed login or a configuration procedure.
var loginOrder = regexp.MustCompile(`^(?:请问)?(?:新版)?(?:客户端)?(?:能不能|能否|能|可以|是否可以|支持)?(?:` +
	`(?:用|使用|通过)?([\p{Han}]{2,26}验证码)(?:是主(?:要)?认证还是二次认证|(?:能否|能|可以|是否可以)?直接登录)|` +
	`(?:直接|只)(?:用|使用|通过)([\p{Han}]{2,12}[加和][\p{Han}]{2,12}验证码)登录)` +
	`[吗么]?(?:[？?，,。]?(?:还是)?(?:必须|需要|要)先(?:输入|输)?(?:账号密码|用户名密码|密码)吗?)?[？?。]?$`)

func loginInput(question string) string {
	if !strings.Contains(question, "验证码") {
		return ""
	}
	question = strings.NewReplacer(" ", "", "＋", "加", "+", "加").Replace(namedClient.ReplaceAllString(question, ""))
	if q := loginOrder.FindStringSubmatch(question); q != nil {
		return cmp.Or(q[1], q[2])
	}
	return ""
}

func loginModeMatches(m []string, client, input string) bool {
	if m == nil || !strings.EqualFold(m[1], client) {
		return false
	}
	method, code, pair := m[2], m[4], m[5]
	name, ok := strings.CutSuffix(pair, "加"+code)
	return ok && code == method+"验证码" && (input == pair || input == code || input == name+"和"+code)
}

// A draft can quote both roles correctly but reverse their meaning in
// another sentence, or omit both entirely. Require a checked explanation
// only for a matching dual-use procedure in the selected material. Other
// clients and procedures keep their ordinary guidance checks.
func (tools *turnTools) draftGuidance(item codex.AnswerItem) (string, string) {
	body, reason := tools.publishedGuidance(item)
	input := loginInput(cmp.Or(tools.message, tools.question))
	if body == "" || input == "" {
		return body, reason
	}
	client := singleClient(tools.clientContext())
	for _, id := range item.EvidenceIDs {
		source := inlineText(tools.evidence[id].item.Excerpt)
		if loginModeMatches(loginModes.FindStringSubmatch(source), client, input) {
			return "", "login_scope"
		}
	}
	return body, reason
}

func loginExplanation(client, question, excerpt string) string {
	source := inlineText(excerpt)
	m := loginModes.FindStringSubmatch(source)
	if !loginModeMatches(m, client, loginInput(question)) || len(authRole.FindAllString(source, 3)) != 2 {
		return ""
	}
	name, roles, code, pair, limit := m[1], m[3], m[4], m[5], m[6]
	// Preserve an adjoining release caveat without copying a version example.
	// Any additional capability claim makes the selected scope ambiguous.
	before, tail, _ := strings.Cut(source, m[0])
	if prior := priorLoginRelease.FindStringSubmatch(tail); prior != nil {
		limit += "旧版" + prior[1]
		tail = tail[len(prior[0]):]
	}
	if reviewedClaim("", before+"\n"+tail) {
		return ""
	}
	return "**新版 " + name + " 的" + code + "有两种用途，登录顺序取决于现场设置。**\n\n" + roles +
		"\n\n前者用" + pair + "直接登录。后者要先通过原有的身份验证，再输入" + code + "。如果原有方式是账号密码，就先输入账号密码。" +
		"\n\n具体起始版本和客户端界面配置项，" + limit
}

// The revision hashes belong to individual chunks. Check adjacency using
// the binding, document and Git part number of two distinct original reads.
func adjacentLoginOriginal(a, b citation, client string) bool {
	x, y := a.item, b.item
	kb, part, _ := strings.Cut(x.SourceRef, "/")
	nextKB, nextPart, _ := strings.Cut(y.SourceRef, "/")
	if u, v := x.OriginalSpan, y.OriginalSpan; u != nil || v != nil {
		if u == nil || v == nil || u.Source == "" || u.Source != v.Source || u.Text != v.Text ||
			u.Part != x.MatchStart || v.Part != y.MatchStart || u.End != v.Start ||
			u.Start < 0 || u.Start >= u.End || v.Start >= v.End || v.End > len(v.Text) ||
			u.Text[u.Start:u.End] != x.Excerpt || v.Text[v.Start:v.End] != y.Excerpt {
			return false
		}
	}
	return b.original && approvedNSAGDocument(b.product, &y) && b.object == a.object && b.role == a.role &&
		kb != "" && kb == nextKB && part != "" && nextPart != "" && part != nextPart &&
		x.SourceRevision != "" && y.SourceRevision != "" && x.DocumentID != "" && x.DocumentID == y.DocumentID &&
		x.Title == y.Title && x.ApplicableTo == y.ApplicableTo && x.MatchStart > 0 && y.MatchStart == x.MatchStart+1 &&
		x.Excerpt != "" && y.Excerpt != "" && singleClient(clientsIn(x.Title+" "+x.Excerpt+y.Excerpt)) == client
}

var priorLoginRelease = regexp.MustCompile(`^旧版(?:（如\s*[0-9.]+）)?是否支持及显示哪个入口，(需要单独核对对应发布包。)`)

// Discard the draft. The final text and its citations must use the same
// original handles, even when the model selected an overlapping hit.
func (tools *turnTools) clientLoginCheck(p modelInput, item codex.AnswerItem, reason string) string {
	if (reason != "login_scope" && reason != "unverified_claim") || item.Kind != "guidance" {
		return ""
	}
	client := singleClient(tools.clientContext())
	if client == "" {
		return ""
	}
	reject := func(outcome string) string {
		tools.activity("client_login_scope", outcome)
		return ""
	}
	if len(item.EvidenceIDs) < 1 || len(item.EvidenceIDs) > 2 {
		return reject("selection_size")
	}
	if tools.skipRecovery(p) || len(p.Images) != 0 || tools.probe != unspecified || tools.otherCall || len(tools.facts) != 0 || len(tools.sources) != 0 {
		return reject("mixed_context")
	}
	ids := make([]string, len(item.EvidenceIDs))
	overlap := false
	for i, id := range item.EvidenceIDs {
		original, failure := tools.openedOriginal(id)
		if failure != "" {
			return reject(failure)
		}
		ids[i] = original
		overlap = overlap || original != id
	}
	// The copy is local. Never reorder the model's original selection or
	// infer adjacency from the order of opaque handles.
	if len(ids) == 2 {
		x, y := tools.evidence[ids[0]].item, tools.evidence[ids[1]].item
		if x.OriginalSpan != nil && y.OriginalSpan != nil && y.MatchStart < x.MatchStart {
			ids[0], ids[1] = ids[1], ids[0]
		}
	}
	item.EvidenceIDs = ids
	c := tools.evidence[item.EvidenceIDs[0]]
	if c.product != "nsag" || c.role != "current" || !c.item.Readable {
		return reject("product_scope")
	}
	scope := "all"
	if len(tools.site) == 0 {
		if len(p.Defaults) != 1 || p.Defaults[0] != "nsag" || c.object != "" {
			return reject("product_scope")
		}
	} else if tools.singleCurrentNSAG() && tools.site[0].ObjectRef == c.object {
		scope = cmp.Or(tools.site[0].Version, "all")
	} else {
		return reject("product_scope")
	}
	git := approvedNSAGDocument(c.product, &c.item) && c.item.ApplicableTo == scope
	page := c.item.SourceType == "client" && c.item.ReviewStatus == "client_guidance" && c.item.ApplicableTo == "client:"+client
	if !git && !page {
		return reject("publication_scope")
	}

	source := c.item.Excerpt
	if len(item.EvidenceIDs) == 2 {
		next := tools.evidence[item.EvidenceIDs[1]]
		if !git || !adjacentLoginOriginal(c, next, client) {
			return reject("nonadjacent")
		}
		source += next.item.Excerpt
	}
	item.Text = loginExplanation(client, cmp.Or(tools.message, tools.question), source)
	if item.Text == "" {
		return reject("login_terms")
	}
	body, status := tools.publishedGuidance(item)
	if body != "" {
		status = "accepted"
		if overlap {
			tools.activity("client_login_source", "opened_overlap")
		}
	}
	tools.citations("client_login", status, time.Time{}, item.EvidenceIDs)
	return body
}
