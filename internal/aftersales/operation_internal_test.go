package aftersales

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestOperationChecksOriginalScope(t *testing.T) {
	const lead = "以下操作仅限已确认的维护窗口。\n"
	const step = "1. 重启服务。"
	const guarded = "以下操作仅限已确认的维护窗口：\n- 请重启服务。"
	for name, change := range map[string]func(*citation){
		"product":  func(c *citation) { c.product = "aisg" },
		"role":     func(c *citation) { c.role = "target" },
		"object":   func(c *citation) { c.object = "two" },
		"version":  func(c *citation) { c.item.ApplicableTo = "7.0.29.1" },
		"binding":  func(c *citation) { c.item.OriginalSpan.Source = "other/doc" },
		"document": func(c *citation) { c.item.DocumentID = "other" },
		"gap":      func(c *citation) { c.item.OriginalSpan.Part++; c.item.MatchStart++ },
		"part":     func(c *citation) { c.item.MatchStart++ },
		"revision": func(c *citation) { c.item.OriginalSpan.Text += "其他版本" },
		"unread":   func(c *citation) { c.original = false },
		"search":   func(c *citation) { c.item.OriginalSpan = nil; c.original = false },
	} {
		t.Run(name, func(t *testing.T) {
			tools := turnTools{evidence: map[string]citation{}}
			q := retrieval.Query{ProductID: "nsag", VersionRole: "current", ObjectRef: "one"}
			var ids []string
			offset := 0
			for i, text := range []string{lead, step} {
				item := retrieval.Evidence{ID: string("ab"[i]), DocumentID: "doc", MatchStart: i + 1, Readable: true, ReviewStatus: "approved", ApplicableTo: "7.0.29.2", SourceType: "document", Excerpt: text}
				search := item
				item.OriginalSpan = &retrieval.OriginalSpan{Text: lead + step, Start: offset, End: offset + len(text), Part: i + 1, Source: "kb/doc"}
				tools.retainOriginal(q, &item)
				tools.retainEvidence(q, &search)
				require.Equal(t, item.ID, search.ID)
				ids = append(ids, item.ID)
				offset += len(text)
			}
			require.Empty(t, tools.unsupportedOperation(guarded, ids))
			require.Equal(t, "重启", tools.unsupportedOperation("请重启服务。", ids[1:]))
			c := tools.evidence[ids[1]]
			change(&c)
			tools.evidence[ids[1]] = c
			require.Equal(t, "重启", tools.unsupportedOperation(guarded, ids))
			require.Equal(t, "重启", tools.unsupportedOperation("请重启服务。", ids))
		})
	}
}

func TestOperationChecksOriginalOrderAndBothBoundaries(t *testing.T) {
	const opening = "核对诊断日志。"
	const lead = "以下操作仅限已确认的维护窗口。\n"
	const step = "1. 重启服务。"
	const bare = "请重启服务。"
	const guarded = "以下操作仅限已确认的维护窗口：\n- 请重启服务。"
	for _, tc := range []struct {
		name, before, selected, after, answer, cite string
		allow                                       bool
	}{
		{"lead omitted", lead, step, "", bare, "b", false},
		{"lead cited backwards", lead, step, "", bare, "ba", false},
		{"complete reordered", lead, step, "", guarded, "ba", true},
		{"cannot cite the hidden condition", lead, step, "", guarded, "b", false},
		{"negative prefix", "请勿", "重启服务。", "", bare, "b", false},
		{"hidden suffix", "", "重启服务", "前必须确认维护窗口。", bare, "b", false},
		{"split action", "重", "启服务。", "", bare, "ba", true},
		{"switch restriction", lead, "1. 切换主备。", "", "切换主备。", "b", false},
		{"switch full", lead, "1. 切换主备。", "", "以下操作仅限已确认的维护窗口：\n- 切换主备。", "ba", true},
		{"split word", "仅在维护窗", "口内，重启服务。", "", "仅在维护窗口内，重启服务。", "ab", true},
		{"independent following step", "请勿执行以下操作。\n- 删除配置。\n## 新步骤\n", step, "", bare, "b", true},
		{"list continuation", lead + "1. 记录日志。\n", "2. 重启服务。", "", bare, "b", false},
		{"short limit hidden", "仅在维护窗口内：\n1. 记录日志。\n", "2. 重启服务。", "", bare, "b", false},
		{"short limit clipped", "仅在维护", "窗口内：\n1. 记录日志。\n2. 重启服务。", "", "仅在维护窗口内：重启服务。", "b", false},
		{"short limit reordered", "仅在维护", "窗口内：\n1. 记录日志。\n2. 重启服务。", "", "仅在维护窗口内：重启服务。", "ba", true},
		{"short limit missing middle", "仅在维护窗口内：\n", "1. 记录日志。\n", "2. 重启服务。", "仅在维护窗口内：重启服务。", "ac", false},
		{"short prohibition hidden", "禁止执行：\n- 停机。\n", "- 重启服务。", "", bare, "b", false},
		{"short prohibition next section", "禁止执行：\n- 停机。\n## 独立步骤\n", "- 重启服务。", "", bare, "b", true},
		{"short switch limit", "仅在维护窗口内：\n- 记录状态。\n", "- 切换主备。", "", "切换主备。", "b", false},
		{"blank gap", lead, "1. 记录日志。\n", "2. 重启服务。", guarded, "ac", false},
		{"unseen separate action", "重启服务。", "查看登录日志。", "", bare, "b", false},
		{"closing clause", "检查设备，\n", "重启服务。", "", bare, "b", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parts := []string{tc.before, tc.selected, tc.after}
			full := strings.Join(parts, "")
			tools := turnTools{question: "如何排查？", evidence: map[string]citation{"intro": {product: "nsag", item: retrieval.Evidence{Excerpt: opening}}}}
			offset := 0
			for i, s := range parts {
				span := &retrieval.OriginalSpan{Source: "kb/doc", Part: i + 1, Text: full, Start: offset, End: offset + len(s)}
				tools.evidence[string("abc"[i])] = citation{product: "nsag", role: "current", object: "one", original: true, item: retrieval.Evidence{
					DocumentID: "doc", Readable: true, MatchStart: i + 1, SourceType: "document", ApplicableTo: "7.0.29.2", ReviewStatus: "approved", Excerpt: s, OriginalSpan: span,
				}}
				offset += len(s)
			}
			ids := append([]string{"intro"}, strings.Split(tc.cite, "")...)
			_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**" + opening + "**\n\n" + tc.answer, EvidenceIDs: ids})
			if tc.allow {
				require.Empty(t, reason)
			} else {
				require.Contains(t, []string{"unsafe_operation", "passage_not_used"}, reason)
				if switchAction.MatchString(tc.answer) {
					require.False(t, tools.verifiedSwitchover(tc.answer, ids))
				} else {
					require.Equal(t, "重启", tools.unsupportedOperation(tc.answer, ids))
				}
			}
		})
	}
}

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
		{"window-list", "以下操作仅限已确认的维护窗口。\n1. 重启服务。", "请重启服务。", false},
		{"warning-list", "以下操作请勿执行。\n1. 重启服务。", "请重启服务。", false},
		{"single-plain-step", "禁止执行以下操作。\n\n重启服务。", "请重启服务。", false},
		{"list-keep-window", "以下操作仅限已确认的维护窗口。\n1. 重启服务。", "以下操作仅限已确认的维护窗口：\n- 请重启服务。", true},
		{"list-relaxed-window", "以下操作仅限已确认的维护窗口。\n1. 重启服务。", "以下操作仅限空闲时段。\n1. 重启服务。", false},
		{"list-never-turn-prohibition-into-window", "请勿执行以下操作。\n- 重启服务。", "以下操作仅限维护窗口。\n- 重启服务。", false},
		{"list-warning-preserved", "请勿执行以下操作。\n- 重启服务。", "请勿重启服务。", true},
		{"second-restricted-step", "严禁执行下列操作：\n1. 停机。\n2. 清空配置。", "请清空配置。", false},
		{"second-window-step", "仅在维护窗口内执行下列步骤。\n1. 查看日志。\n2. 重启服务。", "请重启服务。", false},
		{"short-window", "仅在维护窗口内：\n1. 记录日志。\n2. 重启服务。", "请重启服务。", false},
		{"short-prohibition", "禁止执行：\n1. 停机。\n2. 清空配置。", "请清空配置。", false},
		{"short-formatted", "**仅限维护窗口：**\n\n- 查看日志。\n- 重启服务。", "重启服务。", false},
		{"short-maintain-limit", "仅在维护窗口内:\r\n1. 记录日志。\r\n2. 重启服务。", "仅在维护窗口内：\n- 请重启服务。", true},
		{"short-chinese-number", "请勿执行：\n1、停机。\n2、清空配置。", "2、清空配置。", false},
		{"short-chinese-order", "严禁执行：\n一、停机。\n二、清空配置。", "二、清空配置。", false},
		{"short-chinese-preserved", "仅在维护窗口内：\n一、停机。\n二、重启服务。", "仅在维护窗口内：重启服务。", true},
		{"short-weaker-limit", "仅在批准的维护窗口内：\n1. 查看日志。\n2. 重启服务。", "仅在维护窗口内：\n- 重启服务。", false},
		{"ordinary-list", "可以参考：\n1. 记录日志。\n2. 重启客户端。", "请重启客户端。", true},
		{"different-section", "以下操作请勿执行。\n- 停机。\n## 维护\n- 重启服务。", "请重启服务。", true},
		{"unrelated-prose", "以下操作步骤供参考。\n1. 重启客户端。", "请重启客户端。", true},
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

func TestPublishedDisruptiveOperationsKeepPassageBoundaries(t *testing.T) {
	tools := turnTools{question: "登录失败，如何排查？", evidence: map[string]citation{
		"x": {product: "nsag", item: retrieval.Evidence{DocumentID: "doc-a", Excerpt: "核对诊断日志。以下操作请勿执行。\n- 删除配置。"}},
		"y": {product: "nsag", item: retrieval.Evidence{DocumentID: "doc-b", Excerpt: "- 重启服务。"}},
	}}
	body, reason := tools.publishedGuidance(codex.AnswerItem{
		Kind: "guidance", Text: "**核对诊断日志。**\n\n请重启服务。", EvidenceIDs: []string{"x", "y"},
	})
	require.Empty(t, reason)
	require.NotEmpty(t, body)
}
