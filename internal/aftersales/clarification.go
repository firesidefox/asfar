package aftersales

import (
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
)

var (
	// A clarification has no citations. Leave requests for existing observations
	// and progress ("是否已保存") alone, but never publish a procedure here.
	clarificationProgress = regexp.MustCompile(`(?:已经?|是否)(?:完成|点击)?(?:保存(?:并发布)?|发布)|^(?:点击)?(?:保存|发布|重启)(?:之)?后(?:有|是否|提示|出现|报错|的)`)
	clarificationMenu     = regexp.MustCompile(`[→➜⇒>＞]|(?:菜单|路径|入口)(?:在|是|位于|为|[：:])|点击|单击|双击|依次选择|前往|跳转到|` +
		`(?:进入|展开|打开|请到|请在|位于).{0,40}(?:[「“【]|页|配置|管理|菜单|查看|核对|查找|升级)|[」”】](?:里|中|下)?的?[「“【]`)
	clarificationCommand = regexp.MustCompile(`(?i)[=＝]|(?:执行|运行|输入|敲入)[ ：:]*[a-z]|/[a-z0-9_.-]+/|\x60[^\x60\n]*[ /][^\x60\n]*\x60|\x60\x60\x60|` +
		`\b(?:sudo|shutdown|reboot)\b|\b(?:docker|podman|kubectl|systemctl|cat|ping|ip|curl|wget|grep)\s+[a-z0-9/.-]|\b[a-z][\w.-]*\s+--?[a-z]`)
	clarificationChange = regexp.MustCompile(`改为|改成|设为|置为|调成|(?:^|[，,。；;：:\n]|请|先|再|然后|并|建议|尝试|(?:把|将).{1,24})\s*(?:重新)?` +
		`(?:启用|停用|开启|关闭|禁用|切换|修改|重启|删除|执行|运行|保存|发布|勾选|设置)`)
	// “用 X 登录” can name a client or an authentication method. Require
	// an account label for arbitrary names, or an explicit administrator role.
	loginGiven = regexp.MustCompile(`(?i)(?:用|以)\s*(?:sys|admin|root|[\p{Han}]{0,5}管理员\s*(?:账号|身份)?|[a-z][\w.-]*\s*(?:账号|账户|用户|身份|角色))\s*登录|` +
		`登录(?:身份|账号|账户|用户|角色)?(?:的)?(?:是|为|[:：])\s*(?:[a-z][\w.-]*|[\p{Han}]{0,5}管理员)`)
	loginQuestion   = regexp.MustCompile(`(?i)登录(?:的)?(?:身份|账号|账户|用户|角色|是\s*(?:谁|哪|[a-z]))|(?:用|以)(?:.{0,12}(?:账号|用户|管理员|身份|角色).{0,5}|\s*[a-z][\w.-]*\s*)登录`)
	explicitVersion = regexp.MustCompile(`(?i)(?:\bupgradeVersion\b|(?:当前|安装|现场)版本号?)\s*(?:是|为|[:：])?\s*v?\d+(?:\.\d+){3,}\b`)
	otherVersion    = regexp.MustCompile(`目标|升级前|计划|拟升级|另一|对端|补丁|客户端|包名|构建|升级包`)
)

// Use only the already selected case, never a failed turn, the model's
// previous reply or an inferred version from a display label. This is a
// duplicate-question check only. It cannot establish a catalog observation.
func (p *modelInput) knownCurrentVersion(question, observations string) bool {
	if len(p.Site) > 1 || deviceLabel.MatchString(question) || otherVersion.MatchString(question) {
		return false
	}
	for _, product := range p.Products {
		if len(p.Site) == 1 && product.ID == p.Site[0].ProductID {
			continue
		}
		if strings.Contains(strings.ToLower(question), strings.ToLower(product.ID)) || strings.Contains(question, product.Name) {
			return false
		}
	}
	if len(p.Site) == 1 {
		o := p.Site[0]
		if catalog.Role(o.Role) != "current" || o.VersionStatus == "conflict" {
			return false
		}
		if o.VersionStatus == "confirmed" && (o.VersionGranularity == "exact" || o.VersionGranularity == "version" && strings.Count(o.Version, ".") >= 3) {
			return true
		}
	}
	return explicitVersion.MatchString(observations)
}

func (p *modelInput) checkedClarification(item codex.AnswerItem, observations string) (codex.AnswerItem, string) {
	q := inlineText(item.Question)
	actions := clarificationProgress.ReplaceAllString(q, " ")
	// “配置为准” asks about the configuration source. Its “置为”
	// substring is not a change instruction. Check the rest as usual.
	if basisQuestion.MatchString(q) && deploymentMode(observations) == "热备" {
		actions = basisQuestion.ReplaceAllString(actions, "哪台设备的配置？")
	}
	stageQuestion := managementAccess.MatchString(observations) && strings.Contains(strings.ToLower(q), "ukey") && keyOperation.MatchString(q)
	if stageQuestion {
		actions = keyTiming.ReplaceAllString(actions, " ")
	}
	version := item.Field == "version" || item.Field == "product_version"
	known := (version || strings.Contains(q, "版本")) && p.knownCurrentVersion(q, observations)
	reason := ""
	switch {
	case clarificationMenu.MatchString(actions) || clarificationChange.MatchString(actions) ||
		clarificationCommand.MatchString(item.Question) || clarificationCommand.MatchString(q):
		reason = "instruction"
	case !requestImage.MatchString(q) && (known || stageQuestion && reportedKeyStage(observations) || !deviceLabel.MatchString(q) && loginQuestion.MatchString(q) && loginGiven.MatchString(observations)):
		reason = "already_given"
	default:
		return item, ""
	}

	// Replace the whole draft, including choices. Do not turn a standalone
	// display label into a pending version slot for the next unrelated case.
	safe := codex.AnswerItem{Kind: "clarify", Field: "affected_object", Question: "请补充当前现象的原始提示或脱敏截图。"}
	if stageQuestion && p.accessRequest(observations) == accessVersionCheck {
		safe.Field, safe.Question = "version", accessVersionCheck
	} else if p.Previous == nil && displayReply.MatchString(strings.TrimSpace(p.Message)) {
		safe.Question = "请说明想确认的功能或当前遇到的具体问题。"
	} else if version && !known {
		safe.Field, safe.Question = "version", "请补充设备当前安装的完整版本号。"
	}
	return safe, reason
}
