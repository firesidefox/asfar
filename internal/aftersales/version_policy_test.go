package aftersales_test

import (
	"context"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedNSAGVersionPolicyUsesOriginal(t *testing.T) {
	pilot := publishedPilot(t)
	for _, tc := range []struct {
		question, answer string
		facts            []string
	}{
		{fixtureQuestions(t, "SYN-20261221-VERSION-STATUS-001")[0], "7.0.30.1 已发布抗量子功能，当前默认不推荐普通现场升级。", []string{"7.0.30.1", "默认不推荐"}},
		{fixtureQuestions(t, "SYN-20261221-VERSION-STATUS-001")[1], "7.0.29.3 是国外项目专供分支基点。7.0.30.0 未正式发布。", []string{"国外项目专供分支基点", "未正式发布项目构建"}},
		{fixtureQuestions(t, "SYN-20261221-VERSION-SOURCE-001")[0], "7.0.28.4 为正式发布版本。", []string{"7.0.28.4", "正式发布历史演进阶段"}},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			c := pilot(t)
			calls := 0
			var approved bool
			c.Observe = func(d aftersales.Diagnostic) {
				approved = approved || d.Stage == "version_policy_check" && d.Outcome == "accepted"
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				return codex.Result{}, codex.ErrResult
			})
			s := open(t, c)
			receive(t, s, message("policy", "one", tc.question, c.Clock().UnixMilli()+1))
			process(t, s)
			d := deliver(t, s, "sent")
			require.Zero(t, calls)
			require.True(t, approved)
			require.Contains(t, d.Text, "版本支持基线.md")
			for _, fact := range tc.facts {
				require.Contains(t, d.Text, fact)
			}
		})
	}
}

func TestPublishedNSAGVersionSourceStaysWithConfirmedDevice(t *testing.T) {
	c := publishedPilot(t)(t)
	var sourceUnavailable bool
	c.Observe = func(d aftersales.Diagnostic) {
		sourceUnavailable = sourceUnavailable || d.Stage == "release_source" && d.Outcome == "not_configured"
	}
	c.Runtime = runtimeFunc(func(_ context.Context, _ codex.Input) (codex.Result, error) {
		t.Error("release status and the missing exact source are verified by the service")
		return codex.Result{}, codex.ErrResult
	})
	questions := fixtureQuestions(t, "SYN-20261221-VERSION-SOURCE-001")
	s := open(t, c)
	for i, question := range questions {
		receive(t, s, message(question, "one", question, c.Clock().UnixMilli()+int64(i+1)))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, "7.0.28.4")
		if i == 1 {
			require.Contains(t, d.Text, "尚未配置对应的已核实源码快照")
			require.Contains(t, d.Text, "〔nsag · 产品中心版本及源码绑定〕")
		}
	}
	require.True(t, sourceUnavailable)
}
