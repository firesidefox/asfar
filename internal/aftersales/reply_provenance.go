package aftersales

import (
	"context"

	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

// Configuration and model resolution alone do not mean a call occurred.
// Record both initial generation and isolated repair calls on this view.
func (s *Service) runModel(ctx context.Context, req codex.Input) (codex.Result, error) {
	result, err := s.cfg.Runtime.Run(ctx, req)
	if p := s.provenance; p != nil {
		p.RuntimeCalled = true
		p.RuntimeFailed = p.RuntimeFailed || err != nil
		if name := s.cfg.PublicationModel.Name; roster.ValidModelLabel(name) {
			p.Model = name
		}
	}
	return result, err
}

// Use only the final output chosen by the worker. Failure notices must not
// inherit an earlier accepted draft that failed the last publication check.
func (s *Service) attachProvenance(out *output) {
	p := s.provenance
	if p == nil || out.Body == "" {
		return
	}
	if !out.Composed || out.passages != nil {
		p.Sources = out.passages
	}
	if !p.valid() {
		return
	}
	out.Provenance = p
	if next := out.Next; next != nil && next.LastGuidance == out.Body {
		next.LastSources = p.Sources
	}
}
