package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestProbeKeepsReportedComparisonButRejectsCheckingAnotherLink(t *testing.T) {
	const question = "主机偶尔 ping 不通备机的心跳地址。双机页面同时报对端心跳超时。两边到后端资源的检测一直正常，用户访问也正常。"
	tools := turnTools{question: question, probe: diagnosticTarget(question), evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "双机", Excerpt: "核对两端心跳接口和角色。"}},
	}}
	require.Equal(t, peerLink, tools.probe)
	for _, tc := range []struct{ text, reason string }{
		{"用户已确认后端检测正常。", ""},
		{"已确认两端到后端资源的检测一直正常，用户访问也正常。", ""},
		{"后端正常不能证明心跳正常。", ""},
		{"心跳超时但后端正常。", ""},
		{"业务正常、后端检测正常。", ""},
		{"请确认后端检测正常。", "target_mismatch"},
		{"先在后端检查是否正常。", "target_mismatch"},
		{"后端不正常。", "target_mismatch"},
		{"后端超时但用户访问正常。", "target_mismatch"},
		{"已确认后端正常，再查后端的访问日志。", "target_mismatch"},
		{"已确认后端正常后请检查后端日志。", "target_mismatch"},
		{"尚未确认后端正常。", "target_mismatch"},
		{"已确认后端正常，请提供 ping 目标端口。", "probe_protocol"},
		{"后端正常，先检查后端的访问日志。", "target_mismatch"},
		{"后端正常，建议切换主备。", "probe_change"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对两端心跳接口和角色。** " + tc.text, EvidenceIDs: []string{"A"}})
			require.Equal(t, tc.reason, reason)
		})
	}
	require.Equal(t, "target_mismatch", peerLink.rejection("用户已确认后端正常，核对心跳接口。", "心跳超时。"))
	const app = "到后端服务器 ping 不通，已确认心跳正常。"
	require.Equal(t, applicationEndpoint, diagnosticTarget(app))
	require.Empty(t, applicationEndpoint.rejection("已确认心跳正常，请核对后端的收包记录。", app))
	require.Equal(t, "target_mismatch", applicationEndpoint.rejection("请确认心跳正常，再查后端的收包记录。", app))
}

func TestProbeMixedFailuresKeepBothSearchTargets(t *testing.T) {
	for _, question := range []string{
		"主备心跳超时，后端也超时。",
		"主备心跳超时，后端有丢包但用户访问正常。",
		"后端 ping 不通，心跳超时但同步状态正常。",
		"主备心跳超时，后端是否正常？",
		"主备心跳超时，请确认后端正常。",
		"主备心跳超时，尚未确认后端正常。",
	} {
		t.Run(question, func(t *testing.T) {
			target := diagnosticTarget(question)
			require.Equal(t, unspecified, target)
			require.False(t, target.unrelatedPassage("核对心跳接口"))
			require.False(t, target.unrelatedPassage("检查后端收到的请求"))
		})
	}
}
