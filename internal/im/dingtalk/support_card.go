package dingtalk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/im"
	"github.com/google/uuid"
)

// The two published AI card templates have different data contracts. The
// structured template provides native media blocks for approved attachments.
const (
	SupportCardMarkdown   = "02fcf2f4-5e02-4a85-b672-46d1f715543e.schema"
	SupportCardStructured = "675cde2f-f526-40cb-b828-f5b2b57b8b77.schema"
)

func ValidSupportCardTemplate(template string) bool {
	return template == SupportCardMarkdown || template == SupportCardStructured
}

type SupportCardReceipt struct {
	CarrierID string
}

// SupportCardQuestion carries the persisted source message of this card's turn
// and its bounded, privacy-filtered display text.
type SupportCardQuestion struct {
	ChatID, MessageID, Preview string
	AskerID, AskerName         string
}

func (q SupportCardQuestion) safePreview() string {
	return safeCardLabel(q.Preview, 200)
}

func safeCardLabel(value string, limit int) string {
	if !utf8.ValidString(value) || ingress.HasCardQuoteMarker(value) {
		return ""
	}
	preview := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, value)
	preview = strings.ReplaceAll(strings.Join(strings.Fields(preview), " "), "@", "＠")
	if ingress.HasCardQuoteMarker(preview) {
		return ""
	}
	if runes := []rune(preview); len(runes) > limit {
		preview = string(runes[:limit-1]) + "…"
	}
	return preview
}

func openSupportMessageID(id, prefix string) bool {
	payload, ok := strings.CutPrefix(id, prefix)
	if !ok || payload == "" || len(id) > 512 {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	return err == nil && len(decoded) != 0 && base64.StdEncoding.EncodeToString(decoded) == payload
}

var supportQuestionLabel = strings.NewReplacer(
	"\\", "\\\\", "[", "\\[", "]", "\\]", "!", "\\!", "`", "\\`", "*", "\\*", "_", "\\_", "~", "\\~",
	"&", "&amp;", "<", "&lt;", ">", "&gt;",
)

// The V2 Markdown renderer displays this native mention tag while the
// initial card delivery establishes the corresponding real @ recipient.
func (q SupportCardQuestion) mentionMarkdown() string {
	if !validSupportRecipient(q.AskerID) || ingress.HasCardQuoteMarker(q.AskerID) {
		return ""
	}
	name := safeCardLabel(q.AskerName, 80)
	if name == "" {
		name = "提问人"
	}
	label := strings.ReplaceAll(supportQuestionLabel.Replace(name), `"`, "&quot;")
	return `<a atId="` + html.EscapeString(q.AskerID) + `">` + label + `</a>`
}

// The installed desktop client resolves these open IDs to the original IM
// message. Construct the target exclusively from the two persisted IDs.
func (q SupportCardQuestion) markdown() string {
	preview := q.safePreview()
	if preview == "" || !openSupportMessageID(q.ChatID, "cid") || !openSupportMessageID(q.MessageID, "msg") {
		return ""
	}
	target := url.URL{Scheme: "dingtalk", Host: "dingtalkclient", Path: "/page/conversation", RawQuery: url.Values{
		"openConversationId": {q.ChatID}, "openMsgId": {q.MessageID},
	}.Encode()}
	return "[原问题：" + supportQuestionLabel.Replace(preview) + "](" + target.String() + ")"
}

// SupportCardRecipients uses exactly the same trusted and deduplicated
// recipients as the Session Webhook path.
func (d SupportDelivery) SupportCardRecipients() ([]string, error) {
	raw, err := d.payload()
	if err != nil {
		return nil, err
	}
	var body struct {
		At struct {
			IDs []string `json:"atUserIds"`
		} `json:"at"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	return body.At.IDs, nil
}

type supportCardResult struct {
	Success *bool           `json:"success"`
	Result  json.RawMessage `json:"result"`
}

// Never include credentials or untrusted API response bodies in diagnostics.
func (a *Adapter) supportCardAPI(ctx context.Context, method, path string, body any) (supportCardResult, error) {
	var result supportCardResult
	client := supportHTTPClient()
	token, err := a.getAccessTokenWithClient(ctx, client)
	if err != nil {
		return result, errors.New("card token unavailable")
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, method, apiBaseURL+path, bytes.NewReader(payload))
	if err != nil {
		return result, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := client.Do(req)
	if err != nil {
		return result, errors.New("card request outcome unknown")
	}
	defer resp.Body.Close()
	raw, err := im.ReadIMResponse(resp.Body)
	if err != nil || json.Unmarshal(raw, &result) != nil {
		return result, errors.New("card response unavailable")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || result.Success == nil || !*result.Success {
		return result, fmt.Errorf("card request unconfirmed (HTTP %d)", resp.StatusCode)
	}
	return result, nil
}

// CreateSupportCard creates and delivers exactly one progress card with a
// caller-owned stable tracking ID. A failed or ambiguous delivery never
// authorizes a second card delivery for this turn.
func (a *Adapter) CreateSupportCard(ctx context.Context, template, trackID, chatID string, mentions map[string]string, question SupportCardQuestion) (SupportCardReceipt, error) {
	if !ValidSupportCardTemplate(template) || trackID == "" || chatID == "" || (question.ChatID != "" && question.ChatID != chatID) {
		return SupportCardReceipt{}, errors.New("invalid card target")
	}
	if question.AskerID != "" {
		if _, mentioned := mentions[question.AskerID]; !mentioned || question.mentionMarkdown() == "" {
			return SupportCardReceipt{}, errors.New("invalid card requester mention")
		}
	}
	params := cardParams(template, "", "正在思考…", "1", nil, "", question)
	if template == SupportCardStructured && question.markdown() == "" {
		// Legacy or missing source IDs still permit the template's plain-text
		// header. Subsequent keyed updates leave this fallback intact.
		if preview := question.safePreview(); preview != "" {
			params["quoteContent"] = preview
		}
	}
	_, err := a.supportCardAPI(ctx, http.MethodPost, "/v1.0/card/instances", map[string]any{
		"cardTemplateId": template, "outTrackId": trackID, "callbackType": "STREAM",
		"cardData":              map[string]any{"cardParamMap": params},
		"imGroupOpenSpaceModel": map[string]any{"supportForward": false},
	})
	if err != nil {
		return SupportCardReceipt{}, err
	}
	deliver := map[string]any{"robotCode": a.clientID}
	if len(mentions) > 0 {
		deliver["atUserIds"] = mentions
	}
	space := "dtv1.card//IM_GROUP." + chatID
	raw, err := a.supportCardAPI(ctx, http.MethodPost, "/v1.0/card/instances/deliver", map[string]any{
		"outTrackId": trackID, "openSpaceId": space, "userIdType": 1, "imGroupOpenDeliverModel": deliver,
	})
	if err != nil {
		return SupportCardReceipt{}, err
	}
	var results []struct {
		Success   bool   `json:"success"`
		CarrierID string `json:"carrierId"`
	}
	if json.Unmarshal(raw.Result, &results) != nil || len(results) != 1 || !results[0].Success || results[0].CarrierID == "" {
		return SupportCardReceipt{}, errors.New("card delivery unconfirmed")
	}
	return SupportCardReceipt{CarrierID: results[0].CarrierID}, nil
}

type supportCardBlock struct {
	Type     int    `json:"type"`
	Markdown string `json:"markdown,omitempty"`
	MediaID  string `json:"mediaId,omitempty"`
	Text     string `json:"text,omitempty"`
}

// DingTalk's native quote contains the rendered card text. Keep the opaque
// reference within that text, while leaving the card's copy field clean.
func supportCardMarkdown(text, quoteToken string) string {
	if quoteToken == "" {
		return text
	}
	separator := " "
	lastLine := strings.TrimSpace(text[strings.LastIndex(text, "\n")+1:])
	// A suffix on a closing fence, heading, thematic break or table row
	// could change Markdown syntax. Preserve the original line.
	if strings.HasPrefix(lastLine, "```") || strings.HasPrefix(lastLine, "~~~") ||
		strings.HasPrefix(lastLine, "---") || strings.HasPrefix(lastLine, "***") || strings.HasPrefix(lastLine, "___") ||
		strings.HasPrefix(lastLine, "#") || strings.HasSuffix(lastLine, "|") {
		separator = "\n\n"
	} else if strings.HasSuffix(text, "\n") || strings.HasSuffix(text, " ") {
		separator = ""
	}
	return text + separator + ingress.EncodeCardQuoteToken(quoteToken)
}

func cardParams(template, text, progress, status string, media []string, quoteToken string, question SupportCardQuestion) map[string]string {
	running := status == "1" || status == "2"
	if running && progress != "" {
		progress = "✨ " + progress
	}
	if template == SupportCardStructured {
		blocks := []supportCardBlock{}
		if mention := question.mentionMarkdown(); mention != "" {
			blocks = append(blocks, supportCardBlock{Type: 0, Markdown: mention})
		}
		questionLink := question.markdown()
		if questionLink != "" {
			blocks = append(blocks, supportCardBlock{Type: 0, Markdown: questionLink})
		}
		if text != "" {
			markdown := text
			if status == "3" {
				markdown = supportCardMarkdown(text, quoteToken)
			}
			blocks = append(blocks, supportCardBlock{Type: 0, Markdown: markdown})
		} else if running && progress != "" {
			blocks = append(blocks, supportCardBlock{Type: 2, Markdown: progress})
		}
		for i, id := range media {
			blocks = append(blocks, supportCardBlock{Type: 3, MediaID: id, Text: fmt.Sprintf("配图%d", i+1)})
		}
		encoded, _ := json.Marshal(blocks)
		copyText := ""
		if status == "3" {
			copyText = text
		}
		// Progress-only cards display one Markdown row. The native pending
		// view ignores business content until the card enters INPUTING.
		statusLine := progress
		if text == "" && running {
			statusLine = ""
		}
		params := map[string]string{"blockList": string(encoded), "content": text, "copy_content": copyText,
			"statusLine": statusLine, "flowStatus": status, "hasAction": "false"}
		if questionLink != "" {
			params["quoteContent"] = "" // The first block is the only visible question.
		}
		return params
	}
	if text == "" {
		text = progress
	}
	if mention := question.mentionMarkdown(); mention != "" {
		text = mention + "\n\n" + text
	}
	if status == "3" && quoteToken != "" {
		text = supportCardMarkdown(text, quoteToken)
	}
	return map[string]string{"msgContent": text, "staticMsgContent": "", "flowStatus": status,
		"config": `{"autoLayout":true}`, "sys_full_json_obj": `{"order":["msgContent"]}`}
}

func (a *Adapter) updateSupportCard(ctx context.Context, template, trackID, text, progress, status string, media []string, quoteToken string, question SupportCardQuestion) error {
	_, err := a.supportCardAPI(ctx, http.MethodPut, "/v1.0/card/instances", map[string]any{
		"outTrackId": trackID, "cardData": map[string]any{"cardParamMap": cardParams(template, text, progress, status, media, quoteToken, question)},
		"cardUpdateOptions": map[string]bool{"updateCardDataByKey": true},
	})
	return err
}

func (a *Adapter) UpdateSupportCardProgress(ctx context.Context, template, trackID, progress string, question SupportCardQuestion) error {
	return a.updateSupportCard(ctx, template, trackID, "", progress, "2", nil, "", question)
}

func (a *Adapter) CloseSupportCard(ctx context.Context, template, trackID, text string, failed bool, question SupportCardQuestion) error {
	status := "3"
	if failed {
		status = "5"
	}
	return a.updateSupportCard(ctx, template, trackID, text, "", status, nil, "", question)
}

// An ambiguous handoff must not overwrite a possibly visible answer or
// trigger a second formal reply. Only stop the card's generating effect.
func (a *Adapter) MarkSupportCardUnconfirmed(ctx context.Context, template, trackID string) error {
	params := map[string]string{"flowStatus": "5"}
	if template == SupportCardStructured {
		params["statusLine"] = "回复状态待确认"
	}
	_, err := a.supportCardAPI(ctx, http.MethodPut, "/v1.0/card/instances", map[string]any{
		"outTrackId": trackID, "cardData": map[string]any{"cardParamMap": params},
		"cardUpdateOptions": map[string]bool{"updateCardDataByKey": true},
	})
	return err
}

func (a *Adapter) streamSupportCard(ctx context.Context, template, trackID, text string, finish bool) error {
	key := "msgContent"
	if template == SupportCardStructured {
		key = "content"
	}
	_, err := a.supportCardAPI(ctx, http.MethodPut, "/v1.0/card/streaming", map[string]any{
		"outTrackId": trackID, "guid": uuid.NewString(), "key": key, "content": text,
		"isFull": true, "isFinalize": finish, "isError": false,
	})
	return err
}

// CardSuitable checks the final message before any answer text is sent. New
// recipients cannot be added after delivery. Legacy templates lack native
// media blocks, so they use the verified webhook for picture replies.
func (d SupportDelivery) CardSuitable(template string, initialIDs []string) bool {
	ids, err := d.SupportCardRecipients()
	return err == nil && slices.Equal(ids, initialIDs) && ValidSupportCardTemplate(template) &&
		(len(d.MediaIDs) == 0 || template == SupportCardStructured) &&
		!ingress.HasCardQuoteMarker(d.Text)
}

func waitSupportCardFrame(ctx context.Context) error {
	timer := time.NewTimer(800 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// FinishSupportCard streams only the already verified answer, then installs
// the final markdown and media blocks on the original card instance.
func (a *Adapter) FinishSupportCard(ctx context.Context, template, trackID string, d SupportDelivery, quoteToken string, question SupportCardQuestion) error {
	if err := d.ValidatePayload(); err != nil {
		return err
	}
	if quoteToken != "" && ingress.EncodeCardQuoteToken(quoteToken) == "" {
		return errors.New("invalid support card reference")
	}
	if err := a.updateSupportCard(ctx, template, trackID, "", "正在回复…", "2", nil, "", question); err != nil {
		return err
	}
	text := []rune(strings.TrimSpace(d.Text))
	step := (len(text) + 3) / 4
	legacyMention := ""
	if template == SupportCardMarkdown {
		if mention := question.mentionMarkdown(); mention != "" {
			legacyMention = mention + "\n\n"
		}
	}
	for end := step; end < len(text); end += step {
		if err := waitSupportCardFrame(ctx); err != nil {
			return err
		}
		if err := a.streamSupportCard(ctx, template, trackID, legacyMention+string(text[:end]), false); err != nil {
			return err
		}
		if template == SupportCardStructured {
			// The structured renderer consumes blockList as well as the
			// streaming preview. Mirror the verified prefix in the answer block.
			if err := a.updateSupportCard(ctx, template, trackID, string(text[:end]), "正在回复…", "2", nil, "", question); err != nil {
				return err
			}
		}
	}
	if err := waitSupportCardFrame(ctx); err != nil {
		return err
	}
	finalStream := d.Text
	if template == SupportCardStructured {
		finalStream = ""
	} else {
		finalStream = legacyMention + supportCardMarkdown(finalStream, quoteToken)
	}
	if err := a.streamSupportCard(ctx, template, trackID, finalStream, true); err != nil {
		return err
	}
	if err := waitSupportCardFrame(ctx); err != nil {
		return err
	}
	return a.updateSupportCard(ctx, template, trackID, d.Text, "", "3", d.MediaIDs, quoteToken, question)
}
