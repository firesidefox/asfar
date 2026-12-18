package aftersales

import (
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
)

// Diagnostic records bounded stage outcomes. Never include chat text, raw
// document names, model output, remote error strings or tool arguments.
type Diagnostic struct {
	Turn      string   `json:"turn"`
	Stage     string   `json:"stage"`
	Outcome   string   `json:"outcome"`
	Sources   []string `json:"sources,omitempty"`
	Evidence  int      `json:"evidence,omitempty"`
	Leads     int      `json:"leads,omitempty"`
	Omitted   int      `json:"off_target,omitempty"`
	ElapsedMS int64    `json:"elapsed_ms"`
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

func (tools *turnTools) activity(stage, status string) {
	tools.service.observe(tools.turn, time.Time{}, Diagnostic{Stage: stage, Outcome: status})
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
