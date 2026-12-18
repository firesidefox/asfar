package dingtalk

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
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
// supply the reply on either field, or only an original message ID.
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
	IsReplyMsg    bool   `json:"isReplyMsg"`
	OriginalMsgID string `json:"originalMsgId"`
	RepliedMsg    *struct {
		ID       string      `json:"msgId"`
		Type     string      `json:"msgType"`
		SenderID string      `json:"senderId"`
		StaffID  string      `json:"senderStaffId"`
		Content  supportBody `json:"content"`
	} `json:"repliedMsg"`
}

type supportBody struct {
	fileMessageContent
	Text     string       `json:"text"`
	RichText supportParts `json:"richText"`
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
func (body supportBody) parts(kind string) (string, []ingress.Image) {
	var images []ingress.Image
	add := func(full, preview string) {
		code := cmp.Or(strings.TrimSpace(full), strings.TrimSpace(preview))
		images = append(images, ingress.Image{Number: len(images) + 1, Code: code})
	}
	if kind == "picture" {
		add(body.DownloadCode, body.PictureDownloadCode)
	}
	var texts []string
	for _, p := range body.RichText {
		switch strings.ToLower(cmp.Or(p.MsgType, p.Type)) {
		case "picture", "image":
			add(p.DownloadCode, p.PictureDownloadCode)
		case "", "text":
			if s := strings.TrimSpace(cmp.Or(p.Text, p.Content)); s != "" {
				texts = append(texts, s)
			}
		}
	}
	return cmp.Or(strings.Join(texts, "\n"), strings.TrimSpace(body.Text)), images
}

func (in *supportCallback) readReply(m *ingress.Message) {
	for _, source := range []supportReply{in.supportReply, in.Text.supportReply, in.Content.supportReply} {
		reply := source.RepliedMsg
		m.Quoted = m.Quoted || source.IsReplyMsg || source.OriginalMsgID != "" || reply != nil
		m.QuotedID = cmp.Or(m.QuotedID, source.OriginalMsgID)
		if reply != nil {
			m.QuotedID = cmp.Or(m.QuotedID, reply.ID)
			m.ReplyToBot = in.ChatbotUserId != "" && (reply.SenderID == in.ChatbotUserId || reply.StaffID == in.ChatbotUserId)
			m.QuotedText, m.QuotedImages = reply.Content.parts(reply.Type)
		}
	}
}

func (in *supportCallback) readMention(m *ingress.Message) {
	bot := in.ChatbotUserId
	onlyBot := len(in.AtUsers) == 0 && in.IsInAtList
	for _, user := range in.AtUsers {
		if bot != "" && (user.StaffID == bot || user.DingtalkID == bot || user.UserID == bot) {
			m.Mentioned = true
			onlyBot = len(in.AtUsers) == 1
		}
	}
	if !onlyBot || in.Msgtype != "text" {
		return
	}
	// A plain @name is not a mention. Strip at most one leading token,
	// after verifying the channel's mention metadata.
	if strings.HasPrefix(m.Text, "@") {
		if i := strings.IndexFunc(m.Text, unicode.IsSpace); i > 1 {
			m.Text = strings.TrimSpace(m.Text[i:])
		}
	}
	if m.Quoted || len(in.Content.RichText) != 0 || in.Content.DownloadCode != "" ||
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
	identity, _ := json.Marshal([2]string{corpID, in.SenderStaffId})
	digest := sha256.Sum256(identity)
	m := ingress.Message{
		ID: in.MsgId, ChatID: in.ConversationId, UserID: hex.EncodeToString(digest[:]),
		CreatedAt: in.CreateAt, RobotCode: in.RobotCode, Mentioned: in.IsInAtList,
		Webhook: in.SessionWebhook, WebhookExpiry: in.SessionWebhookExpiredTime,
	}
	// The top-level payload is authoritative when DingTalk sends both forms.
	if len(in.RichText) != 0 {
		in.Content.RichText = in.RichText
	}
	m.Text, m.Images = in.Content.parts(in.Msgtype)
	m.Text = cmp.Or(m.Text, strings.TrimSpace(in.Text.Content))
	in.readReply(&m)
	in.readMention(&m)
	return m, nil
}
