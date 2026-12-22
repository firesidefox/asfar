package aftersales_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"github.com/stretchr/testify/require"
)

func TestQuotedScreenRequiresCurrentUpload(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var downloads []string
	c.Image = func(_ context.Context, code string) ([]byte, error) {
		downloads = append(downloads, code)
		return pngData(t, 3), nil
	}
	var calls []codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls = append(calls, in)
		require.NotContains(t, in.Prompt, "引文测试")
		require.NotContains(t, in.Prompt, "quoted-code")
		return ask("fault_time", "故障发生在什么时候？"), nil
	})
	s := open(t, c)
	const picture = `"isReplyMsg":true,"repliedMsg":{"msgId":"old","senderId":"other","msgType":"picture","content":{"pictureDownloadCode":"quoted-code","text":"引文测试"}}`
	const card = `"isReplyMsg":true,"repliedMsg":{"msgId":"card","senderId":"other","msgType":"interactiveCard","content":{"cardContent":[{"elementType":"IMAGE","downloadCode":"quoted-code"}]}}`
	const current = `"content":{"richText":[{"type":"picture","downloadCode":"current-code"}]},`
	for i, tc := range []struct {
		text, quote, extra string
		notice             bool
	}{
		{"这张图里报错怎么处理？", picture, "", true},
		{"这个截图能看出问题吗？", picture, "", true},
		{"图二啥原因？", picture, "", true},
		{"帮忙看下这张截图", picture, "", true},
		{"请看引用的截图", card, "", true},
		{"请看这张截图，是不是网络不通？", picture, "", true},
		{"截图中的报错怎么解决？", picture, "", true},
		{"NSAG 7.0.29.2 升级后，看上面的截图，能否断定网络不通？", picture, "", true},
		{"请看这张图", picture, `"originalMsgId":"conflict",`, true},
		{"请分析这张图", `"originalMsgId":"old"`, "", true},
		{"这张图里报错怎么处理？", picture, current, false},
		{"这张图里报错怎么处理？", `"isReplyMsg":false`, "", false},
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", picture, "", false},
		{"不用看这张截图，请问 NSAG 怎么导出日志？", picture, "", false},
		{"如果这张图里报错，NSAG 如何查看详细日志？", picture, "", false},
		{"如果网关异常，请看这张图", picture, "", false},
		{"我不是让你看这张图，NSAG 如何查日志？", picture, "", false},
		{"这张截图怎么导出？", picture, "", false},
		{"截图里显示 403，NSAG 如何查看访问日志？", picture, "", false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			calls, downloads = nil, nil
			raw := fmt.Sprintf(`{"conversationType":"2","conversationId":"room","msgId":"m%d","createAt":1050,"senderCorpId":"org","senderStaffId":"u%d","chatbotUserId":"bot","isInAtList":true,"msgtype":"text",%s"text":{"content":%q,%s}}`, i, i, tc.extra, tc.text, tc.quote)
			m, err := dingtalk.ParseSupportMessage([]byte(raw), "org")
			require.NoError(t, err)
			receive(t, s, m)
			process(t, s)
			reply := deliver(t, s, "sent")
			require.Empty(t, reply.AtUserIDs)
			require.Empty(t, reply.Images)
			if tc.notice {
				require.Empty(t, calls)
				require.Empty(t, downloads)
				for _, part := range []string{"引用", "同一条消息", "脱敏截图", "产品", "版本", "现象"} {
					require.Contains(t, reply.Text, part)
				}
				return
			}
			require.Len(t, calls, 1)
			require.NotContains(t, calls[0].Prompt, "previous_case")
			if tc.extra == current {
				require.Equal(t, []string{"current-code"}, downloads)
				require.Len(t, calls[0].Images, 1)
			} else {
				require.Empty(t, downloads)
			}
		})
	}
}

func TestQuotedScreenDoesNotTransferAnotherUsersSelection(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Image = func(_ context.Context, code string) ([]byte, error) {
		require.Contains(t, []string{"one", "two"}, code)
		return pngData(t, code[0]), nil
	}
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if calls == 1 {
			require.Len(t, in.Images, 2)
			return ask("affected_object", "哪张图是当前故障？"), nil
		}
		require.Len(t, in.Images, 1)
		require.Contains(t, in.Prompt, `"image_no":2`)
		require.Contains(t, in.Prompt, `"original":"NSAG 登录失败"`)
		return ask("fault_time", "请提供报错时间。"), nil
	})
	s := open(t, c)
	first := message("first", ingress.UserIdentity("org", "alice"), "NSAG 登录失败", 900)
	first.Images = []ingress.Image{{Number: 1, Code: "one"}, {Number: 2, Code: "two"}}
	receive(t, s, first)
	process(t, s)
	deliver(t, s, "sent")
	for i, tc := range []struct{ user, quote string }{
		{"bob", "out-first"},
		{"alice", "out-unrelated"},
		{"alice", "out-first"},
	} {
		raw := fmt.Sprintf(`{"conversationType":"2","conversationId":"room","msgId":"answer-%d","createAt":1050,
			"senderCorpId":"org","senderStaffId":"%s","chatbotUserId":"bot","msgtype":"text","text":{"content":"看第二张",
			"isReplyMsg":true,"repliedMsg":{"msgId":"%s","senderId":"bot","msgType":"text","content":{"text":"引文测试"}}}}`, i, tc.user, tc.quote)
		m, err := dingtalk.ParseSupportMessage([]byte(raw), "org")
		require.NoError(t, err)
		require.True(t, m.ReplyToBot)
		receive(t, s, m)
		process(t, s)
		reply := deliver(t, s, "sent")
		if tc.user != "alice" || tc.quote != "out-first" {
			require.Equal(t, 1, calls)
			require.Contains(t, reply.Text, "脱敏截图")
		} else {
			require.Equal(t, 2, calls)
			require.Contains(t, reply.Text, "报错时间")
		}
	}
}
