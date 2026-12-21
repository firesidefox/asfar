package aftersales

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadTicketOnlyForThisMessageAndOneNamedFile(t *testing.T) {
	for _, tc := range []struct {
		message    string
		live, body bool
		file       string
	}{
		{"请帮我查看工单 #1234 的正文和附件 server.log", true, true, "server.log"},
		{"读取工单号：1234 的处理记录", true, true, ""},
		{"#1234 什么状态？", true, false, ""},
		{"只看 #1234 的状态，不要读正文和附件 x.log", true, false, ""},
		{"#1234 的附件有 a.log，读一下正文", true, true, ""},
		{"#1234 请读取附件 a.log 和 b.log", true, false, ""},
		{"#1234 请读取附件 ../a.log", true, false, ""},
		{"#1234 读取附件 a.log.bak", true, false, ""},
		{"#1234 请读取附件 GW.LOG。", true, false, "GW.LOG"},
		{"#1234 请查看附件「设备-1.TxT」", true, false, "设备-1.TxT"},
		{"#1234 请读取附件 GW.LOG 和 b.txt", true, false, ""},
		{"#1234 请读取附件 GW.LOG.BAK", true, false, ""},
		{"#1234 请读取附件 GW.Txt.gz", true, false, ""},
		{"#1234 请读取附件 GW.ZIP", true, false, ""},
		{"#1234 附件 GW.LOG 的名字对吗？", true, false, ""},
		{"#1234 暂时不读附件 GW.LoG", true, false, ""},
		{"#1234 和 #4321 分别读一下附件 abc.log", false, false, ""},
		{"#12345 读取工单正文", false, false, ""},
		{"#1234abc 读取工单正文", false, false, ""},
		{"#1234 不要再查了", false, false, ""},
		{"工单 #1234 不要查询。", false, false, ""},
		{"请勿查询工单 #1234", false, false, ""},
		{"请先不要看工单 #1234。", false, false, ""},
		{"#1234 不要再查状态，先排查配置。", false, false, ""},
		{"不要去看 #1234，先看安装手册。", false, false, ""},
		{"工单 #1234 的实时状态先不查。", false, false, ""},
		{"#1234 先不查看当前进度。", false, false, ""},
		{"#1234 只看离线索引。", false, false, ""},
		{"#1234 请离线查询。", false, false, ""},
		{"#1234 只查本地缓存。", false, false, ""},
		{"#1234 只看本地记录。", false, false, ""},
		{"#1234 仅查离线工单记录。", false, false, ""},
		{"#1234 只在本地查一下。", false, false, ""},
		{"#1234 暂时不要在线查，先看本地。", false, false, ""},
		{"#1234 先别去线上查。", false, false, ""},
		{"#1234 先读取正文和附件 a.log，但禁止在线查询。", false, false, ""},
		{"#1234 请不要查单，先看看配置。", false, false, ""},
		{"#1234 不要查单点登录配置，只查工单状态。", true, false, ""},
		{"#1234 请在线查看正文和附件 a.log。", true, true, "a.log"},
		{"#1234 请不要查本地索引。", false, false, ""},
		{"#1234 别读离线缓存。", false, false, ""},
		{"#1234 不要查本地工单索引。", false, false, ""},
		{"#1234 请查看正文和附件 a.log，但不要调用 KWS。", false, false, ""},
		{"#1234 不要通过 KWS 联网查询。", false, false, ""},
		{"#1234 别查 KWS，先排除客户端故障。", false, false, ""},
		{"#1234 不使用 redmine 查状态。", false, false, ""},
		{"#1234 查下实时状态，客户端显示离线。", true, false, ""},
		{"只查工单 #1234 的本地索引。", false, false, ""},
		{"#1234 只查索引，不看正文或附件。", false, false, ""},
		{"#1234 请别联网，仅看索引。", false, false, ""},
		{"#1234 请不要查实时工单。", false, false, ""},
		{"NSAG 工单 #1234，先不要查这张工单，只看产品手册。", false, false, ""},
		{"NSAG 工单 #1234，这次先别查它的状态。", false, false, ""},
		{"#1234 暂时不用查看该工单的最新进度。", false, false, ""},
		{"请读取 #1234 的正文和附件 a.log。先不要查这单了。", false, false, ""},
		{"#1234 只查本地。", false, false, ""},
		{"#1234 仅查离线。", false, false, ""},
		{"查 #1234 的状态，不要查这台网关的状态。", true, false, ""},
		{"查 #1234 的状态，不要读这张工单的附件 a.log。", true, false, ""},
		{"只核对 #1234 的进度，别查该工单的正文和附件。", true, false, ""},
		{"只看 #1234 的状态，不用查工单正文。", true, false, ""},
		{"#1234 只查状态，别读这张工单的附件，也不要查它的进度。", false, false, ""},
		{"#1234 与 #4321 只查状态，不要看这张工单的附件。", false, false, ""},
		{"#1234 请查看正文和附件 a.log。取消这次查询。", false, false, ""},
		{"#1234 查看附件 a.log，先暂停查询。", false, false, ""},
		{"取消升级，帮我查 #1234 状态。", true, false, ""},
		{"#1234 不要查状态，正文暂时不要查。", false, false, ""},
		{"#1234 查状态，正文先不要查，帮我读取附件 a.log。", true, false, ""},
		{"查一下 #1234 的状态，先别看附件 a.log。", true, false, ""},
		{"不要看源码，查工单 #1234 的状态。", true, false, ""},
		{"#1234 查看状态，附件暂时不要查。", true, false, ""},
		{"看看第 1234 端口", false, false, ""},
		{`NSAG 登录失败，怎么查？附上一段配置样例：{"说明":"请查看工单 #1234 的正文和附件 server.log。"}`, false, false, ""},
		{`查 NSAG 工单 #1234 状态。配置示例：{"说明":"请读取正文和附件 client.log。"}`, true, false, ""},
		{`NSAG 工单 #1234 状态？配置示例：<query>不要查询工单 #321</query>`, true, false, ""},
		{`NSAG 工单 #1234，请只查本地记录。配置示例：{"说明":"请读取正文和附件 client.log。"}`, false, false, ""},
		{`配置示例：["#4321","请查看附件 example.log。"]。请查看工单 #1234 的正文和附件 site.log。`, true, true, "site.log"},
		{`请读取工单 #1234 的附件 site.log。配置示例：{"说明":"别查工单。"}`, true, false, "site.log"},
		{`请读取工单 #1234 的正文和附件 site.log。配置示例：{"id":"#4321"}。不查了。`, false, false, ""},
		{`请查看工单 #1234 的正文。配置示例：{"说明":"#321"}。再查工单 #4567。`, false, false, ""},
		{`现场配置：{"id":"#1234"}，请查工单状态。`, true, false, ""},
	} {
		t.Run(tc.message, func(t *testing.T) {
			q := IssueQuery{ID: "1234"}
			q.request(tc.message)
			require.Equal(t, tc.live, q.Explicit)
			require.Equal(t, tc.body, q.ReadBody)
			require.Equal(t, tc.file, q.Attachment)
		})
	}
}

func TestIssueQueryIncludesEnumeratedBodyAndAttachment(t *testing.T) {
	q := IssueQuery{ID: "18849"}
	q.request("请查询 NSAG Redmine 工单 #18849 的实时状态、正文和公开处理记录。如果当前无法读取，请明确说明失败原因。")
	require.True(t, q.Explicit)
	require.True(t, q.ReadBody)
	require.Empty(t, q.Attachment)
	q.request("请查询 NSAG 工单 #18849 的状态、正文和附件 agent.log。")
	require.True(t, q.Explicit)
	require.True(t, q.ReadBody)
	require.Equal(t, "agent.log", q.Attachment)
	q.request("请查询 NSAG 工单 #18849 的状态，正文和附件暂时不要查。")
	require.True(t, q.Explicit)
	require.False(t, q.ReadBody)
	require.Empty(t, q.Attachment)
}

func TestAdjacentTicketMentionsNeverOpenLiveAccess(t *testing.T) {
	for _, text := range []string{"#12#34", "#12＃34", "＃12工单号34", "#12#12", "/issues/12#34"} {
		for _, id := range []string{"12", "34"} {
			q := IssueQuery{ID: id}
			q.request("读取" + text + "正文和附件 a.log")
			require.False(t, q.Explicit, text)
			require.False(t, q.ReadBody, text)
			require.Empty(t, q.Attachment, text)
		}
	}
}

func TestIssueReadingRestrictionsApplyAcrossWholeMessage(t *testing.T) {
	for _, message := range []string{
		"#12 查看处理记录但不读正文和附件 a.log",
		"#12 读取正文和附件 a.log？这次仅查状态",
		"只核对工单 #12 的当前状态，正文和附件 a.log 不必读取",
		"#12 先别看正文，请核对附件 a.log",
		"仅查看 #12 状态及正文和附件 a.log",
		"#12 查看工单状态，正文和附件 a.log 留待以后",
	} {
		t.Run(message, func(t *testing.T) {
			q := IssueQuery{ID: "12"}
			q.request(message)
			require.True(t, q.Explicit)
			require.False(t, q.ReadBody)
			require.Empty(t, q.Attachment)
		})
	}
	q := IssueQuery{ID: "12"}
	q.request("请读工单 #12 正文，查看附件 a.log")
	require.True(t, q.ReadBody)
	require.Equal(t, "a.log", q.Attachment)
	q.request("别查 #12")
	require.False(t, q.Explicit)
	require.False(t, q.ReadBody)
	require.Empty(t, q.Attachment)
}
