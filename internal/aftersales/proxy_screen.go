package aftersales

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

const proxyScreenFocus = "这是静态资源排障。依据网络面板逐个请求核对，逐行写明失败文件名、同一行的状态码及只读核查方法。浏览器 F12 看路径、状态和响应，网关用户访问日志看命中资源及 status 与 upstream_status，再对照后端实际收到的 URI 和 Host。不能仅凭状态码确认拒绝来源或路径模式。不给代码块，不改配置。"
const proxyConfigFocus = "区分配置页面和网络面板，按当前版本原文说明旧入口边界。只读核对各路径的实际匹配和转发结果。"

var (
	extendedScreen    = regexp.MustCompile(`(?i)中断|阻断|瘫痪|不可用|无法访问|崩溃|重启|切换|回滚|回退|补丁|工单|版本差异|命令|客户端|证书|授权|登录|缺陷|漏洞|附件|源[代]?码|其他产品|VPN|UKey`)
	panelVersion      = regexp.MustCompile(`(?i)(?:NSAG|版本|version)\s*[:：]?\s*v?(\d+(?:\.\d+){3}[a-z0-9_-]*)`)
	panelConfirmation = regexp.MustCompile(`(?i)^(?:是\s*)?(?:NSAG\s*)?(?:版本\s*[:：]?\s*)?v?(\d+(?:\.\d+){3})(?:[，, ]+刚才的(?:截图|图)(?:就)?是这台设备的?)?[。.!！]?$`)
	panelCheckOnly    = regexp.MustCompile(`(?:如何|怎么|怎样)(?:排查|检查|定位|查|核对)[。！？?! ]*$`)
	panelOtherRequest = regexp.MustCompile(`配置|发布|手册|操作|修改|切换|重启|恢复|调整|转研|研发|客户端|源[代]?码|工单|另[一外]|顺便|同时|是否|能否`)
	requestURLPath    = regexp.MustCompile(`^https?://[^/?#@\s]+(/[^?#\s]+)$`)
	assetName         = regexp.MustCompile(`^/?(?:[a-zA-Z0-9_-]{1,48}/){0,8}([a-zA-Z0-9][a-zA-Z0-9._-]{0,47}\.(?:css|m?js))$`)
	assetStatus       = regexp.MustCompile(`(?:^|[^/A-Za-z0-9_.-])([/A-Za-z0-9_.-]+\.(?:css|m?js))[ \t]*(?:(?:返回|状态码|状态|为|是|HTTP|[:：→()（）|，,])[ \t]*){0,6}([1-5]\d\d)\b`)
	browserUpstream   = regexp.MustCompile(`(?i)(?:F12|浏览器|网络面板)[^。；\n]{0,38}upstream_status`)
	legacyAction      = regexp.MustCompile(`(?:点击|点开|进入|打开|选择|启用|新建|通过|从)[「“ ]*管理发布路径`)
	toolbarButton     = regexp.MustCompile(`[【［\[]\s*(保存|取消|工具箱|返回|应用|删除|编辑|刷新|关闭)\s*[】］\]]`)
)

type assetFailure struct{ request, code string }

func (tools *turnTools) unidentifiedPanel(m ingress.Message, p modelInput) bool {
	if len(p.Site) != 0 || len(p.Images) != 1 || len(p.Manual) != 0 || p.HandoffHint != "" ||
		p.PreviousUsage != "" || extendedScreen.MatchString(m.Text) || tools.skipRecovery(p) {
		return false
	}
	if strings.TrimSpace(m.Text) != "" {
		return proxyPanelQuestion(m.Text)
	}
	// Only narrow a captionless upload if it is a readable static request
	// table. A raw image may still carry device labels the model should read.
	pic := p.Images[0]
	return len(networkRows(pic.OCR)) > 0 && !pairedProbe.MatchString(pic.OCR) &&
		!panelVersion.MatchString(pic.OCR) && !extendedScreen.MatchString(pic.OCR) &&
		len(catalog.Observe(tools.service.cfg.Products, pic.OCR, pic.ObjectRef, m.CreatedAt)) == 0
}

// The host has opened the applicable static-resource procedure. Other
// tasks (including incidents and changes of target) need the full guide.
func (tools *turnTools) focusScreen(p modelInput) bool {
	if p.ScreenFocus == "" || p.HandoffHint != "" || len(p.ProductQuestions) != 0 || p.PreviousUsage != "" ||
		p.DiagnosticFocus != "" || p.ProbeTarget != "" || len(p.Manual) != len(p.Images)+1 ||
		extendedScreen.MatchString(tools.question+"\n"+p.Message) || tools.skipRecovery(p) {
		return false
	}
	if p.Previous == nil {
		return true
	}
	if q := p.Previous.Question; q != nil {
		switch q.Field {
		case "screenshot", "product", "product_id", "version", "product_version":
			return !extendedScreen.MatchString(p.Previous.Original)
		}
	}
	return false
}

// Called only after focusScreen has verified both passages. Keep the tools
// available for a change of subject or any additional request.
func (p modelInput) panelSupplement(m ingress.Message) bool {
	if p.Previous == nil || p.Previous.Question == nil ||
		len(p.Images) != 1 || len(p.Manual) != 2 || len(p.Site) != 1 || len(p.History) != 0 {
		return false
	}
	text := strings.TrimSpace(m.Text)
	if p.Previous.Original == "" {
		// The first caption can identify a previously anonymous raw image.
		// Require a new, explicit product/version bound to that same picture.
		pic, o := p.Images[0], p.Site[0]
		return len(m.Images) == 0 && pic.OCR == "" && pic.MessageRef != p.MessageRef &&
			o.Source == p.MessageRef && o.ProductID == "nsag" && o.Version != "" && o.ObjectRef != "" && o.ObjectRef == pic.ObjectRef &&
			proxyPanelQuestion(text) && panelCheckOnly.MatchString(text) && !panelOtherRequest.MatchString(text)
	}
	if !proxyPanelQuestion(p.Previous.Original) {
		return false
	}
	if len(m.Images) == 1 {
		return confirmsScreenCaption(text) || linkedImage.MatchString(text)
	}
	version := panelConfirmation.FindStringSubmatch(text)
	return len(m.Images) == 0 && version != nil && version[1] == p.Site[0].Version
}

// Vision sometimes inserts a gap after the dot in a file extension. Correct
// only this artifact if the full, case-sensitive path is independently visible
// in the same row. Never copy a URL, a query string or a different basename.
func confirmPanelExtensions(text string) string {
	const header = "Name\tStatus\tType\tHost / Request URL"
	if !strings.Contains(text, header) {
		return text
	}
	lines := strings.Split(text, "\n")
	found := false
	for i, line := range lines {
		if !found {
			found = line == header
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 4 {
			return text
		}
		ext := path.Ext(cols[0])
		if !strings.HasPrefix(ext, ". ") {
			continue
		}
		suffix := strings.ToLower(strings.TrimSpace(ext[1:]))
		if !(cols[2] == "stylesheet" && suffix == "css" || cols[2] == "script" && (suffix == "js" || suffix == "mjs")) {
			continue
		}
		name := strings.TrimSuffix(cols[0], ext) + "." + suffix
		if match := requestURLPath.FindStringSubmatch(cols[3]); match != nil && match[1] == name && assetName.MatchString(name) {
			cols[0] = name
			lines[i] = strings.Join(cols, "\t")
		}
	}
	return strings.Join(lines, "\n")
}

// Require an actual row from the panel transcription. The Name column and
// Status column alone, or a list of URLs, do not establish correspondence.
// Only a bounded static filename can be used in a host response.
func networkRows(text string) []assetFailure {
	if utf8.RuneCountInString(text) >= maxScreenRunes {
		return nil // The OCR limit may have cut off another failed request.
	}
	var rows []assetFailure
	width := 0
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		cols := strings.Split(line, "\t")
		if width == 0 {
			if len(cols) >= 3 && (cols[0] == "Name" && cols[1] == "Status" && cols[2] == "Type" || cols[0] == "名称" && cols[1] == "状态" && cols[2] == "类型") {
				width = len(cols)
			}
			continue
		}
		if len(cols) != width {
			return nil
		}
		code := cols[1]
		if len(code) != 3 || strings.Trim(code, "0123456789") != "" {
			return nil
		}
		// A success under another path may share a basename with a
		// failure. In that case the short name is not a unique reference.
		request, _, _ := strings.Cut(cols[0], "?")
		base := path.Base(request)
		if strings.HasSuffix(base, ".css") || strings.HasSuffix(base, ".js") || strings.HasSuffix(base, ".mjs") {
			if seen[base] {
				return nil
			}
			seen[base] = true
		}
		if code[0] == '2' || code[0] == '3' {
			continue
		}
		if code != "403" && code != "404" {
			return nil
		}
		name := assetName.FindStringSubmatch(cols[0])
		if name == nil || len(rows) >= 4 {
			return nil
		}
		kind := strings.ToLower(cols[2])
		if strings.HasSuffix(name[1], ".css") && kind != "stylesheet" || strings.HasSuffix(name[1], "js") && kind != "script" {
			return nil
		}
		rows = append(rows, assetFailure{request, code})
	}
	return rows
}

func (p modelInput) staticFailures() []assetFailure {
	var rows []assetFailure
	for _, pic := range p.Images {
		if items := networkRows(pic.OCR); len(items) > 0 {
			if len(rows) > 0 {
				return nil
			}
			rows = items
		}
	}
	return rows
}

func (p modelInput) coversNetworkRows(text string) bool {
	if p.ScreenFocus == "" {
		return true
	}
	plain := inlineText(text)
	if legacyAction.MatchString(plain) || strings.Contains(plain, "试改") {
		return false
	}
	for _, line := range strings.FieldsFunc(plain, func(r rune) bool { return strings.ContainsRune("。；\n", r) }) {
		if browserUpstream.MatchString(line) && !strings.Contains(line, "日志") {
			return false
		}
	}
	rows := p.staticFailures()
	if len(rows) == 0 {
		for _, pic := range p.Images {
			if (strings.Contains(pic.OCR, "Name\tStatus\tType") || strings.Contains(pic.OCR, "名称\t状态\t类型")) && assetStatus.MatchString(plain) {
				return false
			}
		}
		return true
	}
	// A pair of status codes in one sentence does not identify which
	// request failed with each code. A contradictory pair is also unsafe.
	pairs := assetStatus.FindAllStringSubmatch(plain, -1)
	for _, row := range rows {
		found := false
		name := path.Base(row.request)
		for _, pair := range pairs {
			if path.Base(pair[1]) == name {
				if pair[2] != row.code || pair[1] != name && pair[1] != row.request {
					return false
				}
				found = true
			}
		}
		if !found || row.code == "404" && !strings.Contains(plain, "URI") || row.code == "403" && !strings.Contains(plain, "日志") {
			return false
		}
	}
	return true
}

func (tools *turnTools) checkedNetworkRows(p modelInput) string {
	return tools.renderNetworkRows(p, p.staticFailures(), false)
}

const missingPanelRows = "请补充失败请求的文件名、状态码和类型，每条一行，去掉查询参数。"

func (tools *turnTools) directPanel(p modelInput, pics []picture) bool {
	return p.ScreenReviewOnly && p.ScreenBrief && len(p.Images) == 1 && len(pics) == 1 &&
		tools.service.cfg.ImageOCR == nil && len(pics[0].Data) > 0 && pics[0].Expires > tools.service.now() &&
		pics[0].imageRef == p.Images[0] && p.Images[0].OCR == ""
}

// A transcription is a candidate observation, never a document or a diagnosis.
// Bind it to the exact original supplied on this turn. Result.Validate has
// checked field delimiters before we reuse the same parser as local OCR.
func (tools *turnTools) transcribedPanel(p modelInput, pics []picture, panel *codex.NetworkPanel) string {
	if panel == nil || !tools.directPanel(p, pics) || panel.ImageNo != pics[0].Number {
		return ""
	}
	var table strings.Builder
	table.WriteString("Name\tStatus\tType")
	for _, row := range panel.Rows {
		fmt.Fprintf(&table, "\n%s\t%d\t%s", row.Name, row.Status, row.Type)
	}
	return tools.renderNetworkRows(p, networkRows(table.String()), true)
}

// Construct a read-only comparison only after both checks were opened
// on one current publication page. Never reuse model-supplied instructions.
func (tools *turnTools) renderNetworkRows(p modelInput, rows []assetFailure, transcribed bool) string {
	if p.ScreenFocus == "" {
		return ""
	}
	if tools.skipRecovery(p) || tools.otherCall || tools.clientLookup ||
		len(tools.history)+len(tools.sources)+len(tools.facts)+len(tools.issueNotices) != 0 ||
		len(p.Manual) != len(p.Images)+1 || len(p.Images) < 1 || len(p.Images) > 2 {
		tools.activity("proxy_screen_check", "mixed_context")
		return ""
	}
	o, ok := probeDevice(p.Site)
	if !ok || len(rows) == 0 {
		tools.activity("proxy_screen_check", "no_rows")
		return ""
	}
	ids := make([]string, 0, len(p.Manual))
	for _, part := range p.Manual {
		c := tools.evidence[part.ID]
		if !c.original || c.product != o.ProductID || c.role != o.Role || c.object != o.ObjectRef || c.item.ApplicableTo != o.Version ||
			c.item.DocumentID == "" || c.item.DocumentID != p.Manual[0].DocumentID || c.item.DocumentID != part.DocumentID ||
			publishedGitExcerpt(c.item.Excerpt) != part.Text || !approvedNSAGDocument(c.product, &c.item) {
			tools.activity("proxy_screen_check", "scope_changed")
			return ""
		}
		ids = append(ids, part.ID)
	}
	if !hasDiagnosticTerms(p.Manual[0].Text, "F12", "用户访问日志", "status", "upstream_status", "URI", "Host") ||
		!hasDiagnosticTerms(p.Manual[len(ids)-1].Text, "完整失败请求", "命中资源", "上游实际收到", "URI", "Host") {
		tools.activity("proxy_screen_check", "missing_basis")
		return ""
	}
	lines := []string{"**按失败请求逐条核对，先保留当前配置。**"}
	if transcribed {
		lines[0] = "**根据截图初步识别，请先核对下列文件名和状态码，保留当前配置。**"
	}
	for i, r := range rows {
		check := "请核对该请求匹配的子路径和转发路径，再对照后端实际收到的 URI 与 Host。"
		if r.code == "403" {
			check = "请比对同次请求的响应内容和网关、后端记录，确认拒绝来自哪一端。单看状态码还不能确定。"
		}
		lines = append(lines, fmt.Sprintf("%d. %s 返回 %s。%s", i+1, path.Base(r.request), r.code, check))
	}
	lines = append(lines, "在浏览器 F12 网络面板核对失败请求的路径、状态和响应内容。按同一时刻和路径查网关用户访问日志，核对命中资源、status 和 upstream_status。")
	if len(ids) == 3 {
		for _, pic := range p.Images {
			if !strings.Contains(pic.OCR, "操作栏") || !strings.Contains(pic.OCR, "反向代理") || strings.Contains(pic.OCR, "Name\tStatus") {
				continue
			}
			var buttons []string
			for _, match := range toolbarButton.FindAllStringSubmatch(pic.OCR, 6) {
				buttons = append(buttons, match[1])
			}
			if len(buttons) > 0 {
				lines = append(lines, fmt.Sprintf("第 %d 张资源配置图中可读到「%s」。", pic.Number, strings.Join(buttons, "」「")))
			}
		}
		lines = append(lines, "该版本标准管理页已停用「管理发布路径」入口。请只读核对各子资源匹配的 location 和实际转发 URI，不能从后端根地址推断路径模式。")
	}
	body, rejected := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: strings.Join(lines, "\n\n"), EvidenceIDs: ids})
	if rejected != "" {
		tools.activity("proxy_screen_check", rejected)
		return ""
	}
	tools.citations("proxy_screen_check", "accepted", time.Time{}, ids)
	return body
}
