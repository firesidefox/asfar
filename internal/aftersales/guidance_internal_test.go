package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestGuidanceRepairKeepsOrderedSubset(t *testing.T) {
	original := []string{"A", "B", "B", "C"}
	require.True(t, keptCitations([]string{"A", "C"}, original))
	require.True(t, keptCitations([]string{"B"}, original))
	for _, ids := range [][]string{nil, {"A", "D"}, {"B", "A"}, {"B", "B"}} {
		require.False(t, keptCitations(ids, original), ids)
	}
}

func TestPublishedGuidanceChecksRequiredCommandArguments(t *testing.T) {
	const excerpt = "核对当前配置。执行 `net show table <TableId>` 或 `device inspect <名称>`。" +
		"可执行 `device status [name]`。另有 `device list` 和 `device list <name>`。字段 `set Host <value>`。"
	tools := turnTools{evidence: map[string]citation{"A": {item: retrieval.Evidence{Title: "检查", Excerpt: excerpt}}}}
	for _, tc := range []struct {
		text, reason string
	}{
		{"依次执行 `device list`、`net show table`。", "missing_argument"},
		{"运行 `device inspect`。", "missing_argument"},
		{"\n```text\nnet show table\n```", "missing_argument"},
		{"记录实际表号，按表号核对路由。", ""},
		{"核对 `set Host` 字段的实际值。", ""},
		{"执行 `device status`。", ""},
		{"执行 `device list`。", ""},
		{"执行 `device inspect nodeA`。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**核对当前配置。** " + tc.text, EvidenceIDs: []string{"A"},
		})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestProbeCollectsMissingContextAfterChange(t *testing.T) {
	tools := turnTools{probe: applicationEndpoint, evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "网络", Excerpt: "核对出接口和源地址。"}},
	}}
	for _, tc := range []struct {
		question string
		ask      bool
	}{
		{"升级到 2.1 版本后，后端网络检测不通", true},
		{"计划升级到 2.1 版本后再测后端", false},
		{"后端网络检测不通", false},
		{"升级后后端网络检测不通，用户访问正常，已核对安装包和补丁号", false},
	} {
		tools.question = tc.question
		reply, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对出接口和源地址。**", EvidenceIDs: []string{"A"}})
		require.Empty(t, reason)
		if tc.ask {
			require.Contains(t, reply, "实际访问")
			require.Contains(t, reply, "补丁号")
		} else {
			require.NotContains(t, reply, "实际访问")
			require.NotContains(t, reply, "补丁号")
		}
	}
}

func TestProbeGuidanceSeparatesCautionsAndChecksFromClaims(t *testing.T) {
	tools := turnTools{probe: applicationEndpoint, evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "网络", Excerpt: "核对出接口和源地址。"}},
	}}
	for _, tc := range []struct{ text, reason string }{
		{"请先不要切换主备、修改路由或重启设备。", ""},
		{"不要先切换主备。核对实际业务是否可用。", ""},
		{"查看高可用状态，确认用户能否正常访问。", ""},
		{"不切换主备，建议重启设备。", "probe_change"},
		{"不得不切换主备。", "probe_change"},
		{"不要先切换主备、修改路由后再测。", "probe_change"},
		{"不要切换主备。请删除配置。", "unsafe_operation"},
		{"核对业务是否可用，当前版本支持此功能。", "unverified_claim"},
		{"高可用状态正常，当前版本已修复。", "unverified_claim"},
		{"该功能在本版本可用。", "unverified_claim"},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**核对出接口和源地址。** " + tc.text, EvidenceIDs: []string{"A"},
		})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}
