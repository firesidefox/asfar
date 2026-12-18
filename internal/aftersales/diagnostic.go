package aftersales

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/google/uuid"
)

// Diagnostic records bounded stage outcomes. Never include chat text, raw
// document names, model output, remote error strings or tool arguments.
type Diagnostic struct {
	Turn       string   `json:"turn"`
	Stage      string   `json:"stage"`
	Outcome    string   `json:"outcome"`
	Sources    []string `json:"sources,omitempty"`
	Evidence   int      `json:"evidence,omitempty"`
	Leads      int      `json:"leads,omitempty"`
	Omitted    int      `json:"off_target,omitempty"`
	ImageCount int      `json:"image_count,omitempty"`
	ElapsedMS  int64    `json:"elapsed_ms"`
}

func (s *Service) observe(t turn, start time.Time, d Diagnostic) {
	if s.cfg.Observe == nil {
		return
	}
	d.Turn = fmt.Sprintf("%x", sha256.Sum256([]byte(t.ID)))[:16]
	if !start.IsZero() {
		d.ElapsedMS = time.Since(start).Milliseconds()
	}
	s.cfg.Observe(d)
}

func (s *Service) observePhase(t turn, stage string, start time.Time, err error) {
	outcome := "ok"
	if err != nil {
		outcome = "failed"
	}
	s.observe(t, start, Diagnostic{Stage: stage, Outcome: outcome})
}

func (tools *turnTools) activity(stage, status string) {
	tools.service.observe(tools.turn, time.Time{}, Diagnostic{Stage: stage, Outcome: status})
}

// Emit only a fixed reason, never the rejected input or error text. Preserve
// the original error so the worker's failure code and reply stay unchanged.
func (tools *turnTools) rejectOutput(reason string, err error) (output, error) {
	tools.activity("verification", reason)
	return output{}, err
}

var passageHandle = regexp.MustCompile(`^ev_[A-Z2-7]{16}$`)

// Classify a missing grant only after the exact lookup has failed. Neither
// a navigation handle nor a reformatted UUID can authorize an answer.
func (tools *turnTools) missingEvidenceReason(id string) string {
	for doc := range tools.documents {
		if doc.Doc == id {
			return "document_as_evidence"
		}
	}
	if _, ok := tools.facts[id]; ok {
		return "fact_as_evidence"
	}
	if passageHandle.MatchString(id) {
		return "unknown_evidence"
	}
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return "evidence_format"
	}
	return "unknown_evidence"
}

func retrievalOutcome(r retrieval.Result, omitted int) string {
	switch {
	case r.NoEligibleSources:
		return "no_eligible_sources"
	case r.Status == "partial" || len(r.Evidence) > 0:
		return r.Status
	case len(r.Leads) > 0:
		return "leads_only"
	case omitted > 0:
		return "off_target"
	default:
		return r.Status
	}
}

func (tools *turnTools) documentsRead(stage, status string, start time.Time, items []retrieval.Evidence, leads, omitted int) {
	if tools.service.cfg.Observe == nil {
		return
	}
	d := Diagnostic{Stage: stage, Outcome: status, Evidence: len(items), Leads: leads, Omitted: omitted}
	for _, e := range items[:min(len(items), 12)] {
		// Hash the stable source and passage identity before issuing turn-local IDs.
		ref := sha256.Sum256([]byte(e.DocumentID + "\x00" + e.ID))
		d.Sources = append(d.Sources, fmt.Sprintf("%x", ref[:8]))
	}
	tools.service.observe(tools.turn, start, d)
}
