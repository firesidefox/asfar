package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticGuidanceRequiresOpenedCitation(t *testing.T) {
	const code = "ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS"
	for _, phrase := range []string{"浏览器提示 " + code + "。", "请核对密码机配置。", "请核对密钥不落地。", "请核对内置密码卡与外接密码机的默认边界。"} {
		for _, mode := range []string{"original", "search", "title", "other", "unapproved", "excerpt", "unrelated"} {
			tools := turnTools{question: "证书异常怎么排查？", evidence: map[string]citation{}}
			e := retrieval.Evidence{ID: "x", DocumentID: "doc", Title: phrase, SourceType: "document", ReviewStatus: "approved", Readable: true, Excerpt: phrase + "请记录握手阶段。"}
			q := retrieval.Query{ProductID: "nsag"}
			if phrase == "浏览器提示 "+code+"。" && mode == "original" {
				e.Title = code + "排查"
			}
			switch mode {
			case "other":
				q.ProductID = "other"
			case "unapproved":
				e.ReviewStatus = "draft"
			case "excerpt":
				e.Readable = false
			case "title":
				e.Excerpt = "请记录握手阶段。"
			case "unrelated":
				extra := e
				tools.retainOriginal(q, &extra)
				e.ID = "y"
				e.Excerpt = "请记录握手阶段。"
			}
			if mode == "search" {
				tools.retainEvidence(q, &e)
			} else {
				tools.retainOriginal(q, &e)
			}
			check := func(s string) string {
				_, r := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**请记录握手阶段。** " + s, EvidenceIDs: []string{e.ID}})
				return r
			}
			if mode != "original" {
				require.Equal(t, "private_or_invalid", check(phrase), mode+" "+phrase)
				continue
			}
			require.Contains(t, e.Excerpt, phrase)
			if phrase == "浏览器提示 "+code+"。" {
				require.Equal(t, code+"排查", e.Title)
			}
			require.Empty(t, check(phrase), phrase)
			for _, extra := range []string{"token=" + code, code + "-DemoValue", "密码机=DemoValue", "密码机配置=DemoValue", "密钥不落地的值为 DemoValue", "密码机 PIN=DemoValue", "https://example.test/" + code, "密码机的管理员PIN=DemoValue", "密码机配置值=DemoValue"} {
				require.Equal(t, "private_or_invalid", check(phrase+extra), extra)
			}
		}
	}
}
