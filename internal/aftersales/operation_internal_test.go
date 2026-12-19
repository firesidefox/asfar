package aftersales

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedDisruptiveOperations(t *testing.T) {
	const opening = "核对诊断日志。"
	for _, tc := range []struct {
		name, source, answer string
		allowed              bool
	}{
		{"reversed-warning", "请勿重启服务。", "请重启服务。", false},
		{"different-object", "重启客户端。", "重启网关。", false},
		{"different-resource", "删除临时证书。", "删除原证书。", false},
		{"changed-scope", "清空测试资源的缓存。", "清空所有资源的缓存。", false},
		{"missing-window", "仅在维护窗口内，确认业务已迁移后停服。", "确认业务已迁移后停服。", false},
		{"wrapped-condition", "仅在维护窗口内：\n重启服务。", "请重启服务。", false},
		{"wrapped-preserved", "仅在维护窗口内：\n重启服务。", "仅在维护窗口内：重启服务。", true},
		{"missing-prerequisite", "原值为空时，清空这个字段。", "清空这个字段。", false},
		{"question-as-instruction", "重启服务？", "重启服务。", false},
		{"notice-and-action", "请勿删除配置。", "无需停服，建议删除配置。", false},
		{"same-clause", "请勿删除配置。", "不要重启服务但请删除配置。", false},
		{"double-negative", "请勿停机。", "不得不停机。", false},
		{"mixed-actions", "重启客户端。不要清空配置。", "重启客户端。清空配置。", false},
		{"warnings-only", "", "请勿重启代理服务，不要停服或删除原配置。", true},
		{"no-clear", "", "无需清空缓存。", true},
		{"conditional-restart", "仅在维护窗口内，确认业务已迁移后重启代理服务。", "1. 请仅在维护窗口内，确认业务已迁移后**重启代理服务**。", true},
		{"conditional-undo", "- 原值为空时，清空这个字段。", "原值为空时, 请清空这个字段。然后重新发布并复测。", true},
		{"read-only-check", "请保留重启记录。", "核对上次重启记录。", true},
		{"read-only-state", "核对资源禁用状态。", "请检查资源是否已禁用。", true},
		{"check-then-change", "核对资源禁用状态。", "请检查资源是否已禁用，然后禁用其他资源。", false},
		{"command-not-exempt", "", "请勿重启代理服务或运行 systemctl。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := turnTools{question: "登录失败，如何排查？", evidence: map[string]citation{
				"x": {product: "nsag", item: retrieval.Evidence{Excerpt: opening + tc.source}},
			}}
			body, reason := tools.publishedGuidance(codex.AnswerItem{
				Kind: "guidance", Text: "**" + opening + "**\n\n" + tc.answer, EvidenceIDs: []string{"x"},
			})
			if tc.allowed {
				require.Empty(t, reason)
				require.NotEmpty(t, body)
			} else {
				require.Equal(t, "unsafe_operation", reason)
				require.Empty(t, body)
			}
		})
	}
}
