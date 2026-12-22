package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestFailedPacketFollowupNeedsAnUnambiguousProbe(t *testing.T) {
	const original = "两台 NSAG 7.0.29.2 网关 ping 同一后端，备机不通，主机能通。"
	valid := conversation{Original: original, Site: catalog.Observations{{
		ProductID: "nsag", Version: "7.0.29.2", VersionStatus: "confirmed", ObjectRef: "nsag-1", Role: "current",
	}}, Facts: []string{"后端已收到备机请求，但没看到响应。", "后端确认已发出响应，备机没有收到回包。", "之前看到的是主机响应。", "两台的 ICMP 标识和序号都相同。"}}
	require.Contains(t, valid.packetFollowup(), "之前的回包属于主机")
	require.Contains(t, valid.packetFollowup(), "备机入口")
	current := valid.Site[0]
	previous := current
	previous.Role, previous.Version = "previous", "7.0.29.1"
	for _, site := range []catalog.Observations{{previous, current}, {current, previous}} {
		upgraded := valid
		upgraded.Site = site
		require.Equal(t, valid.packetFollowup(), upgraded.packetFollowup())
	}
	for _, alter := range []func(*catalog.Observation){
		func(o *catalog.Observation) { o.ProductID = "other" },
		func(o *catalog.Observation) { o.ObjectRef = "nsag-2" },
		func(o *catalog.Observation) { o.Role = "target" },
		func(o *catalog.Observation) { o.Role = "current" },
		func(o *catalog.Observation) { o.VersionStatus = "conflict" },
	} {
		invalid := valid
		invalid.Site = catalog.Observations{current, previous}
		alter(&invalid.Site[1])
		require.Empty(t, invalid.packetFollowup())
	}
	for _, adjust := range []func(*conversation){
		func(c *conversation) { c.Original = "两台网关 ping 同一后端。" },
		func(c *conversation) { c.Original += "主备心跳也超时。" },
		func(c *conversation) { c.Original += "同时检查 TCP 握手。" },
		func(c *conversation) { c.Site = nil },
		func(c *conversation) { c.Site = append(c.Site, c.Site[0]) },
		func(c *conversation) { c.Facts = nil },
		func(c *conversation) { c.Pictures = []picture{{}} },
		func(c *conversation) { c.ThreadID = "discarded" },
	} {
		c := valid
		adjust(&c)
		require.Empty(t, c.packetFollowup(), c)
	}
}

func TestImageVersionConfirmationIsCaseBound(t *testing.T) {
	prev := conversation{AskedAt: 100, ReplyID: "reply", PendingImageVersion: "7.0.29.2",
		Question: &codex.AnswerItem{Field: "version"}, Pictures: []picture{{imageRef: imageRef{ObjectRef: "photo"}}}}
	p := modelInput{}
	for _, m := range []ingress.Message{
		{CreatedAt: 101, Text: "确认", Quoted: true, ReplyToBot: true, QuotedID: "other"},
		{CreatedAt: 101, Text: "确认", Images: []ingress.Image{{Number: 1}}},
		{CreatedAt: 101, Text: "确认，另一台"},
		{CreatedAt: 600101, Text: "确认"},
	} {
		require.Empty(t, p.confirmedImageVersion(m, prev))
	}
	m := ingress.Message{CreatedAt: 101, Text: "确认"}
	require.Equal(t, "7.0.29.2", p.confirmedImageVersion(m, prev))
	prev.PendingImageVersion = ""
	require.Empty(t, p.confirmedImageVersion(m, prev))
}

func TestNamedVersionReplyContinuesOnlyTheRequestedDevice(t *testing.T) {
	products := []catalog.Product{
		{ID: "nsag", Name: "NSAG 网关", Aliases: []string{"安全网关"}, Enabled: true},
		{ID: "aisg", Name: "身份网关", Enabled: true},
	}
	visible := (&Service{cfg: Config{Products: products}}).products()
	for _, tc := range []struct {
		original, reply string
		keep            bool
	}{
		{"NSAG 代理怎么配置？", "NSAG 现场版本是 7.0.29.2", true},
		{"NSAG 7.x 配置入口在哪？", "NSAG 网关当前版本号：V7.0.29.2", true},
		{"NSAG 备机网络不通", "安全网关备机 7.0.29.2", true},
		{"NSAG 目标 7.x", "NSAG 目标 7.0.29.2", true},
		{"NSAG 备机网络不通", "NSAG 主机 7.0.29.2", false},
		{"NSAG 代理怎么配置？", "NSAG 目标 7.0.29.2", false},
		{"NSAG 代理怎么配置？", "AISG 7.0.29.2", false},
		{"NSAG 代理怎么配置？", "NSAG 7.0.29.2，怎么配置日志？", false},
		{"NSAG 代理怎么配置？", "咨询 NSAG 7.0.29.2", false},
		{"NSAG 代理怎么配置？", "NSAG 7.0.29.2 AISG 7.0.29.2", false},
		{"NSAG、AISG 如何对接？", "NSAG 7.0.29.2", false},
		{"NSAG 主机和 NSAG 备机不同步", "NSAG 备机 7.0.29.2", false},
		{"代理怎么配置？", "NSAG 7.0.29.2", false},
	} {
		prev := conversation{Original: tc.original, AskedAt: 100, Site: catalog.Observe(products, tc.original, "first", 90),
			Question: &codex.AnswerItem{Kind: "clarify", Field: "version", Question: "请补充版本。"}}
		m := ingress.Message{Text: tc.reply, CreatedAt: 110}
		p := modelInput{MessageRef: "reply", Products: visible, Site: catalog.Observe(products, m.Text, "reply", m.CreatedAt)}
		got := p.match(m, prev)
		require.Equal(t, tc.keep, got != nil, "%s → %s", tc.original, tc.reply)
		if tc.keep {
			require.Equal(t, tc.original, got.Original)
			site := prev.Site.Merge(p.Site)
			require.Len(t, site, 1)
			require.Equal(t, "7.0.29.2", site[0].Version)
			require.Equal(t, "reply", site[0].Source)
		}
	}
}

func TestNamedVersionReplyRequiresFreshMessageEvidence(t *testing.T) {
	m := ingress.Message{Text: "NSAG 7.0.29.2", CreatedAt: 110}
	old := catalog.Observation{ProductID: "nsag", Role: "current", ObjectRef: "nsag-1", Source: "first", At: 90}
	prev := conversation{AskedAt: 100, Site: catalog.Observations{old}, Question: &codex.AnswerItem{Field: "product_version"}}
	p := modelInput{MessageRef: "reply", Products: []retrieval.ProductInfo{{ID: "nsag"}},
		Site: catalog.Observations{{ProductID: "nsag", Role: "current", ObjectRef: "nsag-1", Version: "7.0.29.2", Source: "reply", At: 110}}}
	require.NotNil(t, p.match(m, prev))
	for _, alter := range []func(*catalog.Observation, *catalog.Observation){
		func(old, reply *catalog.Observation) { old.Source = "" },
		func(old, reply *catalog.Observation) { old.At = reply.At },
		func(old, reply *catalog.Observation) { reply.Source = "image" },
		func(old, reply *catalog.Observation) { reply.At = old.At },
		func(old, reply *catalog.Observation) { reply.Version = "7.0.28" },
	} {
		before, now := prev, p
		before.Site, now.Site = catalog.Observations{old}, catalog.Observations{p.Site[0]}
		alter(&before.Site[0], &now.Site[0])
		require.Nil(t, now.match(m, before))
	}
}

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

func TestExplicitImageNumberSurvivesOmittedOptions(t *testing.T) {
	prev := conversation{AskedAt: 100, ReplyID: "reply", Question: &codex.AnswerItem{Field: "affected_object", Question: "请问要看哪张图？"},
		Pictures: []picture{
			{imageRef: imageRef{Number: 1, ObjectRef: "first", MessageRef: "message"}},
			{imageRef: imageRef{Number: 3, ObjectRef: "third", MessageRef: "message"}},
		}}
	var p modelInput
	m := ingress.Message{Text: "第三张", CreatedAt: 110}
	reply := p.match(m, prev)
	require.NotNil(t, reply)
	require.Equal(t, &codex.Option{Label: "第三张", ImageNo: 3, ObjectRef: "third", MessageRef: "message"}, reply.Selected)
	for _, text := range []string{"第二张", "第三台", "看一下", "3", "图三还是图一"} {
		m.Text = text
		require.Nil(t, p.match(m, prev), text)
	}
	m.Text = "图3"
	prev.Question.Options = []codex.Option{{Label: "图3"}}
	require.Equal(t, "third", p.match(m, prev).Selected.ObjectRef)
	m.CreatedAt = 700000
	require.Nil(t, p.match(m, prev))
}

func TestImageOptionsDistinguishDeviceLabelsFromPictureNumbers(t *testing.T) {
	for _, tc := range []struct {
		name, first, second, text, quote string
		delay                            int64
		want                             string
	}{
		{"device-is-not-picture", "主机", "备机", "第二台", "", 10, ""},
		{"ordinal-is-not-picture", "图一", "图二", "第二", "", 10, ""},
		{"explicit-number", "主机", "备机", "第二张", "", 10, "b"},
		{"reverse-devices", "第二台", "第一台", "第二台", "", 10, "a"},
		{"reverse-pictures", "第二台", "第一台", "图二", "", 10, "b"},
		{"quoted-label", "主机", "备机", "备机", "reply", 600000, "b"},
		{"wrong-quote-label", "主机", "备机", "备机", "older", 10, ""},
		{"wrong-quote-picture", "主机", "备机", "图二", "older", 10, ""},
		{"stale-label", "主机", "备机", "主机", "", 600001, ""},
		{"stale-quoted-label", "主机", "备机", "备机", "reply", 600001, ""},
		{"stale-picture", "主机", "备机", "图二", "", 600001, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := conversation{AskedAt: 100, ReplyID: "reply", Question: &codex.AnswerItem{Field: "affected_object"}}
			for i, label := range []string{tc.first, tc.second} {
				ref := []string{"a", "b"}[i]
				prev.Pictures = append(prev.Pictures, picture{imageRef: imageRef{Number: i + 1, ObjectRef: ref, MessageRef: "msg"}})
				prev.Question.Options = append(prev.Question.Options, codex.Option{Label: label, ImageNo: i + 1, ObjectRef: ref, MessageRef: "msg"})
			}
			var p modelInput
			reply := p.match(ingress.Message{Text: tc.text, CreatedAt: prev.AskedAt + tc.delay,
				Quoted: tc.quote != "", ReplyToBot: tc.quote != "", QuotedID: tc.quote}, prev)
			if tc.want == "" {
				require.Nil(t, reply)
				return
			}
			require.NotNil(t, reply)
			require.NotNil(t, reply.Selected)
			require.Equal(t, tc.want, reply.Selected.ObjectRef)
		})
	}
}

func TestPictureClarificationsRequireRecentReplies(t *testing.T) {
	var p modelInput
	prev := conversation{AskedAt: 100, Question: &codex.AnswerItem{Field: "screenshot"}}
	m := ingress.Message{CreatedAt: 600100, Text: "补截图", Images: []ingress.Image{{Number: 1}}}
	require.NotNil(t, p.match(m, prev))
	m.CreatedAt++
	require.Nil(t, p.match(m, prev))

	prev.Question.Field = "version"
	prev.Pictures = []picture{{imageRef: imageRef{Number: 1, ObjectRef: "a", MessageRef: "msg"}}}
	m = ingress.Message{CreatedAt: 600101, Text: "7.0.29.2"}
	require.Nil(t, p.match(m, prev))
	m.CreatedAt--
	require.NotNil(t, p.match(m, prev))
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
