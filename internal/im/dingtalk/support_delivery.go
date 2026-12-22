package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/im"
)

// SupportDelivery represents one complete message for the original group.
// The caller supplies the trusted reply target, the full verified roster (nil
// for ordinary messages) and tested limits for the configured channel.
type SupportDelivery struct {
	Webhook             string `json:"-"`
	WebhookExpiry       int64  // milliseconds since the Unix epoch
	Text                string
	Title               string
	AtUserIDs           []string
	ReplyToUserID       string // Original asker when an R&D notice follows the reply.
	CollaborationTarget string
	CollaborationUsers  []string
	MentionAfterText    bool     // R&D notification mentions follow the business reply.
	MediaIDs            []string `json:"-"` // ordered results from UploadSupportImages
	MaxBytes            int      // encoded JSON, including title, mentions and footer
	MaxMentions         int
}

// SupportReceipt reports channel acceptance only. Unknown outcomes need
// reconciliation even when the caller receives a transport error.
type SupportReceipt struct {
	Status       string
	HTTPStatus   int
	BusinessCode *int64
	MessageID    string
}

// ErrSupportWebhook means there is no usable original-group reply path.
// A caller must not split off an ordinary message to the same target.
var ErrSupportWebhook = errors.New("untrusted or expired support webhook")

// ValidateWebhook checks the original reply path before starting an upload.
// SendSupportReply repeats this check after any upload and approval work.
func (d SupportDelivery) ValidateWebhook() error {
	u, err := url.Parse(d.Webhook)
	if err != nil || u.RawQuery == "" || u.RawPath != "" || u.Fragment != "" ||
		validateSessionWebhook(d.Webhook) != nil || d.WebhookExpiry <= time.Now().UnixMilli() {
		return ErrSupportWebhook
	}
	return nil
}

func supportHTTPClient() *http.Client {
	return &http.Client{
		Transport:     httpClient.Transport,
		Timeout:       httpClient.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// ValidatePayload checks the final encoded bytes and the entire roster without
// resolving a URL or sending anything. SendSupportReply repeats it at handoff.
func (d SupportDelivery) ValidatePayload() error {
	_, err := d.payload()
	return err
}

func validSupportRecipient(id string) bool {
	return id != "" && !strings.EqualFold(id, "all") && utf8.ValidString(id) && !strings.Contains(id, "@") &&
		strings.IndexFunc(id, unicode.IsSpace) < 0 && strings.IndexFunc(id, unicode.IsControl) < 0
}

func (d SupportDelivery) payload() ([]byte, error) {
	if strings.TrimSpace(d.Text) == "" || !utf8.ValidString(d.Text) || d.MaxBytes <= 0 || d.MaxMentions < 0 {
		return nil, errors.New("invalid support message or channel limits")
	}
	if d.CollaborationTarget != "" && (len(d.CollaborationUsers) < 2 || d.CollaborationUsers[0] != d.CollaborationTarget ||
		d.ReplyToUserID != "" && !slices.Contains(d.CollaborationUsers, d.ReplyToUserID)) {
		return nil, errors.New("invalid collaboration recipients")
	}
	seen := make(map[string]bool)
	var ids, mentions []string
	prefix := d.CollaborationUsers
	if d.ReplyToUserID != "" && len(prefix) == 0 {
		prefix = []string{d.ReplyToUserID}
	}
	recipients := append(append([]string{}, prefix...), d.AtUserIDs...)
	prefixCount := 0
	for _, id := range recipients {
		if !validSupportRecipient(id) {
			return nil, errors.New("invalid support recipient")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
			mention := "@" + id
			if id == d.CollaborationTarget {
				mention += "（会话方）"
			}
			mentions = append(mentions, mention)
			if slices.Contains(prefix, id) {
				prefixCount++
			}
		}
	}
	if len(ids) > d.MaxMentions {
		return nil, errors.New("support recipient limit exceeded")
	}
	text := d.Text
	if len(d.MediaIDs) > maxSupportImages {
		return nil, ErrSupportImageUpload
	}
	for i, id := range d.MediaIDs {
		if !validSupportMediaID(id) {
			return nil, ErrSupportImageUpload
		}
		text += "\n\n![配图" + strconv.Itoa(i+1) + "](" + id + ")"
	}
	body := map[string]any{"msgtype": "markdown"}
	if len(ids) != 0 {
		if d.MentionAfterText {
			if prefixCount > 0 {
				text = strings.Join(mentions[:prefixCount], " ") + "\n\n" + text
				mentions = mentions[prefixCount:]
			}
			if len(mentions) != 0 {
				text += "\n\n" + strings.Join(mentions, " ")
			}
		} else {
			text = strings.Join(mentions, " ") + "\n\n" + text
		}
		body["at"] = map[string]any{"atUserIds": ids, "isAtAll": false}
	}
	title := d.Title
	if strings.TrimSpace(title) == "" {
		title = "售后支持"
	}
	body["markdown"] = map[string]string{"title": title, "text": text}
	encoded, err := json.Marshal(body)
	if err != nil || len(encoded) > d.MaxBytes {
		return nil, errors.New("invalid or oversized support payload")
	}
	return encoded, nil
}

// SendSupportReply makes at most one Session Webhook request. No fallback to
// OpenAPI, redirect, splitting or automatic resend is safe after handoff.
func SendSupportReply(ctx context.Context, d SupportDelivery) (SupportReceipt, error) {
	receipt := SupportReceipt{Status: "failed"}
	body, err := d.payload()
	if err != nil {
		return receipt, err
	}
	if err := d.ValidateWebhook(); err != nil {
		return receipt, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.Webhook, bytes.NewReader(body))
	if err != nil {
		return receipt, ErrSupportWebhook
	}
	req.Header.Set("Content-Type", "application/json")
	if ctx.Err() != nil {
		return receipt, ctx.Err()
	}

	// Transport errors may contain the webhook. Never return them or the raw
	// channel response to the caller.
	receipt.Status = "unknown"
	resp, err := supportHTTPClient().Do(req)
	if err != nil {
		return receipt, errors.New("support delivery outcome unknown")
	}
	defer resp.Body.Close()
	receipt.HTTPStatus = resp.StatusCode
	raw, err := im.ReadIMResponse(resp.Body)
	var result struct {
		Code      *int64 `json:"errcode"`
		MessageID string `json:"msgId"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Code == nil {
		return receipt, errors.New("missing or malformed support receipt")
	}
	receipt.BusinessCode = result.Code
	if *result.Code != 0 {
		receipt.Status = "failed"
		return receipt, errors.New("support delivery rejected")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return receipt, errors.New("inconsistent support receipt")
	}
	receipt.Status = "sent"
	receipt.MessageID = result.MessageID
	return receipt, nil
}
