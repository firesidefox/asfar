package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestSupportProductVersionAnswer(t *testing.T) {
	const first = "业务系统上传附件后报 E201。"
	const answer = "是 NSAG 7.0.29.2，只有内网用户受影响。"
	for _, tc := range []struct {
		name, text, sender string
		minutes            int
		quoted, want       bool
	}{
		{"with details", answer, "me", 1, false, true},
		{"bare", "NSAG 7.0.29.2", "me", 1, false, true},
		{"explicit current", "产品是 NSAG 当前版本为 v7.0.29.2。", "me", 10, false, true},
		{"multiple products", "是 NSAG 7.0.29.2，CA 也受影响。", "me", 1, false, false},
		{"unknown role", "是 NSAG 参考版本 7.0.29.2。", "me", 1, false, false},
		{"previous", "是 NSAG 升级前版本 7.0.29.2。", "me", 1, false, false},
		{"target", "是 NSAG 目标版本 7.0.29.2。", "me", 1, false, false},
		{"conflict", "是 NSAG 7.0.29.2，NSAG 7.0.29.1。", "me", 1, false, false},
		{"quoted", answer, "me", 1, true, false},
		{"other sender", answer, "other", 1, false, false},
		{"new topic", "是 NSAG 7.0.29.2，另外一个问题是如何升级？", "me", 1, false, false},
		{"hypothetical", "如果是 NSAG 7.0.29.2，怎么确认？", "me", 1, false, false},
		{"denied", "不是 NSAG 7.0.29.2。", "me", 1, false, false},
		{"late", answer, "me", 11, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			at := time.UnixMilli(1000)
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
			at = at.Add(time.Duration(tc.minutes) * time.Minute)
			m := message("reply", tc.sender, tc.text, at.UnixMilli())
			if tc.quoted {
				m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "out-start"
			}
			reply := receive(t, s, m)
			process(t, s)
			require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			require.Len(t, calls, 2)
			var prompt struct {
				Message  string
				Previous *struct{ Original string } `json:"previous_case"`
				Site     catalog.Observations       `json:"observations"`
			}
			require.NoError(t, json.Unmarshal([]byte(calls[1].Prompt), &prompt))
			require.Equal(t, tc.text, prompt.Message)
			if !tc.want {
				require.Nil(t, prompt.Previous)
				require.Empty(t, calls[1].ThreadID)
				return
			}
			require.NotNil(t, prompt.Previous)
			require.Equal(t, first, prompt.Previous.Original)
			require.Len(t, prompt.Site, 1)
			site := prompt.Site[0]
			require.Equal(t, "nsag", site.ProductID)
			require.Equal(t, "current", site.Role)
			require.Equal(t, "7.0.29.2", site.Version)
			require.Equal(t, reply.TurnID, site.Source)
			require.Equal(t, at.UnixMilli(), site.At)
		})
	}
}
