package ingress

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// CardQuoteMarker recognizes the visible reference used by older cards.
const CardQuoteMarker = "回复关联码："

const (
	cardQuotePrefix    = "WNQ-"
	cardQuoteBytes     = 16
	cardQuoteSeparator = '\u2063'
	cardQuoteDelimiter = "\u2063\u2063"
	cardQuoteDigits    = "\u200c\u2060"
	legacyQuoteDigits  = "\u200b\u200c\u200d\u2060"
)

// CardQuoteToken authenticates the card's turn without exposing its internal
// identifier or including any user or message content in the reference.
func CardQuoteToken(key []byte, turnID string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("weknora/dingtalk/card-quote/v1\x00"))
	mac.Write([]byte(turnID))
	return cardQuotePrefix + hex.EncodeToString(mac.Sum(nil)[:cardQuoteBytes])
}

// HasCardQuoteMarker reserves both marker forms for the trusted card sender.
// Even an incomplete invisible marker in answer text would be ambiguous.
func HasCardQuoteMarker(text string) bool {
	return strings.Contains(text, CardQuoteMarker) || strings.ContainsRune(text, cardQuoteSeparator)
}

// EncodeCardQuoteToken encodes the reference as format characters appended to
// the card's existing text. Two symbols preserved by DingTalk's rendered
// text encode one bit each. The marker adds no visible glyph or line.
func EncodeCardQuoteToken(token string) string {
	digest, ok := cardQuoteDigest(token)
	if !ok {
		return ""
	}
	digits := []rune(cardQuoteDigits)
	var result strings.Builder
	result.WriteString(cardQuoteDelimiter)
	for _, b := range digest {
		for shift := 7; shift >= 0; shift-- {
			result.WriteRune(digits[(b>>shift)&1])
		}
	}
	result.WriteString(cardQuoteDelimiter)
	return result.String()
}

// DecodeCardQuoteTokens extracts invisible and legacy visible references from
// one verified card text tree. A malformed marker invalidates that candidate
// entirely. The caller must reject distinct tokens across text runs or copies.
func DecodeCardQuoteTokens(text string) ([]string, bool) {
	var tokens []string
	for {
		visible := strings.Index(text, CardQuoteMarker)
		invisible := strings.IndexRune(text, cardQuoteSeparator)
		switch {
		case visible < 0 && invisible < 0:
			return tokens, true
		case invisible < 0 || visible >= 0 && visible < invisible:
			text = text[visible+len(CardQuoteMarker):]
			const size = len(cardQuotePrefix) + cardQuoteBytes*2
			if len(text) < size {
				return nil, false
			}
			token := text[:size]
			if _, ok := cardQuoteDigest(token); !ok {
				return nil, false
			}
			text = text[size:]
			if len(text) > 0 && strings.ContainsRune("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_-", rune(text[0])) {
				return nil, false
			}
			tokens = append(tokens, token)
		default:
			text = text[invisible:]
			if !strings.HasPrefix(text, cardQuoteDelimiter) {
				return nil, false
			}
			text = text[len(cardQuoteDelimiter):]
			end := strings.IndexRune(text, cardQuoteSeparator)
			if end < 0 || !strings.HasPrefix(text[end:], cardQuoteDelimiter) {
				return nil, false
			}
			token, ok := decodeCardQuoteDigest(text[:end])
			if !ok {
				return nil, false
			}
			tokens = append(tokens, token)
			text = text[end+len(cardQuoteDelimiter):]
		}
	}
}

func cardQuoteDigest(token string) ([]byte, bool) {
	if len(token) != len(cardQuotePrefix)+cardQuoteBytes*2 || !strings.HasPrefix(token, cardQuotePrefix) {
		return nil, false
	}
	encoded := token[len(cardQuotePrefix):]
	if encoded != strings.ToLower(encoded) {
		return nil, false
	}
	digest, err := hex.DecodeString(encoded)
	return digest, err == nil
}

func decodeCardQuoteDigest(text string) (string, bool) {
	const symbolBytes = len("\u200c")
	var digits string
	var bits int
	switch len(text) {
	case cardQuoteBytes * 8 * symbolBytes:
		digits, bits = cardQuoteDigits, 1
	case cardQuoteBytes * 4 * symbolBytes:
		// Only a fully intact old marker can be interpreted. DingTalk may
		// have removed its zero-width spaces, which cannot be reconstructed.
		digits, bits = legacyQuoteDigits, 2
	default:
		return "", false
	}
	symbolsPerByte := 8 / bits
	digest := make([]byte, cardQuoteBytes)
	index := 0
	for _, symbol := range text {
		value := strings.IndexRune(digits, symbol)
		if value < 0 || index >= len(digest)*symbolsPerByte {
			return "", false
		}
		position := index / symbolsPerByte
		digest[position] = digest[position]<<bits | byte(value/symbolBytes)
		index++
	}
	if index != len(digest)*symbolsPerByte {
		return "", false
	}
	return cardQuotePrefix + hex.EncodeToString(digest), true
}
