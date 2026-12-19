package aftersales

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestTicketHitExcerptKeepsUnicodeAndOriginalCase(t *testing.T) {
	m := ticketMatch{head: &ticketHead{}, terms: make([]bool, 2)}
	text := strings.Repeat("测😊", 100) + "TLS 握手失败" + strings.Repeat("后续", 100)
	m.search([]string{"tls", "握手失败"}, text, &ticketHit{TurnID: "one", Kind: "reply"})
	require.True(t, m.terms[0])
	require.True(t, m.terms[1])
	hit := m.head.SearchHits[0]
	require.True(t, utf8.ValidString(hit.Excerpt))
	require.Contains(t, hit.Excerpt, "TLS 握手失败")
	require.True(t, strings.HasPrefix(hit.Excerpt, "…"))
	require.True(t, strings.HasSuffix(hit.Excerpt, "…"))
	require.LessOrEqual(t, utf8.RuneCountInString(hit.Excerpt), 102)
	require.LessOrEqual(t, utf8.RuneCountInString(hit.Excerpt[:strings.Index(hit.Excerpt, "TLS")]), 17)
}

func TestTicketHitPreviewsAreBoundedAndPreferMultipleKeywords(t *testing.T) {
	m := ticketMatch{head: &ticketHead{}, terms: make([]bool, 2)}
	for i := int64(1); i < 5; i++ {
		m.search([]string{"tls", "握手"}, "TLS", &ticketHit{TurnID: "early", Kind: "reply", seq: i})
	}
	m.search([]string{"tls", "握手"}, "TLS 握手", &ticketHit{TurnID: "best", Kind: "question", seq: 5})
	require.Equal(t, 5, m.head.SearchHitCount)
	require.Len(t, m.head.SearchHits, ticketHitPreviewLimit)
	require.Equal(t, "best", m.head.SearchHits[0].TurnID)
	require.EqualValues(t, 1, m.head.SearchHits[1].seq)
}
