package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/stretchr/testify/require"
)

func TestContinuationTopicSeparatesIndependentQuestionsFromReportedResults(t *testing.T) {
	for _, tc := range []struct {
		name, previous, reply, question, followUp string
	}{
		{
			"certificate",
			"NSAG 升级路线发我", "在已通过证书 SSO 登录的浏览器中打开查询页。",
			"反向代理配了 SM2 站点证书，为什么浏览器抓包看到的还是 RSA 证书？",
			"接着问反向代理配了 SM2 站点证书、浏览器握手却拿到 RSA 的情况。先从哪两处对照？",
		},
		{
			"client",
			"PPS 报连接池超时，怎么调？", "先区分通用客户端和专用客户端。",
			"未安装 SPA 客户端，IP 也没在放行名单，telnet 资源端口仍然通，是 SPA 失效了吗？",
			"我在验收 SPA，测试机没装客户端，目前只测了 telnet 资源端口能通。下一步用什么业务请求做对照？",
		},
		{
			"request",
			"上游最大并发长连接数量是不是活动连接上限？", "关注业务请求延迟。",
			"我在 NSAG 集群自负载页面看到开关已经打开了，能说明备节点收到请求了吗？",
			"我想验收 NSAG 集群自负载，页面开关已打开，怎样确认备节点真的接到了请求？",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := modelInput{}
			prior := conversation{Original: tc.previous, LastGuidance: tc.reply, LastComposed: true, AskedAt: 100}
			first := ingress.Message{Text: tc.question, CreatedAt: 101}
			if p.continueGuidance(first, prior) != nil {
				t.Error("a generic word from the assistant's reply linked two independent questions")
			}
			prior.Original, prior.LastGuidance = tc.question, "请说明你观察到的实际结果。"
			next := p.continueGuidance(ingress.Message{Text: tc.followUp, CreatedAt: 102}, prior)
			require.NotNil(t, next, "a follow-up should retain the user's own problem")
			require.Equal(t, tc.question, next.Original)
		})
	}
}

func TestContinuationTopicSamePatchRecordIsNotAReleaseObservation(t *testing.T) {
	prev := conversation{
		Original:     "右上角和镜像 tag 都是 7.1.9.2，如何确认打过 patch017？",
		LastGuidance: "请查看升级历史和结果。", LastComposed: true, AskedAt: 100,
	}
	for _, tc := range []struct {
		text string
		keep bool
	}{
		{"升级历史里有成功记录，完整包名是 NSAG-7.1.9.2-patch017。镜像 tag 仍是 7.1.9.2，怎么判断？", true},
		{"升级记录里 NSAG-7.1.9.2-PATCH017 结果失败。", true},
		{"升级历史里 NSAG-7.1.9.2-patch0171 结果成功。", false},
		{"升级历史里 NSAG-7.1.9.3-patch017 结果成功。", false},
		{"升级历史里 NSAG-7.1.9.2-patch018 结果成功。", false},
		{"升级历史里 NSAG-7.1.9.2-patch017 和 patch018 结果成功。", false},
		{"新问题，升级历史里 NSAG-7.1.9.2-patch017 结果成功。", false},
		{"计划安装 NSAG-7.1.9.2-patch017，如何评估？", false},
	} {
		p := modelInput{}
		got := p.continueGuidance(ingress.Message{Text: tc.text, CreatedAt: 102}, prev)
		require.Equal(t, tc.keep, got != nil, tc.text)
		require.Empty(t, p.Site, "a package name is not the installed release")
	}
}

func TestContinuationTopicTracksUserUpdatesAndExcludesCitationTitles(t *testing.T) {
	p := modelInput{}
	prior := conversation{
		Original:     "连接打开后就断开，怎么查？",
		Facts:        []string{"确认走的是 VPN。"},
		LastGuidance: "**请核对后端实际收到的值。**〔nsag · 证书登录与角色权限.md〕",
		LastComposed: true, AskedAt: 100,
	}
	for _, tc := range []struct {
		text string
		keep bool
	}{
		{"vpn 还是断开。", true},
		{"查到了，后端收到的值是空的。", true},
		{"刚才证书登录成功了，权限怎么申请？", false},
		{"另外一个问题，VPN 还是断开。", false},
		{"还是不行。", false},
	} {
		got := p.continueGuidance(ingress.Message{Text: tc.text, CreatedAt: 101}, prior)
		require.Equal(t, tc.keep, got != nil, tc.text)
		if tc.keep {
			require.Equal(t, prior.Facts, got.Facts)
		}
	}
}
