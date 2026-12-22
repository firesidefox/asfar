package dingtalk

import (
	"cmp"
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"

	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
)

var (
	ErrSupportMessage  = errors.New("invalid DingTalk support message")
	ErrSupportIdentity = errors.New("unverified DingTalk enterprise member")
)

// Override the SDK's lossy text and untyped content fields. DingTalk can
// supply the reply on either field, or only an original message ID or query key.
type supportCallback struct {
	chatbot.BotCallbackDataModel
	supportReply
	AtUsers []struct {
		atUser
		UserID string `json:"userId"`
	} `json:"atUsers"`
	Text struct {
		supportReply
		Content string `json:"content"`
	} `json:"text"`
	Content struct {
		supportBody
		supportReply
	} `json:"content"`
	RichText supportParts `json:"richText"`
}

type supportReply struct {
	IsReplyMsg              bool   `json:"isReplyMsg"`
	OriginalMsgID           string `json:"originalMsgId"`
	OriginalProcessQueryKey string `json:"originalProcessQueryKey"`
	RepliedMsg              *struct {
		ID              string      `json:"msgId"`
		ProcessQueryKey string      `json:"processQueryKey"`
		Type            string      `json:"msgType"`
		SenderID        string      `json:"senderId"`
		StaffID         string      `json:"senderStaffId"`
		Content         supportBody `json:"content"`
	} `json:"repliedMsg"`
}

type supportBody struct {
	fileMessageContent
	Text        string          `json:"text"`
	RichText    supportParts    `json:"richText"`
	CardContent json.RawMessage `json:"cardContent"`
}

type supportPart struct {
	richTextElement
	MsgType string `json:"msgType"`
	Content string `json:"content"`
}

// Stream callbacks can wrap the parts in richText.content. Decode only one
// envelope, independently for the current message and any quoted message.
type supportParts []supportPart

func (parts *supportParts) UnmarshalJSON(raw []byte) error {
	if raw[0] == '{' {
		var wrapper struct {
			Type    string          `json:"type"`
			MsgType string          `json:"msgType"`
			Content json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil {
			return err
		}
		// A typed part (notably an @ mention) must retain its type.
		if wrapper.Type == "" && wrapper.MsgType == "" && len(wrapper.Content) != 0 {
			raw = wrapper.Content
		}
	}
	var part supportPart
	switch raw[0] {
	case '"':
		if err := json.Unmarshal(raw, &part.Text); err != nil {
			return err
		}
	case '{':
		if err := json.Unmarshal(raw, &part); err != nil {
			return err
		}
	default:
		return json.Unmarshal(raw, (*[]supportPart)(parts))
	}
	*parts = supportParts{part}
	return nil
}

// Count slots, not successful downloads. The caller applies the four-image
// limit after registration so even unsupported positions can be reported.
func (body supportBody) parts(kind string) (string, []ingress.Image, bool) {
	var images []ingress.Image
	unsupported := false
	add := func(full, preview string) {
		code := cmp.Or(strings.TrimSpace(full), strings.TrimSpace(preview))
		images = append(images, ingress.Image{Number: len(images) + 1, Code: code})
	}
	switch kind {
	case "picture":
		add(body.DownloadCode, body.PictureDownloadCode)
	case "file", "video", "audio":
		unsupported = true
	}
	var texts []string
	for _, p := range body.RichText {
		switch strings.ToLower(cmp.Or(p.MsgType, p.Type)) {
		case "picture", "image":
			add(p.DownloadCode, p.PictureDownloadCode)
		case "file", "video", "audio":
			unsupported = true
		case "", "text":
			if s := strings.TrimSpace(cmp.Or(p.Text, p.Content)); s != "" {
				texts = append(texts, s)
			}
		}
	}
	return cmp.Or(strings.Join(texts, "\n"), strings.TrimSpace(body.Text)), images, unsupported
}

type supportCardElement struct {
	ElementType string               `json:"elementType"`
	Value       json.RawMessage      `json:"value"`
	Children    []supportCardElement `json:"children"`
}

// The platform represents quoted cards as element trees. Only TEXT values
// are eligible for a reference, and adjacent text siblings can split a marker.
// Raw card content stays in the parser and never becomes model context.
func quotedCardToken(raw json.RawMessage) (string, bool) {
	const (
		maxCardBytes = 256 * 1024
		maxTextBytes = 64 * 1024
		maxCardNodes = 1024
		maxCardDepth = 24
		marker       = ingress.CardQuoteMarker
		tokenPrefix  = "WNQ-"
		tokenLength  = len(tokenPrefix) + 32
	)
	if len(raw) == 0 {
		return "", true
	}
	var nodes []supportCardElement
	if len(raw) > maxCardBytes || json.Unmarshal(raw, &nodes) != nil {
		return "", false
	}
	var text strings.Builder
	seen := 0
	var visit func([]supportCardElement, int) bool
	visit = func(elements []supportCardElement, depth int) bool {
		if depth > maxCardDepth {
			return false
		}
		for _, element := range elements {
			seen++
			if seen > maxCardNodes {
				return false
			}
			if element.ElementType == "TEXT" {
				var value string
				if json.Unmarshal(element.Value, &value) != nil || len(element.Children) != 0 {
					return false
				}
				text.WriteString(value)
			} else {
				// Different card blocks are separate text runs.
				text.WriteByte('\n')
				if len(element.Children) != 0 && !visit(element.Children, depth+1) {
					return false
				}
				text.WriteByte('\n')
			}
			if text.Len() > maxTextBytes {
				return false
			}
		}
		return true
	}
	if !visit(nodes, 0) {
		return "", false
	}
	var token string
	rest := text.String()
	for {
		_, suffix, found := strings.Cut(rest, marker)
		if !found {
			return token, true
		}
		if len(suffix) < tokenLength || !strings.HasPrefix(suffix, tokenPrefix) {
			return "", false
		}
		candidate := suffix[:tokenLength]
		for _, ch := range candidate[len(tokenPrefix):] {
			if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f') {
				return "", false
			}
		}
		rest = suffix[tokenLength:]
		if len(rest) > 0 && strings.ContainsRune("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_-", rune(rest[0])) ||
			token != "" && candidate != token {
			return "", false
		}
		token = candidate
	}
}

func (in *supportCallback) readReply(m *ingress.Message) {
	// A conflicting quote must stay quoted (no command or implicit follow-up).
	// Publish the identity only after checking all copies of the reply.
	var quotedID, quotedProcessKey string
	var selected supportReply
	sources := []supportReply{in.supportReply, in.Text.supportReply, in.Content.supportReply}
	for _, source := range sources {
		id, key, reply := source.OriginalMsgID, source.OriginalProcessQueryKey, source.RepliedMsg
		m.Quoted = m.Quoted || source.IsReplyMsg || id != "" || key != "" || reply != nil
		if reply != nil {
			if id != "" && reply.ID != "" && id != reply.ID ||
				key != "" && reply.ProcessQueryKey != "" && key != reply.ProcessQueryKey {
				return
			}
			id = cmp.Or(id, reply.ID)
			key = cmp.Or(key, reply.ProcessQueryKey)
			if prev := selected.RepliedMsg; prev != nil && (prev.SenderID != reply.SenderID || prev.StaffID != reply.StaffID) {
				return
			}
			selected = source
		}
		if quotedID != "" && id != "" && quotedID != id ||
			quotedProcessKey != "" && key != "" && quotedProcessKey != key {
			return
		}
		quotedID = cmp.Or(quotedID, id)
		quotedProcessKey = cmp.Or(quotedProcessKey, key)
	}
	if reply := selected.RepliedMsg; reply != nil {
		// A sender-only reply may address the bot, but must never borrow
		// another envelope's identity to match a previous delivery.
		if (quotedID != "" || quotedProcessKey != "") && selected.OriginalMsgID == "" && reply.ID == "" &&
			selected.OriginalProcessQueryKey == "" && reply.ProcessQueryKey == "" && (reply.SenderID != "" || reply.StaffID != "") {
			return
		}
		m.ReplyToBot = in.ChatbotUserId != "" && (reply.SenderID == in.ChatbotUserId || reply.StaffID == in.ChatbotUserId)
		m.QuotedText, m.QuotedImages, _ = reply.Content.parts(reply.Type)
	}
	m.QuotedID = quotedID
	m.QuotedProcessKey = quotedProcessKey
	if !m.ReplyToBot || quotedID == "" {
		return
	}
	var token string
	for _, source := range sources {
		reply := source.RepliedMsg
		if reply == nil || reply.Type != "interactiveCard" {
			continue
		}
		// A card marker must belong to the same structurally identified
		// quoted message. An envelope without a message ID cannot supply it.
		if cmp.Or(source.OriginalMsgID, reply.ID) != quotedID {
			continue
		}
		candidate, valid := quotedCardToken(reply.Content.CardContent)
		if !valid || token != "" && candidate != "" && candidate != token {
			return
		}
		token = cmp.Or(token, candidate)
	}
	m.QuotedCardToken = token
}

func (in *supportCallback) readMention(m *ingress.Message) {
	bot := in.ChatbotUserId
	onlyBot := len(in.AtUsers) == 0 && in.IsInAtList
	for _, user := range in.AtUsers {
		if bot != "" && (user.StaffID == bot || user.DingtalkID == bot || user.UserID == bot) {
			m.Mentioned = true
			onlyBot = len(in.AtUsers) == 1
			continue
		}
		if user.StaffID == in.SenderStaffId || in.SenderId != "" && (user.UserID == in.SenderId || user.DingtalkID == in.SenderId) {
			continue
		}
		m.HumanMentions = append(m.HumanMentions, ingress.Mention{StaffID: user.StaffID, UserID: user.UserID, DingTalkID: user.DingtalkID})
	}
	// The Demo treats visually addressed but unidentified users as invalid
	// collaboration targets. Keep the original text for normal questions.
	addressed := strings.TrimSpace(m.Text)
	leading := 0
	for strings.HasPrefix(addressed, "@") {
		i := strings.IndexFunc(addressed, unicode.IsSpace)
		leading++
		if i < 0 {
			addressed = ""
			break
		}
		addressed = strings.TrimSpace(addressed[i:])
	}
	m.AddressedText = addressed
	m.UnresolvedMentions = max(0, leading-1) > len(m.HumanMentions) || len(m.HumanMentions) > 0 && bot == ""
	if !onlyBot {
		return
	}
	// DingTalk may leave the visible bot name as the first rich-text
	// element. Strip one verified address before matching a short reply.
	if strings.HasPrefix(m.Text, "@") {
		if i := strings.IndexFunc(m.Text, unicode.IsSpace); i > 1 {
			m.Text = strings.TrimSpace(m.Text[i:])
		} else if (m.UnsupportedMedia || len(m.Images) > 0) && i < 0 && !strings.Contains(m.Text[1:], "@") {
			m.Text = ""
		}
	}
	// Removing the visible address must not promote rich text to a command.
	if in.Msgtype != "text" || m.Quoted || len(in.Content.RichText) != 0 || in.Content.DownloadCode != "" ||
		in.Content.PictureDownloadCode != "" || in.Content.FileName != "" || in.Content.Text != "" {
		return
	}
	switch m.Text {
	case "/new", "/clear", "/stop":
		m.Command = m.Text
	}
}

// ParseSupportMessage decodes a Stream callback before SDK conversion drops
// reply metadata. corpID must come from the channel, never the incoming body.
func ParseSupportMessage(raw []byte, corpID string) (ingress.Message, error) {
	var in supportCallback
	if err := json.Unmarshal(raw, &in); err != nil ||
		in.ConversationType != dingtalkConvTypeGroup || strings.TrimSpace(in.ConversationId) == "" ||
		strings.TrimSpace(in.MsgId) == "" {
		return ingress.Message{}, ErrSupportMessage
	}
	if strings.TrimSpace(corpID) == "" || in.SenderCorpId != corpID ||
		(in.ChatbotCorpId != "" && in.ChatbotCorpId != corpID) || strings.TrimSpace(in.SenderStaffId) == "" {
		return ingress.Message{}, ErrSupportIdentity
	}
	m := ingress.Message{
		ID: in.MsgId, ChatID: in.ConversationId, UserID: ingress.UserIdentity(corpID, in.SenderStaffId),
		ReplyStaffID: in.SenderStaffId,
		SenderName:   in.SenderNick, GroupName: in.ConversationTitle,
		CreatedAt: in.CreateAt, RobotCode: in.RobotCode, Mentioned: in.IsInAtList,
		Webhook: in.SessionWebhook, WebhookExpiry: in.SessionWebhookExpiredTime,
	}
	// The top-level payload is authoritative when DingTalk sends both forms.
	if len(in.RichText) != 0 {
		in.Content.RichText = in.RichText
	}
	m.Text, m.Images, m.UnsupportedMedia = in.Content.parts(in.Msgtype)
	m.Text = cmp.Or(m.Text, strings.TrimSpace(in.Text.Content))
	in.readReply(&m)
	in.readMention(&m)
	return m, nil
}
