package ingress

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestCardQuoteInvisibleTokenRoundTrip(t *testing.T) {
	key := make([]byte, 32)
	token := CardQuoteToken(key, "question-1")
	encoded := EncodeCardQuoteToken(token)
	require.Len(t, token, 36)
	require.Equal(t, 132, utf8.RuneCountInString(encoded))
	for _, r := range encoded {
		require.True(t, unicode.Is(unicode.Cf, r), "the marker must contain only invisible format characters")
	}
	require.NotContains(t, encoded, "\n")
	require.NotContains(t, encoded, token)
	require.NotContains(t, encoded, "\u200b", "DingTalk strips zero-width spaces")
	require.NotContains(t, encoded, "\u200d")
	require.NotEqual(t, encoded, EncodeCardQuoteToken(CardQuoteToken(key, "question-2")))

	tokens, ok := DecodeCardQuoteTokens("**已核对资料。**" + encoded)
	require.True(t, ok)
	require.Equal(t, []string{token}, tokens)
	for _, bad := range []string{"", "WNQ-123", "WNQ-0123456789ABCDEF0123456789ABCDEF", "other-prefix-0123456789abcdef0123456789abcdef"} {
		require.Empty(t, EncodeCardQuoteToken(bad))
	}
}

func TestCardQuoteDecodeSupportsLegacyAndMultipleMarkers(t *testing.T) {
	first := "WNQ-0123456789abcdef0123456789abcdef"
	second := "WNQ-abcdef0123456789abcdef0123456789"
	legacyToken := "WNQ-" + strings.Repeat("1b", 16)
	legacyMarker := cardQuoteDelimiter + strings.Repeat(legacyQuoteDigits, 16) + cardQuoteDelimiter
	for _, tc := range []struct {
		text   string
		tokens []string
	}{
		{"普通答复", nil},
		{"普通答复：" + first, nil},
		{"普通答复\n" + CardQuoteMarker + first, []string{first}},
		{"普通答复" + EncodeCardQuoteToken(first), []string{first}},
		{"普通答复" + legacyMarker, []string{legacyToken}},
		{EncodeCardQuoteToken(first) + EncodeCardQuoteToken(first), []string{first, first}},
		{CardQuoteMarker + first + "\n" + EncodeCardQuoteToken(second), []string{first, second}},
		{EncodeCardQuoteToken(first) + "\n" + CardQuoteMarker + second, []string{first, second}},
		{legacyMarker + EncodeCardQuoteToken(first), []string{legacyToken, first}},
	} {
		tokens, ok := DecodeCardQuoteTokens(tc.text)
		require.True(t, ok)
		require.Equal(t, tc.tokens, tokens)
	}
}

func TestCardQuoteRejectsMalformedOrIncompleteMarker(t *testing.T) {
	token := "WNQ-0123456789abcdef0123456789abcdef"
	valid := EncodeCardQuoteToken(token)
	legacyMarker := cardQuoteDelimiter + strings.Repeat(legacyQuoteDigits, 16) + cardQuoteDelimiter
	for _, invalid := range []string{
		string(cardQuoteSeparator),
		cardQuoteDelimiter,
		strings.TrimSuffix(valid, cardQuoteDelimiter),
		strings.TrimSuffix(valid, string(cardQuoteSeparator)),
		strings.TrimPrefix(valid, string(cardQuoteSeparator)),
		cardQuoteDelimiter + strings.Repeat("\u200b", 63) + cardQuoteDelimiter,
		cardQuoteDelimiter + strings.Repeat("\u200b", 65) + cardQuoteDelimiter,
		cardQuoteDelimiter + strings.Repeat("\u200b", 63) + "文" + cardQuoteDelimiter,
		strings.ReplaceAll(legacyMarker, "\u200b", ""),
		cardQuoteDelimiter + strings.Repeat("\u200c", 127) + cardQuoteDelimiter,
		cardQuoteDelimiter + strings.Repeat("\u200c", 129) + cardQuoteDelimiter,
		cardQuoteDelimiter + strings.Repeat("\u200c", 127) + "\u200d" + cardQuoteDelimiter,
		CardQuoteMarker + "WNQ-incomplete",
		CardQuoteMarker + token + "0",
		CardQuoteMarker + strings.ToUpper(token),
		valid + "\n" + CardQuoteMarker + "WNQ-incomplete",
		CardQuoteMarker + token + "\n" + string(cardQuoteSeparator),
	} {
		tokens, ok := DecodeCardQuoteTokens(invalid)
		require.False(t, ok)
		require.Empty(t, tokens)
		require.True(t, HasCardQuoteMarker(invalid))
	}
	require.True(t, HasCardQuoteMarker(valid))
	require.True(t, HasCardQuoteMarker(CardQuoteMarker+token))
	require.False(t, HasCardQuoteMarker("普通答复"))
	require.False(t, HasCardQuoteMarker(token))
}
