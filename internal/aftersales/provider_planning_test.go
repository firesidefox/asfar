package aftersales_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedNSAGPlanningSameReleaseFollowup(t *testing.T) {
	c := publishedPilot(t)(t)
	turns := fixtureQuestions(t, "SYN-20261220-HA-SAME-RELEASE-001")
	require.Len(t, turns, 4)
	var scope string
	var reads, calls int
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage {
		case "reply_context":
			scope = d.Outcome
		case "read_document":
			if d.Outcome == "ok" {
				reads++
			}
		}
	}
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		calls++
		return codex.Result{}, codex.ErrProviderUsageLimit
	})
	s := open(t, c)
	for i, msg := range turns {
		scope, reads = "", 0
		receive(t, s, message(fmt.Sprint(i), "me", msg, c.Clock().UnixMilli()+int64(i)+1))
		_, err := s.Process(t.Context())
		require.NoError(t, err)
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		require.Zero(t, calls, "turn %d: %s", i+1, d.Text)
		if i > 0 {
			require.Equal(t, "continued", scope)
		}
		if i < 2 {
			require.Equal(t, 2, reads)
			require.Contains(t, d.Text, "〔nsag · ")
		} else {
			require.Zero(t, reads)
		}
		for _, part := range [][]string{
			{"7.0.29.2", "高可用集群", "哪台设备在承载业务"},
			{"管理口", "业务口", "心跳", "实地址", "业务 VIP", "哪台设备在承载业务"},
			{"备机承载业务", "配置为准"},
			{"备机承载业务", "以主机配置为准", "暂不覆盖", "备份", "同步方向", "回退"},
		}[i] {
			require.Contains(t, d.Text, part)
		}
		if i == 1 {
			require.NotContains(t, d.Text, "进入「")
		}
		none(t, s)
	}
}

func TestPublishedNSAGPlanningDuringProviderFailure(t *testing.T) {
	pilot := publishedPilot(t)
	for _, tc := range []struct {
		topic, stage string
		want         [][]string
	}{
		{"HA-SETUP", "deployment_check", [][]string{
			{"7.0.29.2", "一台承载业务", "高可用集群", "实际访问业务", "接管", "回退"},
			{"管理口", "业务口", "心跳", "实地址", "业务 VIP", "同步方向", "备份", "回退", "路由冲突", "VIP 归属", "实际访问业务", "接管后"},
		}},
		{"MGMT-UKEY", "access_intake", [][]string{
			{"公网", "本机", "UKey", "L3VPN", "内网"},
			{"本机", "L3VPN", "UKey", "内网", "另一台", "TLS", "回程", "如使用临时运维账号", "必要的管理地址和端口", "按目标设备的实际版本", "登录页出现前"},
		}},
	} {
		t.Run(tc.topic, func(t *testing.T) {
			c := pilot(t)
			turns := fixtureQuestions(t, "SYN-20261218-"+tc.topic+"-001")
			require.Len(t, turns, 2)
			var cause error
			var reply, scope, path string
			var calls int
			var citations []string
			c.Observe = func(d a.Diagnostic) {
				switch d.Stage {
				case "answer_path":
					path = d.Outcome
				case "failure_reply":
					reply = d.Outcome
				case "reply_context":
					scope = d.Outcome
				case tc.stage:
					if d.Outcome == "accepted" {
						citations = d.Sources
					}
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.Empty(t, in.ThreadID)
				return codex.Result{}, cause
			})
			s := open(t, c)
			for i, msg := range turns {
				cause = []error{codex.ErrProviderUsageLimit, codex.ErrProviderUnavailable}[i]
				reply, scope, path, citations = "", "", "", nil
				receive(t, s, message(fmt.Sprint(i), "me", msg, c.Clock().UnixMilli()+int64(i)+1))
				_, err := s.Process(t.Context())
				require.NoError(t, err)
				require.Zero(t, calls)
				d := deliver(t, s, "sent")
				t.Log(i+1, d.Text)
				require.True(t, d.Composed)
				require.Empty(t, d.AtUserIDs)
				require.Equal(t, "host_direct", path)
				require.Empty(t, reply)
				require.NotEmpty(t, citations)
				require.Contains(t, d.Text, "〔nsag · ")
				for _, word := range tc.want[i] {
					require.Contains(t, d.Text, word)
				}
				if tc.topic == "MGMT-UKEY" {
					require.Len(t, citations, i+1)
					if i == 1 {
						require.Equal(t, "continued", scope)
						require.NotContains(t, d.Text, "60443")
						require.NotContains(t, d.Text, "7.0.29.2")
						require.NotContains(t, d.Text, "完整版本号", "ask about UKey timing first")
					}
				} else if i == 1 {
					require.NotContains(t, d.Text, "进入「")
				}
				if tc.topic == "HA-SETUP" {
					require.Len(t, citations, 6)
				}
				none(t, s)
			}
			// Send just the information requested by the last delivered check.
			answer := "主机"
			if tc.topic == "MGMT-UKEY" {
				answer = "登录页才用 UKey。"
			}
			scope, reply, path = "", "", ""
			receive(t, s, message("follow", "me", answer, c.Clock().UnixMilli()+3))
			_, err := s.Process(t.Context())
			d := deliver(t, s, "sent")
			t.Log(3, d.Text)
			require.Empty(t, d.AtUserIDs)
			require.NoError(t, err)
			require.Zero(t, calls)
			require.Empty(t, reply)
			require.Equal(t, "continued", scope)
			if tc.topic == "HA-SETUP" {
				require.Contains(t, d.Text, "主机承载业务")
				require.Contains(t, d.Text, "配置为准")
			} else {
				require.Equal(t, "host_direct", path)
				require.Contains(t, d.Text, "原 UKey")
				require.Contains(t, d.Text, "版本")
			}
			none(t, s)
		})
	}
	t.Run("short-replies", func(t *testing.T) {
		c := pilot(t)
		turns := fixtureQuestions(t, "SYN-20261220-MGMT-INTAKE-001")
		require.Len(t, turns, 3)
		c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
			t.Fatal("the published direction covers this planning question")
			return codex.Result{}, codex.ErrProviderUnavailable
		})
		var scope string
		var opened []string
		c.Observe = func(d a.Diagnostic) {
			if d.Stage == "reply_context" {
				scope = d.Outcome
			}
			if d.Stage == "read_document" && d.Origin == "host" && d.Outcome == "ok" {
				opened = append(opened, d.Sources...)
			}
			if d.Stage == "access_intake" && d.Outcome == "accepted" {
				require.Equal(t, opened, d.Sources)
			}
		}
		s := open(t, c)
		for i, text := range turns {
			scope, opened = "", nil
			receive(t, s, message(fmt.Sprint(i), "me", text, c.Clock().UnixMilli()+int64(i)+1))
			process(t, s)
			d := deliver(t, s, "sent")
			require.True(t, d.Composed)
			require.Empty(t, d.AtUserIDs)
			require.Len(t, opened, 1)
			require.Equal(t, []string{"independent", "continued", "continued"}[i], scope)
			for _, term := range [][]string{
				{"本机还是另一台", "UKey", "口令", "公网"},
				{"本机", "L3VPN", "如使用临时运维账号", "必要的管理地址和端口", "收回临时权限", "登录页出现前"},
				{"登录页才使用 UKey", "不能据此推断 TLS", "只读查询", "完整版本号"},
			}[i] {
				require.Contains(t, d.Text, term)
			}
			none(t, s)
		}
	})
	t.Run("other-requests-use-agent", func(t *testing.T) {
		c := pilot(t)
		turns := fixtureQuestions(t, "SYN-20261218-MGMT-UKEY-001")
		calls := 0
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			calls++
			return ask("fault_time", "请说明现场情况。"), nil
		})
		s := open(t, c)
		for i, texts := range [][]string{
			{"NSAG 管理页面能否反代后端业务系统？"},
			{"NSAG 管理台反代能否发布后再下线原资源？"},
			{"NSAG 管理页面反代不通能否重新发布？"},
			{"NSAG 管理台能否作为反代资源发布？怎么开通？"},
			{turns[1]},
			{turns[0], turns[1] + "还要给出详细配置步骤。"},
			{turns[0], strings.Replace(turns[1], "内网访问", "内网不访问", 1)},
			{turns[0], turns[1] + "开通后怎么验收？"},
			{turns[0], turns[1] + "登录报错怎么解决？"},
		} {
			calls = 0
			for j, text := range texts {
				receive(t, s, message(fmt.Sprintf("q%d-%d", i, j), fmt.Sprint(i), text, c.Clock().UnixMilli()+int64(j)+1))
				process(t, s)
				d := deliver(t, s, "sent")
				require.Empty(t, d.AtUserIDs)
				if j == len(texts)-1 {
					require.Equal(t, 1, calls, text)
				} else {
					require.Zero(t, calls, text)
				}
			}
			none(t, s)
		}
	})
	t.Run("broader-plan-after-outage", func(t *testing.T) {
		c := pilot(t)
		plan := fixtureQuestions(t, "SYN-20261218-HA-SETUP-001")[0]
		general := strings.Replace(plan, "准备第一次做", "准备规划", 1)
		var stage string
		c.Observe = func(d a.Diagnostic) {
			if d.Stage == "failure_reply" {
				stage = d.Outcome
			}
		}
		c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
			return codex.Result{}, codex.ErrProviderUnavailable
		})
		s := open(t, c)
		receive(t, s, message("fallback", "alice", general, c.Clock().UnixMilli()+1))
		_, err := s.Process(t.Context())
		require.ErrorIs(t, err, codex.ErrProviderUnavailable)
		d := deliver(t, s, "sent")
		require.Equal(t, "deployment_check", stage)
		require.True(t, d.Composed)
		require.Contains(t, d.Text, "实际访问业务")
		none(t, s)
	})
	t.Run("no-check", func(t *testing.T) {
		c := pilot(t)
		plan := fixtureQuestions(t, "SYN-20261218-HA-SETUP-001")[0]
		access := fixtureQuestions(t, "SYN-20261218-MGMT-UKEY-001")[0]
		var mode string
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			switch mode {
			case "thread":
				return codex.Result{ThreadID: "discard"}, codex.ErrProviderUnavailable
			case "partial":
				return ask("fault_time", "错误输出"), codex.ErrProviderUnavailable
			case "tool":
				toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"})
			}
			return codex.Result{}, codex.ErrProviderUnavailable
		})
		s := open(t, c)
		// A broader planning request still reaches the runtime. Partial
		// output and tool use must prevent independent outage recovery.
		general := strings.Replace(plan, "准备第一次做", "准备规划", 1)
		for _, tc := range []struct{ name, text string }{
			{"thread", general}, {"partial", general}, {"tool", general},
			{"mixed", plan + "和 AISG 有什么不同？"}, {"source", plan + "请查源码。"},
			{"ticket", plan + "请结合工单 #123。"}, {"unknown-version", strings.Replace(plan, "7.0.29.2", "7.0.29.4", 1)},
			{"no-version", strings.Replace(plan, "7.0.29.2", "7.0", 1)},
			{"joined", plan + "更正，已组建了。"}, {"quote", access},
			{"existing", "NSAG 管理页面反代已发布，登录失败了。"},
			{"reissue", "NSAG 管理页面反代不通能否重新发布？"},
			{"offline", "NSAG 管理台反代能否发布后再下线原资源？"},
			{"business", "NSAG 管理页面能否反代后端业务系统？"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				mode = tc.name
				m := message(mode, mode, tc.text, c.Clock().UnixMilli()+1)
				if mode == "quote" {
					m.Quoted, m.QuotedID = true, "other"
				}
				receive(t, s, m)
				_, err := s.Process(t.Context())
				require.ErrorIs(t, err, codex.ErrProviderUnavailable)
				d := deliver(t, s, "sent")
				require.Empty(t, d.AtUserIDs)
				require.False(t, d.Composed, d.Text)
				require.NotContains(t, d.Text, "〔")
				require.NotContains(t, d.Text, "错误输出")
				none(t, s)
			})
		}
	})
}

func TestDirectPlanningMissingCertificateLeavesAgentSearchAvailable(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.ComposeGuidance = true
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "docs", Purpose: "answer", Scope: catalog.Scope{All: true}}}}}
	c.Groups = map[string][]string{"room": {"nsag"}}
	const route = "远程运维优先受控管理通道，限定来源的内网国密访问再评估反代，见[管理页面作为 L3VPN 资源](vpn.md#管理页面作为-l3vpn-资源)。"
	all := retrieval.Scope{All: true}
	item := retrieval.Item{ID: "ref", Title: "运维", DocumentID: "index", GitPath: "index.md", GitPart: 1, Scope: all, Content: route, Original: route, Revision: "1", Approved: true}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: []retrieval.Item{item}}}}})
	require.NoError(t, err)
	turns := fixtureQuestions(t, "SYN-20261218-MGMT-UKEY-001")
	calls := 0
	var outcomes []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "management_authentication" {
			outcomes = append(outcomes, d.Outcome)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.Contains(t, in.Prompt, turns[1])
		require.NotContains(t, in.Prompt, "vpn.md")
		require.Equal(t, []string{"unavailable"}, outcomes)
		var got struct {
			Direction      *retrieval.Evidence `json:"management_direction"`
			Authentication *retrieval.Evidence `json:"management_authentication"`
		}
		data := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "远程运维 管理页面"})
		require.NoError(t, json.Unmarshal([]byte(data), &got))
		require.NotNil(t, got.Direction)
		require.Equal(t, route, got.Direction.Excerpt)
		require.Nil(t, got.Authentication)
		return ask("fault_time", "请说明现场情况。"), nil
	})
	s := open(t, c)
	for i, text := range turns {
		receive(t, s, message(fmt.Sprint(i), "alice", text, c.Clock().UnixMilli()+int64(i)+1))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		require.Equal(t, i, calls)
		if i == 0 {
			require.Contains(t, d.Text, "L3VPN")
		} else {
			require.NotContains(t, d.Text, "TLS")
		}
	}
	none(t, s)
}
