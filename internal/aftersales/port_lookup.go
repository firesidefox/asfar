package aftersales

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
)

var explicitPort = regexp.MustCompile(`\b([1-9][0-9]{0,4})[ \t]*端口|端口[ \t]*[：:]?[ \t]*([1-9][0-9]{0,4})\b`)
var standaloneNumber = regexp.MustCompile(`\b[0-9]+\b`)

// A missing container can be expected on another release. Neither that
// observation nor one successful login establishes overall service health.
var installVerdict = regexp.MustCompile(`(?:^|[，,。；;！\n])\s*(?:并非|不是|可以排除|可排除)(?:容器(?:挂了|异常|故障)[或和])?安装(?:异常|故障|问题)(?:$|[，,。；;！\n])`)
var routeVerdict = regexp.MustCompile(`(?:登录|访问)(?:成功|正常)[，, ]+\s*(?:就说明|则说明|说明|即可证明|就能确认)?(?:全部|所有)?管理面?路由(?:即在|均在|都在|都|均)?正常(?:工作)?(?:$|[，,。；;！\n])`)

// A documented local listener is not evidence of public reachability or a
// successful management request. Keep explicit cautions and checks intact.
var listenerVerdict = regexp.MustCompile(`(?:监听|运行正常)[^；;。！？\n]{0,24}(?:则说明|即可证明|就能确认)(?:管理)?(?:网关|服务|接口)(?:并未异常|没有异常|运行正常|正常)`)
var exposureClaim = regexp.MustCompile(`(?:是|已|为|向公网|默认)对外开放|对外开放的|暴露在公网`)
var exposureCaution = regexp.MustCompile(`不能|无法|不足以|不应|禁止|不要|切勿|并非|是否|避免`)

func listenerInference(body, reviewed string) bool {
	if !strings.Contains(reviewed, "本机端口") {
		return false
	}
	if listenerVerdict.MatchString(body) {
		return true
	}
	for _, clause := range strings.FieldsFunc(body, func(r rune) bool { return strings.ContainsRune("，,。！？；;\n", r) }) {
		if !exposureClaim.MatchString(clause) || exposureCaution.MatchString(clause) {
			continue
		}
		for _, n := range standaloneNumber.FindAllString(clause, -1) {
			if strings.Contains(reviewed, "本机端口 "+n+" ") || strings.Contains(reviewed, "本机端口 "+n+"|") {
				return true
			}
		}
	}
	return false
}

func commandPort(message string) string {
	if !commandFailure.MatchString(message) || strings.Count(message, "端口") != 1 {
		return ""
	}
	text := concreteValue.ReplaceAllString(message, "…")
	m := explicitPort.FindStringSubmatch(text)
	// Skip ranges and lists instead of guessing which listener was meant.
	if m == nil || len(standaloneNumber.FindAllString(text, 2)) != 1 {
		return ""
	}
	port := m[1] + m[2]
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return ""
	}
	return port
}

func portRow(hits []retrieval.Evidence, port string) *retrieval.Evidence {
	for i := range hits {
		e := &hits[i]
		if !e.Readable || e.SourceType != "document" || e.ReviewStatus != "approved" {
			continue
		}
		for _, line := range strings.Split(e.Excerpt, "\n") {
			row, ok := strings.CutPrefix(strings.TrimSpace(line), "|")
			column, _, end := strings.Cut(row, "|")
			if ok && end && strings.TrimSpace(column) == "本机端口 "+port {
				return e
			}
		}
	}
	return nil
}

// A command and its listener may have different version histories. Preserve
// the scoped component search and surface the exact table row before Git
// excerpts are compacted. This grants no new scope and forces no citation.
func (tools *turnTools) includeCommandPort(ctx context.Context, q retrieval.Query, r *retrieval.Result) {
	if r.Status != "ok" || r.Verification != "clear" || tools.service.cfg.Handbook != nil || tools.probe != unspecified ||
		len(tools.site) != 1 || q.Purpose != "answer" || q.VersionRole != "current" || q.Version == "" || strings.HasSuffix(q.Version, ".x") {
		return
	}
	port := commandPort(tools.message)
	if port == "" {
		return
	}
	tools.includePassage(ctx, q, r, port, "port_lookup", func(hits []retrieval.Evidence) *retrieval.Evidence {
		return portRow(hits, port)
	})
}
