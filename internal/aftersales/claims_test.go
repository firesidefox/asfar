package aftersales_test

import (
	"context"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestReviewedTroubleshootingAndCapabilityClaims(t *testing.T) {
	for _, tc := range []struct {
		title, excerpt string
		allow          bool
	}{
		{"无法登录", "请检查诊断日志。", true},
		{"NSAG 售后支持手册.md", "查看诊断日志。", true},
		{"故障处理", "页面提示“服务不可用”时，查看诊断日志。", true},
		{"服务不可用", "若用户无法登录，请导出诊断日志。", true},
		{"排查", "用户无法登录时，检查版本号并导出诊断日志。", true},
		{"诊断", "在 7.0.29.2 的管理页面导出诊断日志。", true},
		{"无法登录", "这不是诊断日志问题。", false},
		{"所有证书都无法登录", "检查诊断日志。", false},
		{"售后支持：已支持证书登录", "查看诊断日志。", false},
		{"无法登录", "检查诊断日志，该版本已修复此问题。", false},
		{"故障处理", "服务不可用时，查看诊断日志并确认此版本兼容 CA。", false},
		{"排查", "7.0.29.2 无法登录，请检查诊断日志。", false},
		{"排查", "此版本服务不可用，请检查诊断日志。", false},
		{"排查", "若用户无法登录，检查诊断日志，随后能通过证书登录。", false},
		{"排查", "查看诊断日志，现场版本为 7.0.29.2。", false},
	} {
		t.Run(tc.title+tc.excerpt, func(t *testing.T) {
			c := setup(t)
			c.Products = pair(t)
			all := catalog.Scope{All: true}
			c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: all}}
			item := retrieval.Item{ID: "D", Title: tc.title, Content: tc.excerpt, Revision: "1", Approved: true, Scope: all}
			var err error
			c.Knowledge, err = retrieval.New([]retrieval.Product{{
				ID: "nsag", Name: "NSAG", Enabled: true,
				Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{item}}},
			}})
			require.NoError(t, err)
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				return guide(lookup(t, in).ID), nil
			})
			s := open(t, c)
			receive(t, s, message("diagnostic", "member", "NSAG 如何查看诊断日志", 100))
			process(t, s)
			body := deliver(t, s, "sent").Text
			if tc.allow {
				require.Contains(t, body, tc.excerpt)
				require.Contains(t, body, tc.title)
				require.NotContains(t, body, "尚待核验")
			} else {
				require.NotContains(t, body, tc.excerpt)
				require.Contains(t, body, "尚待核验")
			}
		})
	}
}

func TestEvidenceRequestCannotSmuggleClaims(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	var question string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		return ask("purpose", question), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		id, text string
		allow    bool
	}{
		{"image", "能否补充脱敏报错截图？", true},
		{"log", "请问，您能否提供相关日志？", true},
		{"claim", "该版本可以使用证书登录，需要操作步骤吗？", false},
		{"login", "能否使用证书登录？", false},
		{"mixed", "能否补充截图，该版本已支持证书登录？", false},
		{"compatibility", "能否提供该版本兼容 CA 的证明？", false},
	} {
		question = tc.text
		receive(t, s, message(tc.id, tc.id, "NSAG 证书问题", 100))
		process(t, s)
		body := deliver(t, s, "sent").Text
		if tc.allow {
			require.Equal(t, question, body)
		} else {
			require.NotContains(t, body, question)
			require.Contains(t, body, "尚待核验")
		}
	}
}
