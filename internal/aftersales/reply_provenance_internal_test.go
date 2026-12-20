package aftersales

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestReplyProvenanceExcludesRejectedAndUnusedPassages(t *testing.T) {
	// No diagnostic sink is needed for business archives.
	s := &Service{provenance: &ReplyProvenance{Publication: strings.Repeat("a", 64), Guidance: GuidanceRevision}}
	tools := turnTools{service: s, evidence: map[string]citation{
		"rejected": {sourceHash: strings.Repeat("b", 16)},
		"selected": {sourceHash: strings.Repeat("c", 16)},
		"used":     {sourceHash: strings.Repeat("d", 16)},
	}}
	tools.citations("guidance", "unverified_claim", time.Time{}, []string{"rejected"})
	tools.citations("repair_passages", "selected", time.Time{}, []string{"selected", "used"})
	require.Empty(t, s.provenance.Sources)
	tools.citations("repair", "accepted", time.Time{}, []string{"used", "unknown", "used"})
	answer := output{Body: "核对后重试。", Composed: true, Next: &conversation{LastGuidance: "核对后重试。"}}
	s.attachProvenance(&answer)
	require.Equal(t, []string{strings.Repeat("d", 16)}, answer.Provenance.Sources)
	require.Equal(t, answer.Provenance.Sources, answer.Next.LastSources)
}

func TestReplyProvenanceFailureNoticeDoesNotCiteDiscardedAnswer(t *testing.T) {
	s := &Service{provenance: &ReplyProvenance{Publication: strings.Repeat("a", 64), Guidance: GuidanceRevision, RuntimeCalled: true, Sources: []string{strings.Repeat("b", 16)}}}
	out := output{Body: "本轮未能完成排查，请稍后重试。"}
	s.attachProvenance(&out)
	require.NotNil(t, out.Provenance)
	require.Empty(t, out.Provenance.Sources)
}

func TestIssueReceiptAfterToolCloseCannotChangeStatus(t *testing.T) {
	tools := turnTools{service: &Service{cfg: Config{ComposeGuidance: true}}, message: "NSAG 工单 #321 当前进度？"}
	require.True(t, tools.rememberIssue("321", "first", "已取得本轮回执", false))
	tools.closed = true
	require.False(t, tools.rememberIssue("321", "late", "已关闭", false))
	require.NotContains(t, tools.issueReply, "已关闭")
	require.False(t, tools.issueNotices["late"])
}
