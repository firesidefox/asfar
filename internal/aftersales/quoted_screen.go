package aftersales

import (
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
)

const quotedScreenNotice = "这条引用里的图片无法读取。请在同一条消息里重新发送脱敏截图，并写明产品、版本和故障现象。"

const quotedScreenRef = `(?:(?:这|那|刚才|引用|上面|前面)(?:的)?(?:张|个)?(?:截图|图片|图)|上图|图\s*[1-4一二三四]|第\s*[1-4一二三四]\s*张(?:截图|图片|图)?)`

var (
	quotedScreenRequest = regexp.MustCompile(`(?:^|[，,。；;：:！？!?\s])(?:请问?|麻烦)?(?:帮(?:忙|我)?)?(?:看(?:看|一看)?|分析|核对|解读|对照|检查)(?:一下|下)?\s*(?:` +
		quotedScreenRef + `|截图|图片|图)(?:$|[，,。；;！？!?\s]|里|中|上的|的报错|的错误)`)
	quotedScreenQuestion = regexp.MustCompile(`(?:^|[，,。；;：:！？!?\s])(?:请问)?(?:从)?(?:` + quotedScreenRef +
		`|(?:截图|图片|图)[里中上])(?:里|中|上)?(?:的)?(?:这个|这条)?(?:报错|错误|提示|异常|问题)?(?:是?(?:啥|什么|怎么回事)|怎么(?:处理|解决|排查)|如何(?:处理|解决|排查)|(?:能否|能不能|能|可以)?看(?:得出|出)|哪里有问题)`)
	quotedScreenQualifier = regexp.MustCompile(`如果|假如|假设|要是|若|比如|例如|的话|不用|不需要|不要|无需|别看|并非|(?:^|[^是])不是|忽略`)
)

// Only inspect the sender's own words on an unverified reply. Never fetch a
// quoted attachment or replace an explicit upload with a previous screen.
func needsQuotedScreen(m ingress.Message) bool {
	if !m.Quoted || len(m.Images) > 0 || requestsHandoff(m) {
		return false
	}
	text := strings.TrimSpace(m.Text)
	return !newTopic.MatchString(text) && !quotedScreenQualifier.MatchString(text) &&
		(quotedScreenRequest.MatchString(text) || quotedScreenQuestion.MatchString(text))
}
