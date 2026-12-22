package aftersales

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

// A label in a warning, a setting or a caption is not a visible tab.
// Compare only a delimited row on each service monitor. Never echo free
// text from either image or use display values as installed versions.
var (
	monitorHeading  = regexp.MustCompile(`(?i)^NSAG\b[^\n]{0,48}服务监控\s*[（(](主机|备机)(?:节点 *)?[A-Za-z0-9_-]{0,12}[）)]\s*$`)
	monitorTab      = regexp.MustCompile(`^(?:移动接入VPN|接入VPN|(?:认证|代理|策略|日志|IPSec)服务)$`)
	monitorBrackets = strings.NewReplacer("【", "[", "［", "[", "】", "]", "］", "]", " ", "")
)

func monitorRow(text string) (string, []string) {
	heading, body, _ := strings.Cut(strings.TrimSpace(text), "\n")
	match := monitorHeading.FindStringSubmatch(heading)
	// Vision can misread 签 as 笠. Accept that variant only as the
	// complete heading, with a separate, validated row of bracketed tabs.
	if match == nil || !strings.Contains(body, "服务监控页签列表") &&
		!strings.Contains("\n"+body+"\n", "\n服务监控页笠列表\n") {
		return "", nil
	}
	var tabs []string
	for line := range strings.SplitSeq(body, "\n") {
		row := monitorBrackets.Replace(strings.TrimSpace(line))
		if !strings.HasPrefix(row, "[") {
			continue
		}
		if len(tabs) != 0 {
			return "", nil
		}
		for strings.HasPrefix(row, "[") {
			name, rest, ok := strings.Cut(row[1:], "]")
			if !ok || !monitorTab.MatchString(name) || slices.Contains(tabs, name) {
				return "", nil
			}
			tabs = append(tabs, name)
			row = rest
		}
		if strings.Contains(row, "[") || len(tabs) < 2 {
			return "", nil
		}
	}
	return match[1], tabs
}

type monitorDifference struct {
	roles     [2]string
	tab       string
	visible   int
	candidate bool
}

// Keep only a complete, single-difference pair. Bind by the upload number,
// never by model output order. No role may imply a selected device.
func (c *conversation) acceptMonitorRows(rows []codex.MonitorRow) bool {
	if len(c.Pictures) != 2 || len(rows) != 2 {
		return false
	}
	checked := slices.Clone(c.Pictures)
	for _, row := range rows {
		if row.ImageNo < 1 || row.ImageNo > 2 || (row.Role != "主机" && row.Role != "备机") ||
			len(row.Tabs) < 2 || len(row.Tabs) > 7 {
			return false
		}
		pic := &checked[row.ImageNo-1]
		if pic.Number != row.ImageNo || pic.Monitor != nil || len(pic.Data) == 0 || pic.OCR != "" || pic.Text != "" {
			return false
		}
		for i, tab := range row.Tabs {
			if !monitorTab.MatchString(tab) || slices.Contains(row.Tabs[:i], tab) {
				return false
			}
		}
		pic.Monitor = &row
	}
	if d := compareMonitorRows(checked); d.tab == "" {
		return false
	}
	c.Pictures = checked
	return true
}

func compareMonitorRows(pics []picture) monitorDifference {
	if len(pics) != 2 {
		return monitorDifference{}
	}
	var rows [2][]string
	var d monitorDifference
	for i, pic := range pics {
		if row := pic.Monitor; row != nil {
			if row.ImageNo != pic.Number || pics[1-i].Monitor == nil || pic.OCR != "" {
				return monitorDifference{}
			}
			d.roles[i], rows[i], d.candidate = row.Role, row.Tabs, true
		} else {
			d.roles[i], rows[i] = monitorRow(pic.OCR)
		}
		if len(rows[i]) == 0 {
			return monitorDifference{}
		}
	}
	if d.roles[0] == d.roles[1] {
		return monitorDifference{}
	}
	for i, row := range rows {
		for _, label := range row {
			if slices.Contains(rows[1-i], label) {
				continue
			}
			if d.tab != "" {
				return monitorDifference{}
			}
			d.tab, d.visible = label, i
		}
	}
	return d
}

func (d monitorDifference) device(index int) string {
	label := []string{"第一张", "第二张"}[index]
	if d.tab == "" {
		return label + "对应的设备"
	}
	return label + "（" + d.roles[index] + "）"
}

func (d monitorDifference) observation(index int) string {
	state := "未读到"
	if d.visible == index {
		state = "可见"
	}
	return state + "「" + d.tab + "」"
}

// A pair of uploads is comparable only within this specific delivered
// request. On selection re-bind all three references to the saved image.
// Do not send the other device's image back to the model.
func (p *modelInput) monitorPair(prior conversation, pics []picture, now int64) (monitorDifference, int, bool) {
	if p.Previous == nil || prior.Question == nil || p.Previous.Original != prior.Original ||
		!strings.Contains(prior.Original, "服务监控") || !strings.Contains(prior.Original, "页签") ||
		!oneOfPair.MatchString(prior.Original) || !pairedProbe.MatchString(prior.Original) || packageRelease.MatchString(prior.Original) ||
		!strings.Contains(strings.ToUpper(prior.Original), "NSAG") || !p.onlyProduct("nsag", prior.Original) ||
		len(p.Missing)+len(p.Matters) != 0 || len(p.Site) > 1 || len(p.Site) == 1 && (p.Site[0].ProductID != "nsag" || p.Site[0].Version != "") {
		return monitorDifference{}, 0, false
	}
	selected := -1
	if s := p.Previous.Selected; s != nil {
		pics = prior.Pictures
		selected = s.ImageNo - 1
		if prior.Question.Field != "affected_object" || len(p.Images) != 1 || len(pics) != 2 || selected < 0 || selected > 1 ||
			p.Images[0] != pics[selected].imageRef || s.MessageRef != p.Images[0].MessageRef || s.ObjectRef != p.Images[0].ObjectRef {
			return monitorDifference{}, 0, false
		}
	} else if prior.Question.Field != "screenshot" || len(pics) != 2 || pics[0].MessageRef != p.MessageRef ||
		!linkedImage.MatchString(strings.TrimSpace(p.Message)) {
		return monitorDifference{}, 0, false
	}
	if pics[0].MessageRef == "" || pics[0].MessageRef != pics[1].MessageRef || pics[0].ObjectRef == pics[1].ObjectRef {
		return monitorDifference{}, 0, false
	}
	for i, pic := range pics {
		if pic.Expires <= now || pic.Number != i+1 || pic.ObjectRef == "" || otherDiagnosticGateway.MatchString(pic.OCR+"\n"+pic.Text) {
			return monitorDifference{}, 0, false
		}
	}
	d := compareMonitorRows(pics)
	if selected >= 0 {
		text := strings.TrimSpace(p.Message)
		numbered := imageSelection.MatchString(text) && strings.ContainsAny(text, "图张")
		if !numbered && (d.candidate || d.tab == "" || text != d.roles[selected]) {
			return monitorDifference{}, 0, false
		}
	}
	return d, selected, true
}

// A product supplied by the operator at the start of the case may be
// common to both nodes. A picture label is never a product grant.
func (c conversation) monitorProduct() (catalog.Observation, bool) {
	if len(c.Site) != 1 || c.CaseID == "" {
		return catalog.Observation{}, false
	}
	o := c.Site[0]
	return o, o.Source == c.CaseID && o.ProductID == "nsag" && o.Role == "current" && o.Version == "" && o.Node == ""
}

var compoundCapture = regexp.MustCompile(`(?:如何|怎么|怎样|能否|是否|能不能|为什么|什么原因|请(?:帮忙)?(?:查|分析|提供|给出|配置))`)

// Narrow the model's task only after the host has checked that the upload
// or question can belong to this case. Keep compound incidents on the full
// product workflow, including tool access for source and ticket requests.
func (tools *turnTools) screenTask(m ingress.Message, p *modelInput, prior, next conversation) string {
	if m.Quoted || len(m.QuotedImages)+len(p.ProductQuestions)+len(p.History) != 0 ||
		requestsHandoff(m) || ticketMention.MatchString(m.Text) || p.HandoffHint != "" ||
		p.PreviousUsage != "" || tools.skipRecovery(*p) {
		return ""
	}
	now := tools.service.now()
	if p.Previous != nil {
		if next.CaseID != prior.CaseID || next.Revision != prior.Revision || next.Snapshot != prior.Snapshot ||
			len(next.Facts) >= 8 || extendedScreen.MatchString(prior.Original) {
			return ""
		}
		d, i, ok := p.monitorPair(prior, next.Pictures, now)
		if !ok {
			return ""
		}
		if i < 0 {
			return "compare_monitor"
		}
		if p.Previous.Question != nil && (d.tab != "" || len(next.Pictures) == 1 && len(next.Pictures[0].Data) > 0) {
			// The previous question describes both images. Carry forward only
			// the selected candidate, and ask the model to re-read that image.
			q := *p.Previous.Question
			q.Question, q.Options = "请核对"+d.device(i)+"的服务监控页签列表。", nil
			if d.tab != "" {
				q.Question = d.device(i) + "的服务监控页签列表中" + d.observation(i) + "，请核对。"
			}
			p.Previous.Question = &q
			return "verify_monitor"
		}
		return ""
	}
	if len(p.Manual) != 0 || p.DiagnosticFocus != "" || extendedScreen.MatchString(m.Text) ||
		next.screenQuestion(m, p, tools.turn.Seq, now) == nil {
		return ""
	}
	// Only a group with a single NSAG default has this intake policy. The
	// default selects the question, never the owner of an uploaded image.
	if len(p.Images) == 1 && len(p.Site) == 0 && strings.TrimSpace(m.Text) == "" && tools.service.cfg.ImageOCR == nil &&
		len(p.Defaults) == 1 && p.Defaults[0] == "nsag" {
		return "identify_image"
	}
	if len(p.Images) != 0 || !tools.singleCurrentNSAG() || !p.onlyProduct("nsag", m.Text) || compoundCapture.MatchString(m.Text) {
		return ""
	}
	if strings.Contains(m.Text, "服务监控") && strings.Contains(m.Text, "页签") && pairedProbe.MatchString(m.Text) {
		return "request_pair"
	}
	if proxyPanelQuestion(m.Text) && askCapture.MatchString(m.Text) {
		return "request_network"
	}
	return ""
}

func (c *conversation) refinePairQuestion(m ingress.Message, p *modelInput, prior conversation, item *codex.AnswerItem, now int64) {
	if m.Quoted || len(m.QuotedImages) > 0 || requestsHandoff(m) || ticketMention.MatchString(m.Text) ||
		c.CaseID != prior.CaseID || c.Revision != prior.Revision || c.Snapshot != prior.Snapshot || len(c.Facts) >= 8 ||
		c.PendingImageVersion != "" || item == nil || item.Kind != "clarify" {
		return
	}
	d, i, ok := p.monitorPair(prior, c.Pictures, now)
	if !ok {
		return
	}
	// With raw uploads a failed comparison supplies no device facts. Keep
	// only the product explicitly named for the pair, then bind it by the
	// user's image number. Do not relax the checks on OCR or image labels.
	named, haveProduct := prior.monitorProduct()
	if d.tab == "" && slices.ContainsFunc(c.Pictures, func(pic picture) bool {
		return len(pic.Data) == 0 || pic.OCR != "" || pic.Text != ""
	}) {
		haveProduct = false
	}
	if i < 0 {
		if item.Field != "affected_object" {
			return
		}
		if haveProduct && len(c.Site) == 0 {
			c.Site = catalog.Observations{named}
		}
		if d.tab != "" {
			// Rebuild the options together with the question. Valid image
			// IDs alone cannot establish that a model label names that node.
			item.Options = nil
			if d.candidate {
				item.Question = fmt.Sprintf("按截图初步识别，%s%s，%s%s。请核对图中角色和页签，顶部显示值不能确认安装版本和补丁。\n\n先查哪台？请按发图顺序回复「第一张」或「第二张」。", d.device(0), d.observation(0), d.device(1), d.observation(1))
				return
			}
			for k, pic := range c.Pictures {
				item.Options = append(item.Options, codex.Option{Label: d.roles[k], ImageNo: pic.Number, MessageRef: pic.MessageRef, ObjectRef: pic.ObjectRef})
			}
			item.Question = fmt.Sprintf("对照服务监控页签，%s%s，%s%s。顶部显示值不足以确认安装版本和补丁。\n\n要先查哪台设备？请回复「第一张」或「第二张」，也可以回复「主机」或「备机」。", d.device(0), d.observation(0), d.device(1), d.observation(1))
		}
		return
	}
	if item.Field != "version" && item.Field != "product_version" || len(item.Options) > 0 || len(c.Pictures) != 1 {
		return
	}
	if haveProduct && len(c.Site) == 0 {
		named.ObjectRef = p.Images[0].ObjectRef
		c.Site = catalog.Observations{named}
	}
	if d.tab == "" && item.Question != "" && p.ScreenTask != "verify_monitor" {
		return
	}
	item.Question = "本轮只查" + d.device(i) + "。"
	if d.candidate {
		item.Question = "按截图初步识别，本轮只查" + d.device(i) + "。请核对设备角色。"
	}
	if d.tab != "" {
		item.Question += "截图的服务监控页签列表中" + d.observation(i) + "。"
	}
	item.Question += "\n\n请核对该机的完整升级历史和补丁记录。"
	if d.tab != "" && strings.HasSuffix(d.tab, "VPN") && pairInstructions(p.Manual) {
		item.Question += "再核对本机的 VPN 授权和 OEM 功能开关状态。请先保留当前配置。"
	} else {
		item.Question += "如有该功能的授权或显示开关，请核对本机状态。"
	}
	item.Question += "\n\n这次只回复「产品名称 + 最近成功安装的版本」。"
}

func (c conversation) pairScreenQuestion(m ingress.Message, p *modelInput, prior conversation, check *conversation, seq, now int64) *conversation {
	if check != nil {
		check.refinePairQuestion(m, p, prior, check.Question, now)
		return check
	}
	if len(c.Pictures) != 1 || len(m.Images) != 0 || prior.Question == nil || p.Previous == nil || p.Previous.Selected == nil {
		return nil
	}
	q := &codex.AnswerItem{Kind: "clarify", Field: "version"}
	c.refinePairQuestion(m, p, prior, q, now)
	if q.Question == "" {
		return nil
	}
	return &conversation{Question: q, AcceptedSeq: seq, CaseID: c.CaseID, Original: c.Original, Revision: c.Revision, Snapshot: c.Snapshot, Instance: c.Instance,
		Site: c.Site, Facts: c.Facts, Pictures: c.Pictures}
}

const monitorGuide = "Console双机从节点禁用与页面配置地图.md"

func pairInstructions(parts []manualSection) bool {
	return len(parts) == 2 && parts[0].DocumentID != "" && parts[0].Title == monitorGuide && parts[1].DocumentID == parts[0].DocumentID &&
		strings.Contains(parts[0].Text, "完整升级历史") && strings.Contains(parts[1].Text, "启用接入VPN")
}

func (tools *turnTools) preloadPairScreen(ctx context.Context, p *modelInput, prior conversation) {
	if p.Previous == nil || p.Previous.Selected == nil || len(p.Manual) != 0 || tools.service.cfg.Knowledge == nil || tools.skipRecovery(*p) {
		return
	}
	d, i, ok := p.monitorPair(prior, nil, tools.service.now())
	if !ok || i < 0 || !strings.HasSuffix(d.tab, "VPN") {
		return
	}
	device, ok := prior.monitorProduct()
	if !ok {
		return
	}
	device.ObjectRef = p.Images[0].ObjectRef
	q := tools.knowledgeQuery(device, "answer", "服务监控 页签 门控 现场排障顺序 VPN")
	match := func(q retrieval.Query, h *retrieval.Evidence) bool {
		return approvedNSAGDocument(q.ProductID, h) && h.ApplicableTo == "all" && h.Title == monitorGuide && strings.Contains(h.Excerpt, "现场排障顺序") &&
			strings.Contains(h.Excerpt, "服务监控") && strings.Contains(h.Excerpt, "完整升级历史") && strings.Contains(h.Excerpt, "授权") && strings.Contains(h.Excerpt, "OEM 开关")
	}
	tools.preloadPage(ctx, p, q, "pair_screen_lookup", match, func(page retrieval.DocumentPage) []retrieval.Evidence {
		second := diagnosticBoundary(q.ProductID, page.Passages, "启用接入VPN")
		if second == nil || !strings.Contains(second.Excerpt, "dms/mobileAccessVpn") {
			return nil
		}
		return []retrieval.Evidence{page.Passages[0], *second}
	})
}
