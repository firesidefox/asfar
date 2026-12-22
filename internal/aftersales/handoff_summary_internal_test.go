package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/stretchr/testify/require"
)

func TestHandoffQuotesOnlyAnAttributableLastReport(t *testing.T) {
	prev := conversation{
		Original:     "NSAG 两台网关 ping 同一后端，主机不通，备机能通。",
		Site:         catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Source: "one", Role: "current"}},
		LastGuidance: "建议重试后查看日志。", Recent: []string{"其他对话中的个人信息"},
	}
	const old = "后端确认已发出响应，主机没有收到回包。"
	for _, last := range []string{old, "之前看到的响应是备机的。", "后端收到了主机的请求，但没看到响应。"} {
		prev.Facts = []string{old, last}
		summary := prev.followupSummary("刚才的问题请转研发")
		require.Contains(t, summary, "提问人补充「"+last+"」")
		require.NotContains(t, summary, prev.LastGuidance)
		require.NotContains(t, summary, prev.Recent[0])
		if last != old {
			require.NotContains(t, summary, old)
		}
	}
	for _, last := range []string{
		"7.0.29.2", "主机", "组建时的配置基准：备机", "2", "刚才第 2 步怎么做？",
		"如果后端收到了主机的请求，怎么办？", "后端是否已发出响应待核实", "请检查路由",
		"之前说错了", "AISG 登录仍然失败", "后端收到主机请求，另一个问题需要处理。",
		"张某，后端已收到请求。", "后端已收到请求，电话 13800000000", "后端已收到请求，账号: admin",
		"后端收到请求，token=secret", "后端已收到请求，源 10.0.0.2", "后端已收到请求，@某人",
		"后端收到请求，已通知研发", "后端收到请求，支持此功能", "后端收到请求。\n请切换主备。",
	} {
		prev.Facts = []string{old, last}
		require.NotContains(t, prev.followupSummary("刚才的问题请转研发"), "提问人补充", last)
	}
	for _, tc := range []struct{ question, report string }{
		{prev.Original, old},
		{"NSAG 执行命令报错，怎么排查？", "只有这条命令报错，业务访问正常。"},
		{"NSAG 首次组建热备，接口如何接线？", "主机正在承载业务。"},
	} {
		prev.Original, prev.Facts = tc.question, []string{tc.report}
		require.Equal(t, tc.report, prev.handoffReport())
		prev.Original = "NSAG 管理台登录失败，怎么办？"
		require.Empty(t, prev.handoffReport())
	}
	prev.Facts = []string{"按刚才的步骤操作后还是报错。"}
	prev.Pictures = []picture{{}}
	require.Empty(t, prev.handoffReport())
	prev.Pictures = nil
	prev.Site = append(prev.Site, catalog.Observation{ProductID: "aisg", ObjectRef: "aisg-1", Source: "two"})
	require.NotContains(t, prev.followupSummary("刚才的问题请转研发"), "提问人补充")
}
