// Package duty prepares after-sales escalation events. It has no access to
// DingTalk credentials, transport or the model. One Session belongs to one
// execution attempt, not to an entire chat.
package duty

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

var (
	ErrRequest   = errors.New("duty: invalid escalation request")
	ErrAmbiguous = errors.New("duty: clarify the affected equipment or matter")
	ErrDecision  = errors.New("duty: incomplete or invalid decision")
	ErrClosed    = errors.New("duty: execution is closed")
)

// Request is the model-visible escalate input. The caller authorizes the
// product and object against the active case before invoking Register.
type Request struct {
	ProductID string   `json:"product_id"`
	Reason    string   `json:"reason"`
	Summary   string   `json:"summary"`
	Checked   []string `json:"checked,omitempty"`
	Pending   []string `json:"pending,omitempty"`
	ObjectRef string   `json:"object_ref,omitempty"`
	MatterRef string   `json:"matter_ref,omitempty"`
}

type Registration struct {
	CaseID    string `json:"case_id"`
	ProductID string `json:"product_id"`
	ObjectRef string `json:"object_ref,omitempty"`
	MatterRef string `json:"matter_ref"`
	EventID   string `json:"event_id"`
	Date      string `json:"date"`
	Mode      string `json:"mode"` // existing or registered in this attempt
	Status    string `json:"status"`
}

type Session struct {
	mu      sync.Mutex
	caseID  string
	matters []Registration
	closed  bool
	result  []byte
}

func NewSession(caseID string, known []Registration) (*Session, error) {
	return restore(caseID, known, false)
}

// Restore is only for rows read under the platform's lock on a running
// turn. Only registrations of that exact execution may retain their mode.
func Restore(caseID string, known []Registration) (*Session, error) {
	return restore(caseID, known, true)
}

func restore(caseID string, known []Registration, current bool) (*Session, error) {
	if strings.TrimSpace(caseID) == "" {
		return nil, ErrRequest
	}
	s := &Session{caseID: caseID}
	seen := map[string]bool{}
	for _, m := range known {
		if m.CaseID != caseID || m.MatterRef == "" || m.EventID == "" || m.ProductID == "" || m.Status == "" || seen[m.MatterRef] {
			return nil, ErrRequest
		}
		seen[m.MatterRef] = true
		if !current || m.Mode != "registered" {
			m.Mode = "existing"
		}
		s.matters = append(s.matters, m)
	}
	return s, nil
}

// Lookup never registers an escalation, including when no matter matches.
func (s *Session) Lookup(productID string) []Registration {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []Registration
	for _, m := range s.matters {
		if m.ProductID == productID {
			result = append(result, m)
		}
	}
	return result
}

func (s *Session) Register(r Request, now time.Time) (Registration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Registration{}, ErrClosed
	}
	if strings.TrimSpace(r.ProductID) == "" || r.ProductID != strings.TrimSpace(r.ProductID) {
		return Registration{}, ErrRequest
	}
	// A summary rewrite is not a new matter. Distinct equipment can establish
	// separate matters. With multiple candidates require an explicit reference.
	var match, event Registration
	for _, m := range s.matters {
		if m.ProductID != r.ProductID {
			continue
		}
		if m.Mode == "registered" {
			event = m
		}
		if r.MatterRef != "" {
			if r.MatterRef != m.MatterRef {
				continue
			}
			if r.ObjectRef != "" && r.ObjectRef != m.ObjectRef {
				return Registration{}, ErrRequest
			}
			return m, nil
		}
		if r.ObjectRef != "" && m.ObjectRef != "" && r.ObjectRef != m.ObjectRef {
			continue
		}
		if match.MatterRef != "" {
			return Registration{}, ErrAmbiguous
		}
		match = m
	}
	if r.MatterRef != "" {
		return Registration{}, ErrRequest
	}
	if match.MatterRef != "" {
		if r.ObjectRef != "" && match.ObjectRef == "" {
			return Registration{}, ErrAmbiguous
		}
		return match, nil
	}
	if strings.TrimSpace(r.Reason) == "" || strings.TrimSpace(r.Summary) == "" || now.IsZero() {
		return Registration{}, ErrRequest
	}
	if event.EventID == "" {
		event.EventID = uuid.NewString()
		event.Date = now.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format(time.DateOnly)
	}
	m := Registration{CaseID: s.caseID, ProductID: r.ProductID, ObjectRef: r.ObjectRef, MatterRef: uuid.NewString(), EventID: event.EventID, Date: event.Date, Mode: "registered", Status: "registered"}
	s.matters = append(s.matters, m)
	return m, nil
}

// Decide seals the attempt even when blocked. Repeat completions return the
// original snapshot and cannot admit late registrations. Cross-instance
// uniqueness and transaction boundaries belong to the platform outbox.
func (s *Session) Decide(raw []json.RawMessage) ([]Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		if s.result == nil {
			return nil, ErrDecision
		}
		var events []Event
		err := json.Unmarshal(s.result, &events)
		return events, err
	}
	s.closed = true
	events, states, err := plan(s.matters, raw)
	for i, m := range s.matters {
		if m.Mode != "registered" {
			continue
		}
		if err != nil {
			s.matters[i].Status = "blocked"
		} else {
			s.matters[i].Status = states[m.MatterRef]
		}
	}
	if err != nil {
		return nil, err
	}
	s.result, err = json.Marshal(events)
	return events, err
}
