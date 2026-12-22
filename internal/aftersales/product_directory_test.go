package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// router-agent/evals/cases/clarification.yaml, unclear-answer.
func TestSupportProductDirectoryWithSiteDetails(t *testing.T) {
	const first = "内网访问提示连接失败。"
	const details = "是 NSAG，只有内网用户受影响。"
	for _, tc := range []struct {
		name, answer, user, receipt string
		minutes                     int
		want                        bool
	}{
		{"from list", details, "me", "sent", 5, true},
		{"from list with version", "是 NSAG 7.0.29.2，只有内网用户受影响。", "me", "sent", 5, true},
		{"direct", "产品是 NSAG，外网正常。", "me", "", 1, true},
		{"short", "NSAG，现场有三个人受影响。", "me", "", 1, true},
		{"other question", "是 NSAG，另外一个问题是如何升级？", "me", "sent", 5, false},
		{"other product", "是 NSAG，CA 也有问题。", "me", "sent", 5, false},
		{"uncertain", "如果是 NSAG，怎么确认？", "me", "", 1, false},
		{"denied", "不是 NSAG，只有内网用户受影响。", "me", "", 1, false},
		{"another sender", details, "other", "sent", 5, false},
		{"late", details, "me", "sent", 11, false},
		{"unknown", details, "me", "unknown", 5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			start := time.UnixMilli(1000)
			at := start
			c.Clock = func() time.Time { return at }
			var calls []codex.Input
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls = append(calls, in)
				return ask("time", "请说明发生时间。"), nil
			})
			s := open(t, c)
			receive(t, s, message("start", "me", first, at.UnixMilli()))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "产品名称")
			if tc.receipt != "" {
				at = start.Add(4 * time.Minute)
				receive(t, s, message("list", "me", "产品列表", at.UnixMilli()))
				process(t, s)
				require.Contains(t, deliver(t, s, tc.receipt).Text, "NSAG · 网关")
			}
			at = start.Add(time.Duration(tc.minutes) * time.Minute)
			receive(t, s, message("reply", tc.user, tc.answer, at.UnixMilli()))
			process(t, s)
			require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			require.Len(t, calls, 1)
			var prompt struct {
				Message  string
				Previous *struct{ Original string } `json:"previous_case"`
				Site     catalog.Observations       `json:"observations"`
			}
			require.NoError(t, json.Unmarshal([]byte(calls[0].Prompt), &prompt))
			require.Equal(t, tc.answer, prompt.Message)
			if !tc.want {
				require.Nil(t, prompt.Previous)
				require.Empty(t, calls[0].ThreadID)
				return
			}
			require.NotNil(t, prompt.Previous)
			require.Equal(t, first, prompt.Previous.Original)
			require.Len(t, prompt.Site, 1)
			require.Equal(t, "nsag", prompt.Site[0].ProductID)
			require.Equal(t, at.UnixMilli(), prompt.Site[0].At)
		})
	}
}

func TestSupportProductDirectoryWithoutIssueAccess(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products = append(c.Products, catalog.Product{ID: "disabled", Code: "DISABLED", Name: "未启用产品"})
	calls := 0
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		calls++
		return ask("time", "请补充发生时间。"), nil
	})
	s := open(t, c)
	for i, q := range []string{"请发产品列表。", "产品列表", "请发产品列表，并说明 NSAG 管理页面如何登录。"} {
		id := strconv.Itoa(i)
		receive(t, s, message(id, id, q, 100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		if i == 2 {
			require.Equal(t, 1, calls)
			require.Contains(t, d.Text, "发生时间")
		} else {
			require.Zero(t, calls)
			require.Contains(t, d.Text, "NSAG · 网关\nCA · 证书服务")
			require.NotContains(t, d.Text, "工单")
			require.NotContains(t, d.Text, "未启用产品")
		}
	}
}

func TestSupportProductDirectoryHintsForAmbiguousQuestions(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products = append(c.Products, catalog.Product{Code: "SSL-CLIENT", Name: "客户端", Enabled: true})
	c.Groups = map[string][]string{"room": {"nsag", "ssl-client"}, "unbound": {}}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		return codex.Result{}, codex.ErrProviderUsageLimit
	})
	s := open(t, c)
	for _, room := range []string{"room", "unbound"} {
		m := message(room, "me", "连接失败。", 100)
		m.ChatID = room
		receive(t, s, m)
		process(t, s)
		reply := deliver(t, s, "sent")
		require.Empty(t, reply.AtUserIDs)
		require.Contains(t, reply.Text, "产品名称")
		require.Contains(t, reply.Text, "产品列表")
		require.NotContains(t, reply.Text, "CA")
		if room == "room" {
			require.Contains(t, reply.Text, "NSAG")
			require.Contains(t, reply.Text, "客户端")
		} else {
			require.NotContains(t, reply.Text, "NSAG")
		}
	}
}

func TestSupportProductDirectoryPreservesOnlyTimelyClarification(t *testing.T) {
	for _, tc := range []struct {
		name, receipt string
		mins          int
		linked        bool
	}{
		{"current", "sent", 5, true}, {"late", "sent", 11, false}, {"unknown", "unknown", 5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			at := time.UnixMilli(1000)
			c.Clock = func() time.Time { return at }
			const first = "内网访问提示连接失败。"
			calls := 0
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.NotContains(t, in.Prompt, "请发产品列表")
				if tc.linked {
					require.Contains(t, in.Prompt, first)
				} else {
					require.NotContains(t, in.Prompt, first)
				}
				return ask("time", "请补充发生时间。"), nil
			})
			s := open(t, c)
			receive(t, s, message("question", "me", first, 999))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "产品名称")
			at = time.UnixMilli(1000).Add(4 * time.Minute)
			receive(t, s, message("list", "me", "请发产品列表。", at.UnixMilli()))
			process(t, s)
			require.Contains(t, deliver(t, s, tc.receipt).Text, "NSAG · 网关")
			require.Zero(t, calls)
			at = time.UnixMilli(1000).Add(time.Duration(tc.mins) * time.Minute)
			receive(t, s, message("selected", "me", "NSAG", at.UnixMilli()))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "发生时间")
			require.Equal(t, 1, calls)
		})
	}
}

// A short symptom with no identifying facts needs no model call. A version,
// site-specific error or single configured product still belongs to the agent.
func TestSupportProductScope(t *testing.T) {
	c := demoFixture(t, "", nil)
	c.Groups = map[string][]string{"room": {}, "dedicated": {"nsag"}}
	calls := 0
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		calls++
		return ask("product", "请说明具体产品。"), nil
	})
	s := open(t, c)
	for i, tc := range []struct {
		text               string
		dedicated, clarify bool
	}{
		{"请问，外网登录一直失败，怎么排查？", false, true},
		{"访问后台总是超时", false, true},
		{"SSL VPN 连接不上", false, true},
		{"请问如何升级到最新版？", false, true},
		{"连接失败。", true, false},
		{"NSAG 连接失败", false, false},
		{"OneConnect 登录失败", false, false},
		{"7.0.29.2 管理页面连接失败", false, false},
		{"导入附件报 E201", false, false},
		{"认证服务异常，所有人都进不去", false, false},
		{"如何收集日志？", false, false},
		{"你好", false, false},
	} {
		id := strconv.Itoa(i)
		m := message(id, id, tc.text, 100)
		if tc.dedicated {
			m.ChatID = "dedicated"
		}
		before := calls
		receive(t, s, m)
		process(t, s)
		reply := deliver(t, s, "sent")
		require.Empty(t, reply.AtUserIDs)
		if tc.clarify {
			require.Equal(t, before, calls, tc.text)
			require.Contains(t, reply.Text, "产品名称")
			require.Contains(t, reply.Text, "产品列表")
		} else {
			require.Equal(t, before+1, calls, tc.text)
			require.Contains(t, reply.Text, "具体产品")
			if tc.text == "导入附件报 E201" {
				require.Contains(t, reply.Text, "产品列表")
			}
		}
	}
}

func TestSupportProductMissingVersionAfterInvalidEvidence(t *testing.T) {
	const first = "内网访问提示连接失败。"
	for _, tc := range []struct {
		name, answer string
		clarify      bool
	}{
		{"confirmed", "是 NSAG，只有内网用户受影响。", true},
		{"version already supplied", "是 NSAG 7.0.29.2，只有内网用户受影响。", false},
		{"detached release", "是 NSAG，安装的是 7.0.29.2。", false},
		{"multiple products", "是 NSAG，CA 也有问题。", false},
		{"new case", "另外一个问题，NSAG 连接失败", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			at := time.UnixMilli(100)
			c.Clock = func() time.Time { return at }
			var calls []codex.Input
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls = append(calls, in)
				if len(calls) == 1 {
					return codex.Result{ThreadID: "rejected", AnswerItems: []codex.AnswerItem{
						{Kind: "guidance", Text: "不可信答案", EvidenceIDs: []string{"fake"}},
					}, Escalations: []json.RawMessage{}}, nil
				}
				return ask("time", "请说明发生时间。"), nil
			})
			s := open(t, c)
			receive(t, s, message("start", "me", first, at.UnixMilli()))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "产品名称")
			at = at.Add(time.Second)
			receive(t, s, message("answer", "me", tc.answer, at.UnixMilli()))
			ok, err := s.Process(t.Context())
			require.True(t, ok)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.NotContains(t, d.Text, "不可信答案")
			require.Len(t, calls, 1)
			if !tc.clarify {
				require.Error(t, err)
				require.NotContains(t, d.Text, "安装版本")
				return
			}
			require.NoError(t, err)
			require.Contains(t, d.Text, "安装版本")
			require.NotContains(t, d.Text, "重试")
			at = at.Add(time.Second)
			receive(t, s, message("version", "me", "7.0.29.2", at.UnixMilli()))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "发生时间")
			require.Len(t, calls, 2)
			require.Empty(t, calls[1].ThreadID)
			require.NotContains(t, calls[1].Prompt, "不可信答案")
			var p struct {
				Previous *struct {
					Original string
					Answers  []string
				} `json:"previous_case"`
				Site catalog.Observations `json:"observations"`
			}
			require.NoError(t, json.Unmarshal([]byte(calls[1].Prompt), &p))
			require.NotNil(t, p.Previous)
			require.Equal(t, first, p.Previous.Original)
			require.Contains(t, p.Previous.Answers, tc.answer)
			require.Len(t, p.Site, 1)
			require.Equal(t, "nsag", p.Site[0].ProductID)
			require.Equal(t, "7.0.29.2", p.Site[0].Version)
		})
	}
}
