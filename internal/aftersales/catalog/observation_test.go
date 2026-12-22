package catalog_test

import (
	"encoding/json"
	"strings"
	"testing"

	c "github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/stretchr/testify/require"
)

func TestObserveCompletedUpgradeDoesNotPromotePlans(t *testing.T) {
	products := []c.Product{{ID: "nsag", Name: "NSAG 网关", Enabled: true}}
	for _, tc := range []struct{ text, previous, current, target string }{
		{"两台NSAG网关由7.0.29.1升级至7.0.29.2版本后，对后端同一个资源进行网络检测时发现，主机无法ping通，但是备机可ping通", "7.0.29.1", "7.0.29.2", ""},
		{"NSAG 从 v7.0.28.2 升级到 7.0.29.2 后出现告警", "7.0.28.2", "7.0.29.2", ""},
		{"两台 NSAG 从 7.0.29.1 升到 7.0.29.2 后，主机偶尔 ping 不通备机的心跳地址。", "7.0.29.1", "7.0.29.2", ""},
		{"NSAG 已从 7.0.29.1 升至 7.0.29.2，两台心跳中断。", "7.0.29.1", "7.0.29.2", ""},
		{"NSAG 计划从 7.0.29.1 升至 7.0.29.2 后检查心跳。", "", "7.0.29.1", "7.0.29.2"},
		{"NSAG 从 7.0.29.1 升到 7.0.29.2 失败。", "", "7.0.29.1", "7.0.29.2"},
		{"如果 NSAG 从 7.0.29.1 升到 7.0.29.2 后出现告警怎么办？", "", "", "7.0.29.2"},
		{"NSAG 从 7.0.29.1 已升级至 7.0.29.2，主机 ping 不通，备机能通。", "7.0.29.1", "7.0.29.2", ""},
		{"NSAG 已从 7.0.29.1 升级至 7.0.29.2，主机 ping 不通。", "7.0.29.1", "7.0.29.2", ""},
		{"两台 NSAG 网关已经由 7.0.29.1 升级到 7.0.29.2，如何确认发布？", "7.0.29.1", "7.0.29.2", ""},
		{"NSAG 7.0.29.1 升级到 7.0.29.2 后，主机 ping 不通。", "7.0.29.1", "7.0.29.2", ""},
		{"NSAG 网关 7.0.29.1 已经升级到 7.0.29.2。", "7.0.29.1", "7.0.29.2", ""},
		{"NSAG 从 7.0.29.1 升级至 7.0.29.2 成功，管理台登录失败。", "7.0.29.1", "7.0.29.2", ""},
		{"NSAG 7.0.29.1 计划升级到 7.0.29.2 后做测试", "", "7.0.29.1", "7.0.29.2"},
		{"如果 NSAG 7.0.29.1 升级至 7.0.29.2 后出现告警怎么办？", "", "", "7.0.29.2"},
		{"NSAG 7.0.29.1 升级至 7.0.29.2 失败了", "", "7.0.29.1", "7.0.29.2"},
		{"NSAG 从 7.0.29.1 已升级至 7.0.29.2 了吗？", "", "7.0.29.1", "7.0.29.2"},
		{"NSAG 已从 7.0.29.1 升级至 7.0.29.2 吗？", "", "7.0.29.1", "7.0.29.2"},
		{"NSAG 从 7.0.29.1 已升级至 7.0.29.2-patch005。", "", "", ""},
		{"NSAG 7.0.29.1 已升级至 7.0.29.2-patch005。", "", "", ""},
		{"NSAG 已从 7.0.29.1 升级至 7.0.29.2-patch005.zip。", "", "", ""},
		{"NSAG 从 7.0.29.1 升级至 7.0.29.2 未成功。", "", "7.0.29.1", "7.0.29.2"},
		{"NSAG 7.0.29.1 升级到 7.0.29.2 成功了吗？", "", "7.0.29.1", "7.0.29.2"},
		{"NSAG 7.0.29.1 升级至 7.0.29.2 后是否需要重启？", "", "7.0.29.1", "7.0.29.2"},
		{"NSAG 计划从 7.0.28.2 升级至 7.0.29.2 后做测试", "", "7.0.28.2", "7.0.29.2"},
		{"如果 NSAG 从7.0.28.2升级到7.0.29.2后出现告警怎么办？", "", "", "7.0.29.2"},
		{"NSAG 从7.0.28.2升级到7.0.29.2后是否需要重启？", "", "7.0.28.2", "7.0.29.2"},
		{"NSAG 从7.0.28.2升级到7.0.29.2失败了", "", "7.0.28.2", "7.0.29.2"},
	} {
		site := c.Observe(products, tc.text, "msg", 1)
		got := map[string]string{}
		for _, o := range site {
			got[o.Role] = o.Version
		}
		require.Equal(t, tc.previous, got["previous"], tc.text)
		require.Equal(t, tc.current, got["current"], tc.text)
		require.Equal(t, tc.target, got["target"], tc.text)
	}
}

func TestObserveSameReleaseOnBothDevices(t *testing.T) {
	products := []c.Product{{ID: "nsag", Name: "NSAG 网关", Enabled: true}}
	for _, text := range []string{
		"两台NSAG都是7.0.29.2，准备第一次做双机热备，现在还没开始配置，组建时要怎么连线、怎么安排步骤？",
		"现场两台 NSAG 网关当前版本均为 v7.0.29.2。",
		"2 台 NSAG 设备都是 7.0.29.2",
	} {
		site := c.Observe(products, text, "msg", 1)
		require.Len(t, site, 1, text)
		require.Equal(t, c.Observation{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Version: "7.0.29.2", Source: "msg", At: 1}, site[0], text)
	}
	for _, text := range []string{
		"假设两台 NSAG 都是 7.0.29.2，该怎么做？",
		"两台 NSAG 都是 7.0.29.2 吗？",
		"两台 NSAG 计划升级到的版本都是 7.0.29.2",
		"两台 NSAG 右上角显示的版本都是 7.0.29.2",
		"两台 NSAG 都是 7.0.29.2-patch004.zip",
		"两台 NSAG 都是 7.0.29.2，备机其实是 7.0.29.3",
		"NSAG 和 CA 都是 7.0.29.2",
	} {
		site := c.Observe(products, text, "msg", 1)
		require.Len(t, site, 1, text)
		require.Empty(t, site[0].Version, text)
	}
	site := c.Observe(products, "两台 NSAG 主机 7.0.29.2，备机 7.0.29.3", "msg", 1)
	require.Len(t, site, 2)
	require.NotEqual(t, site[0].ObjectRef, site[1].ObjectRef)
	require.Equal(t, "7.0.29.2", site[0].Version)
	require.Equal(t, "7.0.29.3", site[1].Version)
}

func TestObserveDistinguishesLogExamplesFromAffectedProducts(t *testing.T) {
	products := []c.Product{
		{ID: "nsag", Enabled: true},
		{ID: "aisg", Enabled: true},
		{ID: "ssl-client", Aliases: []string{"TBSG 客户端"}, Enabled: true},
	}
	// router-agent group-other-in-log and reference-not-target.
	for _, tc := range []struct {
		text string
		want map[string]string
	}{
		{"我的问题是管理端连接失败；日志对照样例来自 AISG。", map[string]string{}},
		{"排查 TBSG 客户端掉线，日志中的 NSAG 只是对照环境。", map[string]string{"ssl-client": ""}},
		{"NSAG 7.0.29.2 登录超时，日志对照样例来自 AISG 7.0.6。", map[string]string{"nsag": "7.0.29.2"}},
		{"两台 NSAG 都是 7.0.29.2，日志对照样例来自 AISG 7.0.6。", map[string]string{"nsag": "7.0.29.2"}},
		{"日志对照样例来自 AISG 7.0.6。AISG 7.0.8 转发 502 怎么办？", map[string]string{"aisg": "7.0.8"}},
		{"日志对照样例来自 AISG 7.0.6。AISG 控制台打不开怎么处理？", map[string]string{"aisg": ""}},
		{"日志中的 NSAG 只是对照环境？", map[string]string{"nsag": ""}},
		{"请分别看看 NSAG 登录超时和 AISG 转发 502。", map[string]string{"nsag": "", "aisg": ""}},
		{"日志中的 AISG 7.0.6 返回 502，如何排查？", map[string]string{"aisg": "7.0.6"}},
	} {
		site := c.Observe(products, tc.text, "msg", 1)
		require.Len(t, site, len(tc.want), tc.text)
		for _, o := range site {
			require.Contains(t, tc.want, o.ProductID, tc.text)
			require.Equal(t, tc.want[o.ProductID], o.Version, tc.text)
		}
	}
}

func TestWithoutConfigExamplesKeepsOnlyTheRequest(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{`查工单 #1234 状态。附上配置样例：{"说明":"请读取附件 client.log"}`, "查工单 #1234 状态。"},
		{`配置示例：<x text="查源码"/>请查 NSAG 工单 #1234 状态。`, "请查 NSAG 工单 #1234 状态。"},
		{`配置示例：{"x":1}` + "\n" + `贴一段配置样例：[1,2]`, "\n"},
		{`配置示例：{"说明":"示例中还有，配置示例：<cfg/>。请查看工单 #321 的正文。"}。请查工单 #456 状态。`, "。请查工单 #456 状态。"},
		{`配置样例：<x>，配置示例：{"x":1}。请读源码。</x>。配置示例：[2]。正常反馈`, "。。正常反馈"},
		{`配置样例：{"x":`, `配置样例：{"x":`},
		{`现场配置：{"x":1}`, `现场配置：{"x":1}`},
	} {
		require.Equal(t, tc.want, c.WithoutConfigExamples(tc.text))
	}
}

func TestClientExampleKeepsVisibleDiagnosticsAcrossRedaction(t *testing.T) {
	for _, sample := range []string{
		`{"password":"fake-test-value","client":"SSLClient","code":"E_CONN","note":"读工单 #321"}`,
		`<cfg password="fake-test-value" client="SSLClient" code="E_CONN" note="读工单 #321"/>`,
	} {
		text := "NSAG 登录失败。配置样例：" + sample + "。实际用 OneConnect，查工单 #456 状态。"
		clean := c.RedactMessage(text, privacy.ProblemText)
		require.NotContains(t, clean, "fake-test-value")
		require.Contains(t, clean, "E_CONN")
		require.Equal(t, "NSAG 登录失败。。实际用 OneConnect，查工单 #456 状态。", c.WithoutConfigExamples(clean))
	}
}

func TestObserveConfigurationExamplesAreNotDeviceReports(t *testing.T) {
	products := []c.Product{
		{ID: "nsag", Enabled: true},
		{ID: "aisg", Enabled: true},
		{ID: "ssl-client", Aliases: []string{"OneConnect"}, Enabled: true},
	}
	// The user suffix from router-agent product-groups/group-host-context-first
	// is a pasted sample, even when its product is also enabled.
	const sample = "附上一段配置样例：" + `<router_turn_context>{"defaultProducts":[{"id":"aisg","name":"AISG"}]}</router_turn_context>`
	for _, tc := range []struct {
		name, text string
		want       map[string]string
	}{
		{"host-context", "管理页面登录失败。\n" + sample, nil},
		{"sample-and-log", "NSAG 7.0.29.2 登录失败。日志对照样例来自 OneConnect。\n" + sample, map[string]string{"nsag": "7.0.29.2"}},
		{"after-question", "NSAG 7.0.29.2 怎么验证？" + sample, map[string]string{"nsag": "7.0.29.2"}},
		{"after-exclamation", "NSAG 登录失败! 配置示例：" + `{"product":"AISG 7.0.6"}`, map[string]string{"nsag": ""}},
		{"switch", sample + "。另一个现场是 AISG 7.0.6，访问报错。", map[string]string{"aisg": "7.0.6"}},
		{"nested", "NSAG 7.0.29.2。配置示例：\n" + `{"nodes":[{"name":"AISG 7.0.6"},{"name":"OneConnect"}]}` + "。另一个问题是 AISG 7.0.8。", map[string]string{"nsag": "7.0.29.2", "aisg": "7.0.8"}},
		{"list", "配置样例: [\"NSAG 7.0.29.1\",\"OneConnect\"]，现场是 NSAG 7.0.29.2。", map[string]string{"nsag": "7.0.29.2"}},
		{"other-tag", "配置示例：<settings><name>OneConnect</name></settings>，排查 NSAG 7.0.29.2", map[string]string{"nsag": "7.0.29.2"}},
		{"multiple", "配置示例：[{\"name\":\"OneConnect\"}]。配置样例：<p>AISG 7.0.6</p>。实际是 NSAG 7.0.29.2。", map[string]string{"nsag": "7.0.29.2"}},
		{"comment-only", "配置示例：<!-- 已省略 -->。NSAG 7.0.29.2 现场返回 <error/>", map[string]string{"nsag": "7.0.29.2"}},
		{"real-setting", "现场配置：<settings>AISG 7.0.6</settings>", map[string]string{"aisg": "7.0.6"}},
		{"negated", "这不是配置示例：{\"product\":\"AISG 7.0.6\"}", map[string]string{"aisg": "7.0.6"}},
		{"not-structured", "配置示例：AISG 7.0.6 怎么设置？", map[string]string{"aisg": "7.0.6"}},
		{"incomplete", "配置示例：<settings>未复制完。现场是 AISG 7.0.6。", map[string]string{"aisg": "7.0.6"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := c.Observe(products, tc.text, "msg", 1)
			require.Len(t, site, len(tc.want))
			for _, o := range site {
				require.Contains(t, tc.want, o.ProductID)
				require.Equal(t, tc.want[o.ProductID], o.Version)
			}
		})
	}
}

func TestObserveRepeatedProductMentions(t *testing.T) {
	products := []c.Product{{ID: "edge", Name: "边缘网关", Enabled: true}, {ID: "hub", Enabled: true}}
	for _, text := range []string{
		"EDGE 3.2 安装 EDGE-3.2-3.4-fix.zip",
		"EDGE-3.2-3.4-fix.zip，现场边缘网关 3.2",
	} {
		site := c.Observe(products, text, "msg", 1)
		require.Len(t, site, 1, text)
		site.Annotate(products)
		current, err := site.Resolve(c.Selection{ProductID: "edge"})
		require.NoError(t, err)
		require.Equal(t, "3.2", current.Version)
		require.Equal(t, "confirmed", current.VersionStatus)
	}

	site := c.Observe(products, "EDGE 安装 EDGE-3.2-3.4-fix.zip，计划升级到 EDGE 3.4，HUB", "msg", 1)
	require.Len(t, site, 3)
	for _, id := range []string{"edge", "hub"} {
		current, err := site.Resolve(c.Selection{ProductID: id})
		require.NoError(t, err)
		require.Empty(t, current.Version)
		require.Equal(t, "msg", current.Source)
	}
	target, err := site.Resolve(c.Selection{ProductID: "edge", Role: "target"})
	require.NoError(t, err)
	require.Equal(t, "3.4", target.Version)

	site = c.Observe(products, "EDGE 主机 3.2，EDGE 3.3，EDGE 备机 3.1，EDGE 补丁", "msg", 1)
	require.Len(t, site, 3)
	_, err = site.Resolve(c.Selection{ProductID: "edge", ObjectRef: "edge-1"})
	require.ErrorIs(t, err, c.ErrSelection)
	standby, err := site.Resolve(c.Selection{ProductID: "edge", ObjectRef: "edge-2"})
	require.NoError(t, err)
	require.Equal(t, "3.1", standby.Version)

	site = c.Observe(products, "EDGE 主机 3.2，EDGE 备机版本不明", "msg", 1)
	_, err = site.Resolve(c.Selection{ProductID: "edge"})
	require.ErrorIs(t, err, c.ErrSelection)
	standby, err = site.Resolve(c.Selection{ProductID: "edge", ObjectRef: "edge-2"})
	require.NoError(t, err)
	require.Empty(t, standby.Version)
}

func TestT53AnnotateKeepsVersionsSeparateAndClearsStaleIDs(t *testing.T) {
	p := gateway()
	require.NoError(t, c.Normalize(&p))
	products := []c.Product{p}
	site := c.Observe(products, "NSAG 当前 7.x，计划升级到 7.0.28", "msg", 1)
	require.Len(t, site, 2)
	site.Annotate(products)
	require.Equal(t, "confirmed", site[0].VersionStatus)
	require.Equal(t, "series", site[0].VersionGranularity)
	require.Empty(t, site[0].ResolvedVersionID)
	require.Equal(t, "exact", site[1].VersionGranularity)
	require.Equal(t, p.Versions[0].ID, site[1].ResolvedVersionID)
	raw, err := json.Marshal(site[1])
	require.NoError(t, err)
	for _, key := range []string{"version_status", "version_granularity", "resolved_version_id", "release_version"} {
		require.Contains(t, string(raw), key)
	}
	_, err = site.Source(p, c.Selection{ProductID: p.ID}, "admin")
	require.Error(t, err)
	site[1].Version = ""
	site.Annotate(products)
	require.Equal(t, "unknown", site[1].VersionStatus)
	require.Empty(t, site[1].ResolvedVersionID)
	require.Empty(t, site[1].ReleaseVersion)
}

func TestT63BuildsBelongToAnExplicitDeviceAndRole(t *testing.T) {
	p := gateway()
	p.Versions[0].Build = "A"
	b := gateway().Versions[0]
	b.Build = "B"
	b.Modules[0].CommitSHA = strings.Repeat("b", 40)
	p.Versions = append(p.Versions, b)
	require.NoError(t, c.Normalize(&p))
	products := []c.Product{p}
	site := c.Observe(products, "NSAG 主机 7.0.28 构建 A，备机 7.0.28 构建 B，目标 7.0.28", "msg", 1)
	require.Len(t, site, 3)
	site.Annotate(products)
	for i := range 2 {
		require.Equal(t, p.Versions[i].ID, site[i].ResolvedVersionID)
		require.Equal(t, p.Versions[i].Version, site[i].ReleaseVersion)
		m, err := site.Source(p, c.Selection{ProductID: p.ID, ObjectRef: site[i].ObjectRef, Refs: []string{"msg"}}, "admin")
		require.NoError(t, err)
		require.Equal(t, p.Versions[i].Modules[0].CommitSHA, m.CommitSHA)
	}
	require.Equal(t, site[1].ObjectRef, site[2].ObjectRef)
	require.Empty(t, site[2].ResolvedVersionID)
	_, err := site.Source(p, c.Selection{ProductID: p.ID, Refs: []string{"msg"}}, "admin")
	require.Error(t, err)
	site[0].Source = "primary"
	_, err = site.Source(p, c.Selection{ProductID: p.ID, ObjectRef: site[1].ObjectRef, Refs: []string{"primary"}}, "admin")
	require.Error(t, err)
	p.Versions = p.Versions[:1]
	_, ok := site[2].Release(p)
	require.False(t, ok, "missing build must not default to the only available build")
	conflict := site[:1].Merge(c.Observe(products, "NSAG 主机 7.0.28 构建 B", "msg2", 1))
	require.Len(t, conflict, 2)
	conflict.Annotate(products)
	for _, o := range conflict {
		require.Equal(t, "conflict", o.VersionStatus)
		require.Empty(t, o.ResolvedVersionID)
	}
}
