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
		{"请定位代码 ERR_RUN。", nil, true},
		{"Please check the source code for ERR_RUN.", nil, true},
		{"定位源码里的 ERR_RUN，不要修改源码。", nil, true},
		{"不要改客户端源码，只定位 ERR_RUN。", nil, true},
		{"不要看工单，请帮我查网关源码。", nil, true},
		{"请不要修改源码。", nil, false},
		{"源码不要改，先看使用手册。", nil, false},
		{"使用时出现 ERR_RUN。", nil, false},
		{"现场没有源码快照，dispatchLogin 仍报错。", nil, false},
		{"源码由研发保管，请看手册。", nil, false},
		{"我没有源码，请你帮我查 SPA 源码。", nil, true},
		{"请勿访问源码。", nil, false},
		{"请定位源码。", []string{"只按手册排查。", "补充一下，现场没有源码。"}, false},
		{"请定位源码。", []string{"先不查源码。", "我没有源码，只有这个报错。"}, false},
		{"请定位源码。", []string{"只按手册排查。", "现在查一下源码。"}, true},
		{"请查发布版源码，不查源码快照。", nil, true},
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
