package duty

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

var (
	ErrRoster     = errors.New("duty: no mentionable on-call engineer for this product and date")
	ErrNotPending = errors.New("duty: event is not pending")
)

type Shift struct {
	ProductID string `json:"product_id"`
	Date      string `json:"date"`
	StaffID   string `json:"staff_id"`
	CorpID    string `json:"corp_id"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
}

// Roster is a snapshot from the caller's trusted enterprise directory.
type Roster []Shift

type Notification struct {
	EventID   string   `json:"event_id"`
	ProductID string   `json:"product_id"`
	Date      string   `json:"date"`
	CorpID    string   `json:"corp_id"`
	Text      string   `json:"text"`
	UserIDs   []string `json:"atUserIds"`
}

// Notification prepares exactly one unsplit message, including only confirmed
// matters. The sender must still check evidence, org, membership and channel
// limits, and send UserIDs in the channel's real mentions field.
func (e Event) Notification(roster Roster) (Notification, error) {
	if e.Status != "pending" || len(e.ConfirmRefs) == 0 || !e.complete() {
		return Notification{}, ErrNotPending
	}
	n := Notification{EventID: e.EventID, ProductID: e.ProductID, Date: e.Date}
	seen := map[string]bool{}
	var body strings.Builder
	for _, shift := range roster {
		if shift.ProductID != e.ProductID || shift.Date != e.Date {
			continue
		}
		if !shift.Enabled || !staffID(shift.StaffID) || !staffID(shift.CorpID) || n.CorpID != "" && n.CorpID != shift.CorpID {
			return Notification{}, ErrRoster
		}
		if seen[shift.StaffID] {
			continue
		}
		n.CorpID = shift.CorpID
		seen[shift.StaffID] = true
		n.UserIDs = append(n.UserIDs, shift.StaffID)
	}
	if len(n.UserIDs) == 0 {
		return Notification{}, ErrRoster
	}
	fmt.Fprintf(&body, "%s 需要研发协助\n", plain(e.ProductID))
	for _, ref := range e.ConfirmRefs {
		item := e.Details[ref]
		fmt.Fprintf(&body, "现象　%s\n", plain(item.Summary))
		if len(item.Checked) > 0 {
			fmt.Fprintf(&body, "已查　%s\n", plain(strings.Join(item.Checked, "；")))
		}
		fmt.Fprintf(&body, "请协助　%s\n", plain(strings.Join(item.Pending, "；")))
	}
	fmt.Fprintf(&body, "关联记录　%s", e.EventID)
	n.Text = body.String()
	return n, nil
}

func staffID(value string) bool {
	return value != "" && !strings.EqualFold(value, "all") && strings.IndexFunc(value, func(r rune) bool {
		return r == '@' || unicode.IsControl(r) || unicode.IsSpace(r)
	}) < 0
}

// Never interpret text supplied by the model as mentions.
func plain(value string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(value), " "), "@", "＠")
}
