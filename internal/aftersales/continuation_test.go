package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/stretchr/testify/require"
)

func TestHandoffSummaryNeverReplaysPrivateInputsOrInventsChecks(t *testing.T) {
	for _, question := range []string{"账号: admin", "问题\n一段日志", "主机 10.0.0.2", "@其他人 请接手", "已通知研发", "这个版本支持此功能吗？"} {
		summary := (conversation{Original: question}).followupSummary("请转研发")
		require.NotContains(t, summary, question)
		require.NotContains(t, summary, "尚未解决")
		require.Contains(t, summary, "执行情况待核实")
	}
}

func TestFollowupSummaryUsesOnlyConfirmedCurrentDeviceVersion(t *testing.T) {
	prev := conversation{Original: "NSAG 登录失败，如何排查", Site: catalog.Observations{
		{ProductID: "nsag", ObjectRef: "nsag-1", Version: "7.0.29.1", Role: "previous", VersionStatus: "confirmed", Source: "m1"},
		{ProductID: "nsag", ObjectRef: "nsag-1", Version: "7.0.29.2", Role: "current", VersionStatus: "confirmed", Source: "m2"},
	}}
	summary := prev.followupSummary("请转研发")
	require.Contains(t, summary, "登录失败")
	require.Contains(t, summary, "7.0.29.2")
	require.NotContains(t, summary, "7.0.29.1")
	prev.Original = "第一台 NSAG 7.0.29.1 登录失败"
	prev.Site = prev.Site[1:]
	prev.Site[0].ObjectRef = "f6fdb8f2-01e4-41f6-9a56-227625c718d1"
	summary = prev.followupSummary("请转研发")
	require.NotContains(t, summary, "第一台")
	require.Contains(t, summary, "7.0.29.2")
	prev.Site[0].VersionStatus = "conflict"
	require.NotContains(t, prev.followupSummary("请转研发"), "7.0.29.")
}

func TestHandoffNamesOneRecentlyAnsweredProblem(t *testing.T) {
	device := catalog.Observation{ProductID: "nsag", ObjectRef: "nsag-1", Source: "msg"}
	prev := conversation{ReplyID: "r", AskedAt: 100, LastGuidance: "核对系统日志", Site: catalog.Observations{device}}
	require.True(t, prev.handoffRequest(ingress.Message{Text: "NSAG，刚才这个问题请转研", CreatedAt: 101}))
	for _, text := range []string{"NSAG 另一台刚才这个问题请转研", "CA 刚才这个问题请转研", "NSAG 7.0.29.1 刚才这个问题请转研"} {
		require.False(t, prev.handoffRequest(ingress.Message{Text: text, CreatedAt: 101}))
	}
	for _, text := range []string{"就刚才这个问题请转研发", "刚才的问题没解决，麻烦转研发处理。", "还没解决，请帮我转研发。", "这个问题，请转给研发看看"} {
		require.True(t, prev.handoffRequest(ingress.Message{Text: text, CreatedAt: 101}), text)
	}
	for _, text := range []string{"还是不行", "请转研发", "这个问题不用转研发", "刚才那个问题转研发了吗？", "还没解决，转研发，另一个问题也转", "另外一台 NSAG 请转研发", "这个问题是 7.0.29.1，转研", "如果还没解决，请转研"} {
		require.False(t, prev.handoffRequest(ingress.Message{Text: text, CreatedAt: 101}), text)
	}
	m := ingress.Message{Text: "请转研发", Quoted: true, QuotedID: "r", ReplyToBot: true, CreatedAt: 101}
	require.True(t, prev.handoffRequest(m))
	m.QuotedID = "wrong"
	require.False(t, prev.handoffRequest(m))
	m.Text = "刚才这个问题请转研发。"
	require.False(t, prev.handoffRequest(m))
	m.Quoted = false
	m.CreatedAt = 600101
	require.False(t, prev.handoffRequest(m))
	m.CreatedAt = 110
	for _, other := range []catalog.Observation{{ProductID: "nsag", ObjectRef: "nsag-2", Source: "msg"}, {ProductID: "ca", ObjectRef: "ca-1", Source: "msg"}} {
		prev.Site = catalog.Observations{device, other}
		require.False(t, prev.handoffRequest(m))
	}
}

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
