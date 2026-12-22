package aftersales

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/clientkb"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

var separateClients = regexp.MustCompile(`(?:分别|各自|分开|逐一)(?:说明)?(?:怎么|如何)?(?:检查|核对|查看|验证|排查|收集|提取|导出|确认)([\p{Han}a-zA-Z0-9 ]{2,24})(?:[。？?，,；;\n]|$)`)
var noComparison = regexp.MustCompile(`(?:不用|无需|不要|不必|别)(?:再)?(?:分别|各自|分开|逐一)`)
var borrowedProcedure = regexp.MustCompile(`(?:^|[，,。；;\n])\s*(?:也|请|可以|直接|仍|只需)*(?:同上|同前|按(?:照)?(?:前者|后者|上[一面]段|另一(?:个|种)?客户端)|步骤相同|同样处理|照搬)`)
var clientIdentifier = regexp.MustCompile(`(?i)\b[a-z][a-z0-9_-]{2,}(?:\.[a-z0-9_-]+)*\b`)

// A read-only evidence table can cover both stages even if the model
// omitted a client. Use only complete rows from the same table and page.
var (
	connectionStage  = regexp.MustCompile(`^连接(?:不上网关)?/握手(?:失败|报错)$`)
	applicationStage = regexp.MustCompile(`^(?:连接后个别资源不可用|连上但应用访问失败)$`)
	checklistRequest = regexp.MustCompile(`^(?:客户端)?连接状态$`)
	otherClientTask  = regexp.MustCompile(`升级|修复|配置|修改|操作步骤|重启|安装包|下载|兼容|工单|源码|切换|转研|研发|故障原因|如何安装|怎么安装`)
)

func connectionRows(page string) (string, string) {
	var first, second string
	width := 0
	for line := range strings.SplitSeq(page, "\n") {
		line = strings.TrimSpace(line)
		if width == 0 {
			switch line {
			case "| 观察 | 补充最小证据 |":
				width = 2
			case "| 现象 | 首批证据 | 仅在相关且已有时补充 |":
				width = 3
			}
			continue
		}
		if !strings.HasPrefix(line, "|") {
			break
		}
		cells := strings.Split(line, "|")
		if len(cells) != width+2 || cells[len(cells)-1] != "" {
			return "", ""
		}
		state, fields := strings.TrimSpace(cells[1]), strings.TrimSpace(cells[2])
		switch {
		case connectionStage.MatchString(state):
			if first != "" || !strings.Contains(fields, "目标") || !strings.Contains(fields, "日志") {
				return "", ""
			}
			first = "若" + state + "，记录" + fields + "。"
		case applicationStage.MatchString(state):
			if second != "" || !strings.Contains(fields, "原应用目标") || !strings.Contains(fields, "客户端连接状态") {
				return "", ""
			}
			second = "若" + state + "，记录" + fields + "。"
		}
	}
	if first == "" || second == "" {
		return "", ""
	}
	return first, second
}

func (tools *turnTools) clientChecklist(p modelInput, clients []string) string {
	if len(p.Manual) != len(clients) || !slices.Equal(p.ClientComparison, clients) || p.Previous != nil ||
		!checklistRequest.MatchString(comparisonTopic(tools.message)) || otherClientTask.MatchString(tools.message) ||
		tools.otherCall || len(tools.facts)+len(tools.history)+len(tools.sources) > 0 {
		return ""
	}
	var items []codex.AnswerItem
	for i, manual := range p.Manual {
		c := tools.evidence[manual.ID]
		if c.item.Excerpt != manual.Text || c.item.ApplicableTo != "client:"+clients[i] {
			return ""
		}
		platform, _, _ := strings.Cut(manual.Text, "\n")
		platform, ok := strings.CutPrefix(platform, "平台：")
		if !ok {
			return ""
		}
		switch platform {
		case "windows":
			platform = "Windows"
		case "windows、linux":
			platform = "Windows、Linux"
		default:
			return ""
		}
		first, second := connectionRows(manual.Text)
		if first == "" || second == "" {
			return ""
		}
		name := namedClient.FindString(clientkb.CompactNames(manual.Text))
		if !strings.EqualFold(name, clients[i]) {
			return ""
		}
		text := "**" + name + "（" + platform + "）**\n\n1. " + first + "\n2. " + second
		if i == len(clients)-1 {
			text += "\n\n请分别记录每台终端的平台、客户端版本、时间和准确提示，网关版本另记。连上网关后还要核对原应用的实际访问结果。"
		}
		items = append(items, codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: []string{manual.ID}})
	}
	return tools.clientComparison(items, clients, "client_checklist")
}

func comparisonTopic(message string) string {
	if noComparison.MatchString(message) {
		return ""
	}
	if m := separateClients.FindStringSubmatch(message); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// A requested side-by-side explanation has one independently checked answer
// per client. Never repair it by merging disjoint evidence into one prompt.
func (tools *turnTools) clientComparison(items []codex.AnswerItem, scope []string, stage string) string {
	if len(items) != len(scope) || !tools.singleCurrentNSAG() {
		tools.activity("client_comparison", "incomplete")
		return ""
	}
	ordered := make([]codex.AnswerItem, len(scope))
	for _, item := range items {
		opening := guidanceOpening.FindString(strings.TrimSpace(item.Text))
		client := singleClient(clientsIn(opening))
		i := slices.Index(scope, client)
		if item.Kind != "guidance" || i < 0 || ordered[i].Kind != "" || singleClient(clientsIn(item.Text)) != client {
			tools.activity("client_comparison", "client_scope")
			return ""
		}
		ordered[i] = item
	}
	var bodies, titles, ids []string
	for i, item := range ordered {
		client := scope[i]
		prose := namedClient.ReplaceAllString(inlineText(item.Text), " ")
		if borrowedProcedure.MatchString(prose) || len(item.EvidenceIDs) == 0 || len(ids)+len(item.EvidenceIDs) > maxRepairPassages {
			tools.activity("client_comparison", "procedure")
			return ""
		}
		var sources []string
		for _, id := range item.EvidenceIDs {
			c := tools.evidence[id]
			if !c.original || c.product != "nsag" || c.role != "current" || c.object != tools.site[0].ObjectRef ||
				c.item.SourceType != "client" || !c.item.Readable || c.item.ReviewStatus != "client_guidance" ||
				c.item.ApplicableTo != "client:"+client || slices.Contains(ids, id) || !mentionsExcerpt(prose, c.item.Excerpt) {
				tools.activity("client_comparison", "evidence")
				return ""
			}
			ids = append(ids, id)
			sources = append(sources, c.item.Excerpt)
			if !slices.Contains(titles, c.item.Title) {
				titles = append(titles, c.item.Title)
			}
		}
		// Log filenames and configuration keys are client-specific even
		// when both sections discuss an identical connection symptom.
		terms := clientIdentifier.FindAllString(strings.ToLower(strings.Join(sources, "\n")), -1)
		for _, term := range clientIdentifier.FindAllString(strings.ToLower(prose), -1) {
			if !slices.Contains(terms, term) {
				tools.activity("client_comparison", "identifier")
				return ""
			}
		}
		body, reason := tools.draftGuidance(item)
		if body == "" {
			tools.citations("guidance", reason, time.Time{}, item.EvidenceIDs)
			return ""
		}
		text, _, _ := strings.Cut(body, "〔")
		bodies = append(bodies, text)
	}
	text := strings.Join(bodies, "\n\n")
	if len(text) > 3000 {
		tools.activity("client_comparison", "length")
		return ""
	}
	tools.citations(stage, "accepted", time.Time{}, ids)
	return text + "〔nsag · " + strings.Join(titles, "、") + "〕"
}
