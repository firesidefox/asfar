package ingress

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// CardQuoteMarker prefixes the trusted reference added to a finalized card.
const CardQuoteMarker = "回复关联码："

// CardQuoteToken authenticates the card's turn without exposing its internal
// identifier or including any user or message content in the reference.
func CardQuoteToken(key []byte, turnID string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("weknora/dingtalk/card-quote/v1\x00"))
	mac.Write([]byte(turnID))
	return "WNQ-" + hex.EncodeToString(mac.Sum(nil)[:16])
}
