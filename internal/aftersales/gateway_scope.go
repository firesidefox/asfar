package aftersales

import (
	"regexp"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
)

// The NSAG version-verification guide separates 5/6/W gateways from
// NSAG 7. Match the stated subject only. A bare release, IP address,
// client version or another gateway's upstream is not a product identity.
const (
	legacySeries = "(?:[56w]系列?|v?[56]\\.(?:x|[0-9]+)(?:\\.[0-9]+)?(?:sp[0-9]+)?)"
	gatewayNoun  = "(?:安全认证)?网关"
)

var (
	compactGatewayVersion   = regexp.MustCompile(`^([56])([0-9])([0-9])(?:版(?:本)?)?` + gatewayNoun)
	compactVersionConfirmed = regexp.MustCompile(`^(?:是的?[,，、\s]*)?(?:是)?(?:网关)?版本(?:号)?[。！!\s]*$`)
	// The shared interface table describes multiple HA modes. Only catch
	// positive assignments, not a warning or an explicit mode comparison.
	standbyLVS = regexp.MustCompile(`(?i)(?:业务(?:网)?口|业务网卡|热备(?:模式)?)(?:需要|应当|应|要|还需|负责)?\s*(?:承载|承担|启用|配置|建立|开启|运行)[^不无未非。；，,;\n]{0,34}\bLVS\b`)
	// Distinguish identical versions from the complementary roles of a standby pair.
	identicalRoles    = regexp.MustCompile(`(?:^|[，,。；;、\n])\s*(?:(?:请|先)?(?:核对|确认|确保|要求|保持))?(?:两台(?:设备)?|两端|主备|集群模式[和与及])角色(?:必须|应当|应|需|保持)?一致`)
	gatewayStart      = regexp.MustCompile("^(?:请问|咨询一下|刚才说错了|更正一下|新问题)?[，,：:]?(?:实际是|现场是|我用的是)?")
	gatewayCorrection = regexp.MustCompile("^(?:刚才说错了|更正一下|实际是|现场是|我用的是)")
	gatewaySubject    = regexp.MustCompile("^(?:(" + legacySeries + ")(?:版本)?的?" + gatewayNoun +
		"|" + gatewayNoun + "(?:当前)?(?:版本号?)?[是为：:]?(" + legacySeries + ")" +
		"|(ssl-?[56w]|sag-w)(?:\\.[0-9]+){0,2}(?:sp[0-9]+)?(?:网关)?)")
	otherEndpoint = regexp.MustCompile("客户端|sslclient|sslproxy|oneconnect|(?:作为|用作|是|做)后端|被代理|7\\.0\\.|升级到|迁移到")
	tbsgGateway   = regexp.MustCompile(`(?i)\bTBSG(?:\s*网关|-A\b(?:\s*网关)?)`)
	tbsgMixed     = regexp.MustCompile(`nsag|aisg|ssl-?[56wv]|sag-[wv]|网关|经由|经过|通过.{0,12}(?:路由器|服务器|防火墙|代理|第三方|vpn|设备)|作为|用作|充当|对比|比较|^(?:和|与|及|、)`)
)

// A compact release such as three digits before "网关" may also be an
// asset number. Ask once before assigning an old product family.
func compactGatewayRelease(text string) (string, string) {
	m := compactGatewayVersion.FindStringSubmatch(strings.Join(strings.Fields(text), ""))
	if m == nil {
		return "", ""
	}
	return m[1] + m[2] + m[3], strings.Join(m[1:], ".")
}

var haModes = map[string]string{"热备": "HOTSPARE", "自负载": "ADAPTIVELOAD", "外部负载": "EXTERNALLOAD"}

// The console labels the heartbeat NIC separately from the business NIC.
var clusterAsHeartbeat = regexp.MustCompile(`(?i)(?:^|[，,。；;、\n])\s*(?:心跳线或)?集群浮动\s*IP\s*(?:地址)?(?:用于|属于|对应|是)心跳`)
var buildCaveat = regexp.MustCompile(`相邻版本反例|正式交付(?:状)?态未知`)
var uiPrediction = regexp.MustCompile(`(?:会(?:自动|直接)?|自动|必然|一定)(?:弹出|提示|拦截|校验|阻止保存|报错)`)
var qualifiedPrediction = regexp.MustCompile(`不(?:会|一定|能|保证)|无法|是否|可能|部分(?:版本|构建|补丁)|某些(?:版本|构建|补丁)`)

// A source branch can implement validation that a shipped release lacks.
// In a setup plan report the check to perform, not a guaranteed UI result.
func predictsBuildBehavior(text string) bool {
	for _, clause := range strings.FieldsFunc(text, func(r rune) bool {
		return strings.ContainsRune("，,。！？；;\n", r)
	}) {
		if uiPrediction.MatchString(clause) && !qualifiedPrediction.MatchString(clause) {
			return true
		}
	}
	return false
}

var ambiguousDeployment = regexp.MustCompile(`已建|故障|不漂移|(?:不|无需|取消)(?:再|打算|是|做|用|建|组|选|采用|部署|配置|需要){0,3}(?:双机)?(?:热备|自负载|外部负载)`)

// Use only the user's stated mode. Generic interface tables can cover
// several incompatible topologies on the same page.
func deploymentMode(question string) string {
	if !wiringPlan.MatchString(question) || ambiguousDeployment.MatchString(question) {
		return ""
	}
	var mode string
	for name := range haModes {
		if strings.Contains(question, name) {
			if mode != "" {
				return ""
			}
			mode = name
		}
	}
	return mode
}

var gatewayBaseVersion = regexp.MustCompile(`(?i)^(?:现场|本机|当前|这台)?\s*(?:(NSAG)(?:\s*网关)?|网关)\s*基础版本号?\s*` +
	`[是为:：=]\s*v?(7\.0\.\d+\.\d+)\s*(?:$|[，,。；;\n])`)
var gatewayReleaseFirst = regexp.MustCompile(`(?i)^(?:现场|本机|当前|这台)?\s*v?(7\.0\.\d+\.\d+)\s*(?:版本|版)\s*(?:的)?网关`)
var gatewayReleaseAfter = regexp.MustCompile(`(?i)^(?:现场|本机|当前|这台)?\s*(?:安全认证)?网关\s*(?:版本号?|版)?\s*v?(7\.0\.\d+\.\d+)`)
var gatewayBaseConflict = regexp.MustCompile(`(?i)型号|厂商|AISG|SSL-[56W]|SAG-W|不确定|未确认|假设|假如|举例|升级前|旧版本|集群|[0-9]+\s*台`)

// A bare "网关" relies on a dedicated NSAG group. A named device must
// agree with the ordinary product match. Both require one standard release.
func (p *modelInput) observeGatewayBase(m ingress.Message, products []catalog.Product) {
	text := strings.TrimSpace(m.Text)
	match := gatewayBaseVersion.FindStringSubmatch(text)
	versionFirst := gatewayReleaseFirst.FindStringSubmatch(text)
	if versionFirst == nil {
		versionFirst = gatewayReleaseAfter.FindStringSubmatch(text)
		if versionFirst != nil {
			tail := text[len(versionFirst[0]):]
			if tail != "" && strings.ContainsRune(".-+0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", rune(tail[0])) {
				versionFirst = nil
			}
		}
	}
	if match == nil && versionFirst != nil {
		match = []string{versionFirst[0], "", versionFirst[1]}
	}
	if match == nil || len(m.Images)+len(m.QuotedImages) > 0 {
		return
	}
	tail := text[len(match[0]):]
	if ambiguousMenu.MatchString(tail) || deviceLabel.MatchString(tail) ||
		newTopic.MatchString(tail) || gatewayBaseConflict.MatchString(tail) {
		return
	}
	if match[1] == "" {
		if len(p.Site) != 0 || (len(p.Products) != 1 && versionFirst == nil) || len(p.Defaults) != 1 || p.Defaults[0] != "nsag" {
			return
		}
	} else if len(p.Site) != 1 || p.Site[0].ProductID != "nsag" || p.Site[0].Version != "" || p.Site[0].ObjectRef != "nsag-1" {
		return
	}
	product, ok := catalog.Find(products, "nsag")
	if !ok {
		return
	}
	o := catalog.Observation{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Version: match[2], Source: p.MessageRef, At: m.CreatedAt}
	if v, ok := o.Release(product); ok && v.Model == "" && v.Branch == "" {
		p.Site = catalog.Observations{o}
	}
}

// TBSG-A names a SAPG gateway. It is neither the TBSG client nor an
// alias for a standalone TBSG product. Both gateways can share GA support.
func (p *modelInput) tbsgProduct(subject string) string {
	labels := []string{"TBSG 网关", "TBSG网关"}
	if strings.HasPrefix(strings.ToLower(subject), "tbsg-a") {
		labels = []string{"TBSG-A", "SAPG"}
	}
	for _, label := range append(labels, "SSL-GA", "GA 网关", "GA网关") {
		if id := p.exactProduct(label); id != "" {
			return id
		}
	}
	return ""
}

func (p *modelInput) gatewayReferral(m ingress.Message, prior conversation) string {
	text := strings.TrimSpace(p.Message)
	if prior.ScopeNotice != "" && len(m.Images) == 0 && (stepQuestion.MatchString(text) || requestsHandoff(m) || quotedTransfer.MatchString(text) ||
		text == "重复刚才的步骤" || text == "重复一下" || text == "再发一次") {
		return prior.ScopeNotice
	}
	nsag := len(p.Products) == 1 && p.Products[0].ID == "nsag" || slices.Contains(p.Defaults, "nsag")
	if !nsag {
		return ""
	}
	text = gatewayStart.ReplaceAllString(strings.ToLower(strings.Join(strings.Fields(text), "")), "")
	// TBSG also names a client. Only an explicit gateway subject can
	// override the NSAG group default, never a transit or upstream device.
	if subject := tbsgGateway.FindString(text); subject != "" && strings.HasPrefix(text, subject) {
		tail := text[len(subject):]
		if otherEndpoint.MatchString(tail) || tbsgMixed.MatchString(tail) || certificateIssuer.MatchString(p.Message) || len(clientsIn(p.Message)) != 0 {
			return ""
		}
		if id := p.tbsgProduct(subject); id != "" {
			if len(p.Site) == 0 || len(p.Site) == 1 && p.Site[0].ProductID == id {
				p.Defaults = []string{id}
			}
			return ""
		}
		if len(p.Site) != 0 {
			return ""
		}
		name := "TBSG"
		if strings.HasPrefix(subject, "tbsg-a") {
			name = "TBSG-A"
		}
		return "您咨询的是 " + name + " 网关。当前接入的 NSAG 7 系资料不适用于这台设备，请通过 GA 网关支持渠道核对操作步骤。"
	}
	if len(p.Site) != 0 {
		return ""
	}
	match := gatewaySubject.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	tail := text[len(match[0]):]
	if otherEndpoint.MatchString(tail) || len(tail) > 0 && strings.ContainsRune("0123456789._-abcdefghijklmnopqrstuvwxyz", rune(tail[0])) {
		return ""
	}
	id, name := "ssl-6", "6 系（W 系）网关"
	series := strings.TrimPrefix(match[1]+match[2], "v")
	if strings.HasPrefix(series, "5") || strings.HasSuffix(match[3], "5") {
		id, name = "ssl-5", "5 系网关"
	}
	// A configured product can answer under its own publication. Never
	// substitute the NSAG group's default when choosing the product guide.
	if configured := p.exactProduct(id); configured != "" {
		p.Defaults = []string{configured}
		return ""
	}
	return "您咨询的是 " + name + "（" + strings.ToUpper(id) + "）。当前接入的 NSAG 7 系资料不适用于这台设备，请通过 " + strings.ToUpper(id) + " 支持渠道核对操作步骤。"
}
