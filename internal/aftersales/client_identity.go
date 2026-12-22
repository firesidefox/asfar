package aftersales

import (
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/clientkb"
)

var (
	clientMatrixTitle = regexp.MustCompile(`发行[^\n]{0,32}矩阵$`)
	matrixExclusion   = regexp.MustCompile(`(?:不用|不要|别|无需|不必|仅|只)查|对照|对比|举例|仅供参考|已确定|已确认使用|(?:不是|并非|排除)\s*` + namedClient.String())
	matrixIdentity    = regexp.MustCompile(`(?:是(?:不是)?(?:固定)?(?:版本号|发行渠道|发布渠道)|(?:怎么|如何)(?:核对|确认|记录)产品身份)[吗么]?$`)
	matrixInference   = regexp.MustCompile(`(?:能否?|能不能|可以|可否|是否)(?:直接|就|唯一)?(?:确定|推断|反推|认定|判定|判断).{0,20}` + namedClient.String() + `\s*(?:客户端)?\s*[吗么]?$`)
	matrixFollowUp    = regexp.MustCompile(`(?:查(?:一下)?|核对)(?:客户端)?发行矩阵$|(?:核对|确认|提供|记录)(?:什么|哪些(?:信息|字段|材料)?)$|(?:实施)?记录(?:应该|应当)?(?:怎么|如何)写$`)
	matrixContext     = regexp.MustCompile(`(?i)(?:\bNSAG\b\s*[0-9.]*|(?:网关|服务端)(?:报错|错误|异常)|(?:[A-Z][A-Z0-9_-]{1,23}))$`)
	matrixAction      = regexp.MustCompile(`如何|怎么|能否|是否|请|需要|帮|查|修改|配置|升级|安装|重启|排障|排查|下载|支持|适配`)
	renameQuestion    = regexp.MustCompile(`(?i)^(?:NSAG\s*[0-9.]*[，,。\s]*)?(?:现场)?交付(?:单|包)(?:里|中)?(?:写的|写|标的|标注)?(?:是|为)?\s*(` + namedClient.String() + `)\s+[a-z0-9_-]{2,24}\s*[，,。]\s*(?:可以|能否|能不能|可否)(?:直接)?按(?:标准)?\s*(` + namedClient.String() + `)\s*(?:记录|登记|填写)(?:吗)?[？?。]?(?:请分别记录网关和客户端版本。?)?$`)
)

// A proposed replacement in a delivery record isn't a second installation.
// Only resolve the explicit, standalone question from the delivered product.
func deliveryIdentity(message string) (string, string) {
	names := renameQuestion.FindStringSubmatch(clientkb.CompactNames(strings.TrimSpace(message)))
	if names == nil || strings.EqualFold(names[1], names[2]) {
		return "", ""
	}
	return strings.ToLower(names[1]), strings.ToLower(names[2])
}

// A name in a question is a candidate, not evidence of the installed client.
// Only answer an isolated identity question. Leave independent requests and
// reports about confirmed clients to the normal investigation.
func matrixTopic(message string) string {
	if matrixExclusion.MatchString(message) || tbsgGateway.MatchString(message) {
		return ""
	}
	var topic string
	for _, part := range strings.FieldsFunc(message, func(r rune) bool { return strings.ContainsRune("，,。?？;；！!\n", r) }) {
		part = strings.TrimSpace(part)
		switch {
		case matrixIdentity.MatchString(part):
			if topic == "NSAG 服务端" {
				return ""
			}
			topic = "产品身份"
		case matrixInference.MatchString(part):
			if topic != "" || !strings.Contains(message, "网关") && !strings.Contains(message, "服务端") {
				return ""
			}
			topic = "NSAG 服务端"
		case matrixFollowUp.MatchString(part), clientTopic.MatchString(part):
		case !matrixContext.MatchString(part) || matrixAction.MatchString(part):
			return ""
		}
	}
	return topic
}

const identityPrompt = "请对照实际交付包，核对客户端完整产品名、运行平台、发行渠道和实际安装版本。请分别记录网关版本和客户端版本。"

var reportedClient = regexp.MustCompile(`^(?:(?:已)?(?:核对|查过|确认)(?:了)?(?:实际)?交付包[，,。\s]*)?(?:实际|确认)(?:用的|使用的|安装的|客户端)?(?:是|为)\s*` + namedClient.String() + `\s*(?:客户端)?\s*(?:[，,。；;！!\n]|$)`)

func (prev conversation) clientIdentityReply(text string) bool {
	body, _, _ := strings.Cut(prev.LastGuidance, "〔")
	return strings.HasSuffix(body, identityPrompt) && reportedClient.MatchString(text) && singleClient(clientsIn(text)) != ""
}

var (
	identitySection = regexp.MustCompile(`(?m)^## ([A-Za-z0-9_-]{2,24}) 与产品身份\n(在当前客户端语境中，)?“([^”，\n]+)”指向[ A-Za-z]+实现与产品资料，(不是(?:一个)?固定版本号或发布渠道)。(仅有 [A-Za-z0-9_-]+ 字样时结合上下文；[^。\n]{1,120}。)$`)
	serverSection   = regexp.MustCompile(`(?m)^## (NSAG 服务端不唯一对应 ([A-Za-z]+))\n([^\n]+)`)
	serverBoundary  = regexp.MustCompile(`(?:^|[，；。])(?:也)?(不能(?:仅)?从[^。；，\n]{0,42}(?:网关|服务端)[^。；，\n]{0,30}反推现场使用 ([A-Za-z]+)。)`)
)

// Require the definition and its qualification together in the same
// paragraph. A platform in a table row cannot establish a client identity.
func matrixExplanation(topic, message, client, page string) string {
	var conclusion string
	switch topic {
	case "产品身份":
		for _, m := range identitySection.FindAllStringSubmatch(page, -1) {
			if !strings.HasPrefix(m[3], m[1]+"/") || !strings.HasPrefix(m[5], "仅有 "+m[1]+" 字样") {
				continue
			}
			label := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(client) + `\b\s*(?:客户端)?(?:交付单|交付包)?(?:里|中)?(?:写的|写|标的|标注)?(?:是|为)?\s*` + regexp.QuoteMeta(m[1]) + `\b`)
			if !label.MatchString(clientkb.CompactNames(message)) {
				continue
			}
			identity := strings.ToLower("；" + client + " " + m[1] + " 保留 " + client + " 身份")
			condition := strings.ToLower(clientkb.CompactNames(m[5]))
			if delivered, proposed := deliveryIdentity(message); delivered != "" {
				_, boundary, found := strings.Cut(condition, identity)
				if delivered != client || !found || (boundary != "，不能自动变成标准 "+proposed+"。" && boundary != "，不能改写为 "+proposed+"。") {
					return ""
				}
			}
			if conclusion != "" || !strings.Contains(condition, identity) {
				return ""
			}
			conclusion = "**" + m[2] + m[1] + " " + m[4] + "。**\n\n" + m[5]
		}
	case "NSAG 服务端":
		rows := serverSection.FindAllStringSubmatch(page, 2)
		if len(rows) != 1 || !strings.EqualFold(rows[0][2], client) {
			return ""
		}
		boundary := serverBoundary.FindStringSubmatch(rows[0][3])
		if boundary != nil && strings.EqualFold(boundary[2], client) {
			conclusion = "**" + rows[0][1] + "。** " + boundary[1]
		}
	}
	if conclusion == "" {
		return ""
	}
	return conclusion + "\n\n" + identityPrompt
}
