// Package ingress describes a validated group callback before any media download.
package ingress

// Image keeps its one-based position even if a download code is missing.
type Image struct {
	Number int    `json:"number"`
	Code   string `json:"-"`
}

// Message is for the trusted inbox, never a model prompt. The inbox must replace
// transient download codes and the reply webhook with protected references
// before persisting. UserID is a digest of the verified organization and staff ID.
type Message struct {
	ID            string  `json:"id"`
	ChatID        string  `json:"chat_id"`
	UserID        string  `json:"user_id"`
	SenderName    string  `json:"sender_name,omitempty"`
	GroupName     string  `json:"group_name,omitempty"`
	CreatedAt     int64   `json:"created_at"`
	Text          string  `json:"text"`
	Command       string  `json:"command,omitempty"`
	Images        []Image `json:"images,omitempty"`
	Quoted        bool    `json:"quoted,omitempty"`
	ReplyToBot    bool    `json:"reply_to_bot,omitempty"`
	QuotedID      string  `json:"quoted_id,omitempty"`
	QuotedText    string  `json:"quoted_text,omitempty"`
	QuotedImages  []Image `json:"quoted_images,omitempty"`
	Mentioned     bool    `json:"mentioned,omitempty"`
	RobotCode     string  `json:"robot_code,omitempty"`
	Webhook       string  `json:"-"`
	WebhookExpiry int64   `json:"-"`
}
