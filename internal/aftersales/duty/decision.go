package duty

import (
	"bytes"
	"encoding/json"
	"strings"
)

type Detail struct {
	Summary          string   `json:"summary"`
	Checked          []string `json:"checked,omitempty"`
	Pending          []string `json:"pending"`
	VerificationRefs []string `json:"verification_refs"`
}

type Decision struct {
	EventID       string            `json:"event_id"`
	ProductID     string            `json:"product_id"`
	ConfirmRefs   []string          `json:"confirm_refs"`
	CancelRefs    []string          `json:"cancel_refs"`
	Details       map[string]Detail `json:"details"`
	CancelReasons map[string]string `json:"cancel_reasons"`
}

type Event struct {
	Decision
	Date   string `json:"date"`
	Status string `json:"status"`
}

func plan(matters []Registration, raw []json.RawMessage) ([]Event, map[string]string, error) {
	expected := map[string]Registration{}
	products := map[string]bool{}
	for _, m := range matters {
		if m.Mode == "registered" {
			expected[m.MatterRef] = m
			products[m.ProductID] = true
		}
	}
	if len(products) != len(raw) {
		return nil, nil, ErrDecision
	}
	states := map[string]string{}
	events := make([]Event, 0, len(raw))
	for _, payload := range raw {
		var d Decision
		dec := json.NewDecoder(bytes.NewReader(payload))
		dec.DisallowUnknownFields()
		if !json.Valid(payload) || dec.Decode(&d) != nil || !uniqueKeys(json.NewDecoder(bytes.NewReader(payload))) ||
			!products[d.ProductID] || !d.complete() {
			return nil, nil, ErrDecision
		}
		delete(products, d.ProductID)
		e := Event{Decision: d, Status: "cancelled"}
		for _, ref := range append(d.ConfirmRefs, d.CancelRefs...) {
			m, ok := expected[ref]
			if !ok || m.EventID != d.EventID || m.ProductID != d.ProductID {
				return nil, nil, ErrDecision
			}
			e.Date = m.Date
			states[ref] = "cancelled"
			if _, confirmed := d.Details[ref]; confirmed {
				e.Status, states[ref] = "pending", "pending"
			}
			delete(expected, ref)
		}
		events = append(events, e)
	}
	if len(expected) > 0 {
		return nil, nil, ErrDecision
	}
	return events, states, nil
}

// encoding/json silently merges duplicate object members. A decision must
// never conceal a second list or replace a matter's details this way.
func uniqueKeys(dec *json.Decoder) bool {
	token, err := dec.Token()
	if err != nil {
		return false
	}
	delim, nested := token.(json.Delim)
	if !nested {
		return true
	}
	seen := map[string]bool{}
	for dec.More() {
		if delim == '{' {
			raw, err := dec.Token()
			key, ok := raw.(string)
			key = strings.ToLower(key)
			if err != nil || !ok || seen[key] {
				return false
			}
			seen[key] = true
		}
		if !uniqueKeys(dec) {
			return false
		}
	}
	_, err = dec.Token()
	return err == nil
}

func (d Decision) complete() bool {
	if d.ConfirmRefs == nil || d.CancelRefs == nil || d.Details == nil || d.CancelReasons == nil ||
		len(d.ConfirmRefs) != len(d.Details) || len(d.CancelRefs) != len(d.CancelReasons) || len(d.ConfirmRefs)+len(d.CancelRefs) == 0 {
		return false
	}
	for _, ref := range d.ConfirmRefs {
		item := d.Details[ref]
		if strings.TrimSpace(item.Summary) == "" || len(item.Pending) == 0 {
			return false
		}
		for _, v := range item.Pending {
			if strings.TrimSpace(v) == "" {
				return false
			}
		}
	}
	for _, ref := range d.CancelRefs {
		if strings.TrimSpace(d.CancelReasons[ref]) == "" {
			return false
		}
	}
	return true
}
