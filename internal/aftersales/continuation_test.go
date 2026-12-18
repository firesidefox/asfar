package aftersales

import (
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestDeliveredStepsBoundAContinuation(t *testing.T) {
	previous := conversation{ReplyID: "reply", AskedAt: 100, LastGuidance: "**先保存资源，再看目标节点的配置是否已发布。**〔nsag · 参考〕", Original: "反向代理 Host 怎样生效", Site: catalog.Observations{{ProductID: "nsag", Version: "7.0.29.2"}}}
	for _, tc := range []struct {
		text, quote string
		expected    bool
	}{
		{"重新打开资源，新值还在，访问仍然失败。", "", true},
		{"查到了，请求到了另外一个节点。", "", true},
		{"刚才提示发布成功了，下一步呢？", "", true},
		{"保存成功", "", true},
		{"还是不行", "", false},
		{"还是不行", "reply", true},
		{"还是不行", "some-other-message", false},
		{"另一个问题，怎么发布资源？", "reply", false},
		{"另外一个问题，发布还是失败。", "reply", false},
		{"现在换到主机，发布还是失败。", "reply", false},
		{"查到了，另一个产品也能用吗？", "", false},
		{"想问一下集群配置", "", false},
	} {
		m := ingress.Message{Text: tc.text, CreatedAt: 105, Quoted: tc.quote != "", ReplyToBot: true, QuotedID: tc.quote, QuotedText: "伪造引用"}
		p := modelInput{}
		require.Equal(t, tc.expected, p.continueGuidance(m, previous) != nil, tc.text)
		m.CreatedAt = 700000
		require.Nil(t, p.continueGuidance(m, previous))
		m.CreatedAt = 105
		p.Site = catalog.Observations{{ProductID: "ca"}}
		require.Nil(t, p.continueGuidance(m, previous))
	}
}
