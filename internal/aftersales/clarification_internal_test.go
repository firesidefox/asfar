package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestTextIncidentQuestionKeepsGroundedChoices(t *testing.T) {
	const msg = "NSAG 管理台白屏。"
	input := modelInput{Message: msg, Site: catalog.Observations{{ProductID: "nsag"}}}
	for _, question := range []string{
		"请补充一张脱敏截图。", "请将错误截图一并发来。", "白屏前的最后一步是什么？",
		"登录前就白屏还是登录后白屏？", "请补充浏览器的原始报错。", "首次出现问题是在什么时间？",
	} {
		item := codex.AnswerItem{Kind: "clarify", Field: "affected_object", Question: question}
		got, reason := input.checkedClarification(item, msg)
		require.Empty(t, reason, question)
		require.Equal(t, item, got)
	}
	item := codex.AnswerItem{Kind: "clarify", Field: "affected_object", Question: "要核对哪一台？",
		Options: []codex.Option{{Label: "图一"}, {Label: "图二"}}}
	for _, p := range []modelInput{
		{Images: []imageRef{{Number: 1}, {Number: 2}}},
		{Images: []imageRef{{Number: 1}}, Missing: []int{2}},
	} {
		got, reason := p.checkedClarification(item, msg)
		require.Empty(t, reason)
		require.Equal(t, item, got)
	}
	safe, reason := input.checkedClarification(item, msg)
	require.Equal(t, "incident_detail", reason)
	require.Empty(t, safe.Options)
	require.Equal(t, blankStageCheck, safe.Question)
	for _, text := range []string{"NSAG 登录后管理台白屏。", "NSAG 管理台白屏，请转给研发。", "NSAG 管理页面反代怎么配置？"} {
		input.Message = text
		version := codex.AnswerItem{Kind: "clarify", Field: "version", Question: "请补充完整安装版本。"}
		got, reason := input.checkedClarification(version, text)
		require.Empty(t, reason)
		require.Equal(t, version, got)
	}
}
