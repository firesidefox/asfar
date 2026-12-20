package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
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
				if len(calls) == 1 {
					return ask("product", "请补充产品名称。"), nil
				}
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
			require.Len(t, calls, 2)
			var prompt struct {
				Message  string
				Previous *struct{ Original string } `json:"previous_case"`
				Site     catalog.Observations       `json:"observations"`
			}
			require.NoError(t, json.Unmarshal([]byte(calls[1].Prompt), &prompt))
			require.Equal(t, tc.answer, prompt.Message)
			if !tc.want {
				require.Nil(t, prompt.Previous)
				require.Empty(t, calls[1].ThreadID)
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
		return ask("product", "请补充产品名称。"), nil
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
				if calls == 1 {
					return ask("product", "请补充产品名称。"), nil
				}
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
			require.Equal(t, 1, calls)
			at = time.UnixMilli(1000).Add(time.Duration(tc.mins) * time.Minute)
			receive(t, s, message("selected", "me", "NSAG", at.UnixMilli()))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "发生时间")
			require.Equal(t, 2, calls)
		})
	}
}
