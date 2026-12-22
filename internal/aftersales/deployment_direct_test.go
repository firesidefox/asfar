package aftersales

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/stretchr/testify/require"
)

func TestDirectDeploymentPlanInventoryAfterDeliveredPlan(t *testing.T) {
	products := []catalog.Product{{ID: "nsag", Name: "NSAG 网关", Enabled: true, Versions: []catalog.Version{
		{ID: "a", Version: "7.0.29.2", Status: "active"},
	}}}
	const first = "两台 NSAG 7.0.29.2 首次组热备，连线和步骤怎么安排？"
	const current = "接着问刚才的热备，两台 NSAG 7.0.29.2 还没接线，进场前要预留哪些接口和地址？"
	for _, tc := range []struct {
		prev, last, question string
		facts                []string
		want                 bool
	}{
		{first, loadCheck, current, nil, true},
		{first, "", current, nil, false},
		{first, loadCheck, current, []string{"备机还在用"}, false},
		{first, loadCheck, current + "要跨交换机。", nil, false},
		{first, loadCheck, current + "如何切换？", nil, false},
		{first, loadCheck, current + "现网主机不通。", nil, false},
		{first, loadCheck, strings.Replace(current, "7.0.29.2", "", 1), nil, false},
		{strings.Replace(first, "首次", "", 1), loadCheck, current, nil, false},
		{first + "主机在用。", loadCheck, current, nil, false},
	} {
		site := catalog.Observe(products, tc.question, "now", 2)
		site.Annotate(products)
		tools := turnTools{service: &Service{}, question: tc.question, message: tc.question, site: site}
		p := modelInput{Message: tc.question, MessageRef: "now", Site: site, LastReply: tc.last,
			Previous: &previousCase{Original: tc.prev, Facts: tc.facts}}
		require.Equal(t, tc.want, tools.directDeploymentPlan(p), tc)
	}
}

func TestDirectDeploymentPlanRequiresAnIndependentPlanningQuestion(t *testing.T) {
	products := []catalog.Product{{ID: "nsag", Name: "NSAG 网关", Enabled: true, Versions: []catalog.Version{
		{ID: "a", Version: "7.0.29.2", Status: "active"},
		{ID: "b", Version: "7.0.28.9", Status: "active"},
	}}}
	eligible := func(text, source string) bool {
		site := catalog.Observe(products, text, source, 1)
		site.Annotate(products)
		tools := turnTools{service: &Service{}, question: text, message: text, site: site}
		return tools.directDeploymentPlan(modelInput{Message: text, MessageRef: "now", Site: site})
	}
	const steps = "两台 NSAG 都是 7.0.29.2，准备第一次做双机热备，现在还没开始配置，组建时要怎么连线、怎么安排步骤？"
	const reserve = "两台 NSAG 7.0.29.2 还没接线，目标是首次组热备。进场前要留哪些接口和地址？怎样避免组建时影响原有业务？"
	for _, text := range []string{
		steps, reserve,
		"两台 NSAG 7.0.29.2 打算首次搭建热备，接线和操作步骤有什么建议？",
		"现场两台 NSAG 网关当前版本均为 v7.0.29.2，第一次做双机热备，连线及实施流程如何安排？",
		"两台 NSAG 7.0.29.2 还没有接线，首次组建热备，进场前需要预留哪些接口和 IP 地址？",
		"2 台 NSAG 设备都是 7.0.28.9，首次组建双机热备，接线和部署流程怎么安排？",
		"两台 NSAG 7.0.28.9 首次组热备，进场前要预留哪些接口和地址？如何保护原有业务？",
		"NSAG 7.0.29.2 两台还没接线，首次组建热备，进场前应预留哪些接口和地址？",
	} {
		require.True(t, eligible(text, "now"), text)
	}
	require.False(t, eligible(steps, "old"))
	for _, text := range []string{
		strings.Replace(steps, "7.0.29.2", "7.0.29.9", 1),
		strings.Replace(steps, "7.0.29.2", "7.0.29.2-patch005", 1),
		strings.Replace(steps, "7.0.29.2", "7.0.29", 1),
		strings.Replace(steps, "第一次做双机热备", "第一次做双机热备或自负载", 1),
		strings.Replace(steps, "准备第一次做", "不做", 1),
		"一台 NSAG 7.0.29.2，另一台还没确定，首次组热备，怎么接线、怎么安排步骤？",
		"两台 NSAG 7.0.29.2 已经组建热备，换机还没接线，接线和地址怎么安排？",
		"两台 NSAG 7.0.29.2 首次组热备，接口地址不通，请给排查步骤。",
		"两台 NSAG 7.0.29.2 还没接线，首次组热备，怎么接线和分配地址？只要地址。",
		"两台 NSAG 7.0.29.2 首次组热备，进场前要留哪些接口和地址？已有一端在线。",
		reserve + "怎么排查心跳超时？", reserve + "先帮我重启。", reserve + "一台已上线。",
		steps + "管理口和心跳口可以共用吗？", steps + "禁止停机。", steps + "两边配置存在差异。",
		steps + "我还需要手册链接。", steps + "另外请给具体回滚命令。", steps + "还要配置反向代理。",
		steps + "接口地址已经发生冲突。", steps + "请直接修改管理地址。", reserve + "两边有些接口被占用。",
		reserve + "想咨询 VPN 业务接线。", reserve + "心跳接口接线要跨网段。", steps + "接口数量有限。",
		steps + "请给管理台登录步骤。", reserve + "请给证书导入流程。", steps + "反代资源发布步骤怎么安排？",
		steps + "热备的业务口已经投产。", steps + "热备接线要几根网线？",
	} {
		require.False(t, eligible(text, "now"), text)
	}
}
