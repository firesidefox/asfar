package issueindex

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
)

var logName = regexp.MustCompile(`(?i)^[a-z0-9\p{Han}][a-z0-9\p{Han}_.-]{0,75}\.(log|txt)$`)

func validLogName(name string) bool {
	return logName.MatchString(name) && !strings.Contains(name, "..")
}

// Redaction alone cannot protect customer names. Only complete, short
// technical clauses can leave this package. Never extract a positive substring
// from a negated statement or copy arbitrary instructions from a journal.
var clause = regexp.MustCompile(`(?i)^(?:[ \t:：，,、()（）\[\]-]|` +
	`现场|现象|问题|原因|日志|显示|提示|判断|判据|报错|结果|处理|操作|方案|调整|替换|更新|重启|回退|重装|清理|检查|切换|升级|` +
	`关闭|开启|启用|禁用|重新|刷新|导入|下发|同步|修改|配置|重置|发布|创建|删除|添加|访问|资源|客户端|服务端|网关|设备|浏览器|` +
	`系统|后台|前端|后端|代理|隧道|进程|服务|网络|路由|缓存|连接|断开|认证|登录|登陆|握手|超时|断连|失败|拒绝|异常|中断|不可用|` +
	`无法|不能|正常|成功|证书链|证书|不完整|过期|校验|验证|信任|域名|解析|请求|响应|返回|重定向|策略|匹配|错误|补丁|版本|` +
	`恢复|解决|修复|测试|复测|重试|复现|通过|仍然|仍|未|不|无|已|后|前|时|再次|出现|持续|间歇性|偶发|存在|可以|可|没有|发现|和|与|的|为|是|有|` +
	`HTTPS?(?:[ \t]*[45][0-9]{2})?|TLS|SSL|VPN|DNS|NSAG|OneConnect|redkeep|Windows|Linux|macOS|TCP|UDP|SNI|` +
	`handshake|connection|refused|reset|timeout|timed out|failed|failure|certificate|expired|invalid|error|warn|info|` +
	`failed to connect|by peer|host|not found|unable to get local issuer certificate)+$`)

var signal = regexp.MustCompile(`(?i)失败|异常|登录|连接|复测|断连|断开|超时|更新|重启|回退|重装|清理|切换|升级|开启|关闭|启用|禁用|` +
	`刷新|导入|修改|重置|发布|恢复|复现|测试|验证|证书|握手|拒绝|报错|无法|不完整|过期|错误|HTTP|TLS|SSL|VPN|DNS|connection|failed|handshake|timeout|timed out|certificate`)

var timestamp = regexp.MustCompile(`^\[?[0-9]{4}[-/][0-9]{2}[-/][0-9]{2}[T ][0-9]{2}:[0-9]{2}:[0-9]{2}(?:[.,][0-9]{1,6})?Z?\]?[ \t]+`)

func facts(text string, limit int) []string {
	var result []string
	for _, line := range strings.FieldsFunc(privacy.RepositoryText(text), func(r rune) bool {
		return strings.ContainsRune("\r\n。；;！？", r)
	}) {
		line = timestamp.ReplaceAllString(strings.TrimSpace(line), "")
		if utf8.RuneCountInString(line) <= 80 && signal.MatchString(line) && clause.MatchString(line) {
			result = append(result, line)
			if len(result) >= limit {
				break
			}
		}
	}
	return result
}

func bodyFacts(data issueData) ([]string, bool) {
	var body string
	var journals []struct {
		Notes   string `json:"notes"`
		Private bool   `json:"private_notes"`
		Hidden  bool   `json:"is_private"`
	}
	_ = json.Unmarshal(data.Description, &body)
	result := facts(body, 3)
	if json.Unmarshal(data.Journals, &journals) != nil {
		return result, strings.TrimSpace(body) != ""
	}
	var public []string
	for _, entry := range journals {
		if !entry.Private && !entry.Hidden && entry.Notes != "" {
			public = append(public, entry.Notes)
		}
	}
	// Keep the latest notes in chronological order, without the author,
	// timestamps, custom fields, titles, links, or private comments.
	for _, note := range public[max(0, len(public)-8):] {
		result = append(result, facts(note, 3)...)
	}
	if len(result) > 7 {
		result = append(result[:3], result[len(result)-4:]...)
	}
	return result, strings.TrimSpace(body) != "" || len(public) > 0
}

func describeEvidence(item *a.Issue, q a.IssueQuery, data issueData, state string, load func() (string, string)) {
	if s := knownStatus(data.Status.Name); s != "" {
		item.Summary += "。本次工单状态「" + s + "」。"
	}
	var body, log []string
	if q.ReadBody {
		item.BodyState = state
		if state == "read" {
			var present bool
			body, present = bodyFacts(data)
			if !present {
				item.BodyState = "unavailable"
			} else if len(body) == 0 {
				item.BodyState = "unverified"
			}
		}
	}
	if validLogName(q.Attachment) && state == "read" {
		text, s := load()
		item.AttachmentState = s
		if s == "read" {
			log = facts(text, 4)
			if len(log) == 0 {
				item.AttachmentState = "unverified"
			}
		}
	}
	if !q.ReadBody && state != "read" {
		item.Summary += "。工单归属核对" + describeRead(state, nil)
	}
	item.Details = "正文及公开备注" + describeRead(item.BodyState, body) + "\n指定文本附件" + describeRead(item.AttachmentState, log) +
		"\n仅为工单记录，未独立核实现场结果、适用版本或交付情况。"
}

func describeRead(state string, excerpts []string) string {
	switch state {
	case "read":
		return "已读，记录摘录为「" + strings.Join(excerpts, "；") + "」。"
	case "forbidden":
		return "无读取权限。"
	case "unavailable":
		return "暂不可用，未取得内容。"
	case "unverified":
		return "已读，未提取到可安全核验的技术记录。"
	default:
		return "未读。"
	}
}
