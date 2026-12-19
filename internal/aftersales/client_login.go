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
	question = strings.NewReplacer(" ", "", "＋", "加", "+", "加").Replace(namedClient.ReplaceAllString(question, ""))
	q := loginOrder.FindStringSubmatch(question)
	if q == nil || q[1] != pair && q[1] != code {
		return ""
	}
	return "**新版 " + name + " 的" + code + "有两种用途，登录顺序取决于现场设置。**\n\n" + roles +
		"\n\n前者用" + pair + "直接登录。后者要先通过原有的身份验证，再输入" + code + "。如果原有方式是账号密码，就先输入账号密码。" +
		"\n\n具体起始版本和客户端界面配置项，" + limit
}

// clientLoginCheck discards the draft and uses only its one selected
// original. Never look up a more convenient grant in the rest of the turn.
func (tools *turnTools) clientLoginCheck(p modelInput, item codex.AnswerItem, reason string) string {
	if reason != "login_scope" || item.Kind != "guidance" || len(item.EvidenceIDs) != 1 || tools.skipRecovery(p) ||
		len(p.Images) != 0 || tools.probe != unspecified || tools.otherCall || len(tools.facts) != 0 || len(tools.sources) != 0 {
		return ""
	}
	client := singleClient(tools.clientContext())
	c := tools.evidence[item.EvidenceIDs[0]]
	if client == "" || !c.original || c.product != "nsag" || c.role != "current" || !c.item.Readable {
		return ""
	}
	scope := "all"
	if len(tools.site) == 0 {
		if len(p.Defaults) != 1 || p.Defaults[0] != "nsag" || c.object != "" {
			return ""
		}
	} else if tools.singleCurrentNSAG() && tools.site[0].ObjectRef == c.object {
		scope = cmp.Or(tools.site[0].Version, "all")
	} else {
		return ""
	}
	git := approvedNSAGDocument(c.product, &c.item) && c.item.ApplicableTo == scope
	page := c.item.SourceType == "client" && c.item.ReviewStatus == "client_guidance" && c.item.ApplicableTo == "client:"+client
	if !git && !page {
		return ""
	}

	item.Text = loginExplanation(client, cmp.Or(tools.message, tools.question), c.item.Excerpt)
	if item.Text == "" {
		return ""
	}
	body, status := tools.publishedGuidance(item)
	if body != "" {
		status = "accepted"
	}
	tools.citations("client_login", status, time.Time{}, item.EvidenceIDs)
	return body
}
