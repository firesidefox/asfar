package aftersales

import (
	"cmp"
	"regexp"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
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
var loginOrder = regexp.MustCompile(`^(?:请问)?(?:新版)?(?:客户端)?(?:能不能|能否|能|可以|是否可以|支持)?(?:用|使用|通过)?([\p{Han}]{2,26}验证码)` +
	`(?:是主(?:要)?认证还是二次认证|直接登录[吗么]?(?:[？?，,。]?(?:还是)?(?:必须|需要|要)先(?:输入|输)?(?:账号密码|用户名密码|密码)吗?)?)[？?。]?$`)

func loginExplanation(client, question, excerpt string) string {
	source := inlineText(excerpt)
	m := loginModes.FindStringSubmatch(source)
	if m == nil || !strings.EqualFold(m[1], client) || len(authRole.FindAllString(source, 3)) != 2 {
		return ""
	}
	name, method, roles, code, pair, limit := m[1], m[2], m[3], m[4], m[5], m[6]
	if code != method+"验证码" || !strings.HasSuffix(pair, "加"+code) {
		return ""
	}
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
	question = strings.NewReplacer(" ", "", "＋", "加", "+", "加").Replace(namedClient.ReplaceAllString(question, ""))
	q := loginOrder.FindStringSubmatch(question)
	if q == nil || q[1] != pair && q[1] != code {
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
	return b.original && approvedNSAGDocument(b.product, &y) && b.object == a.object && b.role == a.role &&
		kb != "" && kb == nextKB && part != "" && nextPart != "" && part != nextPart &&
		x.SourceRevision != "" && y.SourceRevision != "" && x.DocumentID != "" && x.DocumentID == y.DocumentID &&
		x.Title == y.Title && x.ApplicableTo == y.ApplicableTo && x.MatchStart > 0 && y.MatchStart == x.MatchStart+1 &&
		x.Excerpt != "" && y.Excerpt != "" && singleClient(clientsIn(x.Title+" "+x.Excerpt+y.Excerpt)) == client
}

var priorLoginRelease = regexp.MustCompile(`^旧版(?:（如\s*[0-9.]+）)?是否支持及显示哪个入口，(需要单独核对对应发布包。)`)

// A Git search hit may include the end of the preceding part. A read of
// the same part excludes that overlap and has a different handle. Resolve
// only the exact, already opened suffix. Never upgrade the search grant.
func (tools *turnTools) loginOriginal(id string) (string, string) {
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
		original, failure := tools.loginOriginal(id)
		if failure != "" {
			return reject(failure)
		}
		ids[i] = original
		overlap = overlap || original != id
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
