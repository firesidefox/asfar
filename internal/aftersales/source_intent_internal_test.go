package aftersales

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSourceRequestUsesLatestExplicitIntent(t *testing.T) {
	for _, tc := range []struct {
		question string
		answers  []string
		want     bool
	}{
		{"请定位 ERR_RUN 的源码位置。", nil, true},
		{"不要查工单，查询代码位置。", nil, true},
		{"定位源码里的 ERR_RUN，不要修改源码。", nil, true},
		{"不要改客户端源码，只定位 ERR_RUN。", nil, true},
		{"不要看工单，请帮我查网关源码。", nil, true},
		{"请不要修改源码。", nil, false},
		{"源码不要改，先看使用手册。", nil, false},
		{"使用时出现 ERR_RUN。", nil, false},
		{"请不要查询源码，先说配置。", nil, false},
		{"先不要看源码。", nil, false},
		{"不要读源码。", nil, false},
		{"不需要查网关源码。", nil, false},
		{"无需查看客户端的源码。", nil, false},
		{"别再去看 NSAG 网关的源代码。", nil, false},
		{"不要查阅 OneConnect 客户端源码，先查手册。", nil, false},
		{"网关源码暂时不要看。", nil, false},
		{"源码先不用查了。", nil, false},
		{"别查 VPN 的源代码。", nil, false},
		{"Do not search the source code.", nil, false},
		{"请定位源码。", []string{"不用查源码。", "报错信息是 ERR_RUN。"}, false},
		{"请定位源码。", []string{"先不要看源码。", "报错信息是 ERR_RUN。"}, false},
		{"请定位源码。", []string{"先不要看源码。", "也不要修改源码。"}, false},
		{"请定位源码。", []string{"也不要修改源码。"}, true},
		{"请定位源码。", []string{"先不要看源码。", "现在查一下网关源码。"}, true},
		{"请定位源码。", []string{"别查代码。"}, false},
		{"暂时不必查源码。", []string{"现在查一下源码。"}, true},
	} {
		tools := turnTools{question: tc.question, answers: tc.answers}
		require.Equal(t, tc.want, tools.sourceRequested(), "%s %v", tc.question, tc.answers)
	}
}
