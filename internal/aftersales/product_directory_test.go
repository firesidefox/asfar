package aftersales_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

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
