// Package codex adapts one isolated SDK turn to the after-sales answer contract.
// The caller owns conversation state, evidence checks and delivery.
package codex

import (
	"encoding/json"
	"time"
)

// Config is provisioned by the operator. Use a separate private HomeDir per
// tenant/trust boundary. No settings or credentials are read from a login shell.
type Config struct {
	NodePath  string
	SDKPath   string
	HomeDir   string
	Model     string
	Provider  string // Empty uses the existing OpenAI or loopback Ollama configuration.
	APIKey    string `json:"-"`
	OllamaURL string // Local Responses endpoint, mutually exclusive with APIKey.
	Timeout   time.Duration
}

// Endpoint is created by the platform for one execution. It is never part of
// the prompt or the model-visible arguments of a tool.
type Endpoint struct {
	URL   string
	Token string `json:"-"`
}

type Input struct {
	ComposeGuidance bool      `json:"compose_guidance,omitempty"`
	Library         bool      `json:"library,omitempty"`
	Handbook        bool      `json:"handbook,omitempty"`
	Repair          bool      `json:"repair,omitempty"`
	Prompt          string    `json:"prompt"`
	ThreadID        string    `json:"thread_id,omitempty"`
	Images          []string  `json:"images,omitempty"` // platform-owned paths, in input order
	MCP             *Endpoint `json:"-"`
}

// Result is a candidate, not a committed answer. A model cannot supply the
// thread ID or usage. Escalation decisions require platform-side reconciliation.
type Result struct {
	ThreadID    string            `json:"thread_id"`
	AnswerItems []AnswerItem      `json:"answer_items"`
	Escalations []json.RawMessage `json:"escalations"`
	Images      []string          `json:"images,omitempty"` // opaque references, never filesystem paths
	Usage       Usage             `json:"usage"`
}

type Usage struct {
	InputTokens       int64 `json:"input_tokens"`
	CachedInputTokens int64 `json:"cached_input_tokens"`
	OutputTokens      int64 `json:"output_tokens"`
}

type AnswerItem struct {
	Kind             string            `json:"kind,omitempty"`
	Field            string            `json:"field,omitempty"`
	Question         string            `json:"question,omitempty"`
	ImageVersionHint *ImageVersionHint `json:"image_version_hint,omitempty"`
	MonitorRows      []MonitorRow      `json:"monitor_rows,omitempty"`
	NetworkPanel     *NetworkPanel     `json:"network_panel,omitempty"`
	Text             string            `json:"text,omitempty"`
	VerificationRef  string            `json:"verification_ref,omitempty"`
	Outcome          string            `json:"outcome,omitempty"`
	Result           string            `json:"result,omitempty"`
	Options          []Option          `json:"options,omitempty"`
	EvidenceIDs      []string          `json:"evidence_ids,omitempty"`
	Conditions       []string          `json:"conditions,omitempty"`
}

// ImageVersionHint is a model transcription, never a version observation.
// The host consumes it when constructing a confirmation question.
type ImageVersionHint struct {
	ImageNo int    `json:"image_no"`
	Labels  string `json:"labels"`
}

// MonitorRow is an unconfirmed transcription tied to a numbered upload.
// It cannot supply product, version, access or evidence claims.
type MonitorRow struct {
	ImageNo int      `json:"image_no"`
	Role    string   `json:"role"`
	Tabs    []string `json:"tabs"`
}

// NetworkPanel is a candidate transcription. The host checks its image
// binding and request rows before deriving any diagnostic guidance.
type NetworkPanel struct {
	ImageNo int          `json:"image_no"`
	Rows    []NetworkRow `json:"rows"`
}

type NetworkRow struct {
	Name   string `json:"name"`
	Status int    `json:"status"`
	Type   string `json:"type"`
}

type Option struct {
	Label      string `json:"label"`
	ObjectRef  string `json:"object_ref,omitempty"`
	MessageRef string `json:"message_ref,omitempty"`
	ImageNo    int    `json:"image_no,omitempty"`
}
