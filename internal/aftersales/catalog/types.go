// Package catalog defines the tenant's product catalog. Product IDs stay
// stable across releases. Observations belong to a case, never the catalog.
package catalog

import "github.com/firesidefox/asfar/internal/aftersales/retrieval"

type Scope = retrieval.Scope

type Product struct {
	ID              string          `json:"id"`
	Code            string          `json:"code"`
	Name            string          `json:"name"`
	Aliases         []string        `json:"aliases"`
	Models          []string        `json:"models"`
	Owner           string          `json:"owner"`
	Description     string          `json:"description"`
	Enabled         bool            `json:"enabled"`
	Revision        int64           `json:"revision"`
	Versions        []Version       `json:"versions"`
	Resources       []Resource      `json:"resources"`
	Signatures      []Signature     `json:"signatures"`
	Compatibilities []Compatibility `json:"compatibilities"`
}
type Version struct {
	ID          string   `json:"id"`
	Version     string   `json:"version"`
	Series      string   `json:"series"`
	Branch      string   `json:"branch"`
	Build       string   `json:"build"`
	Model       string   `json:"model"`
	ReleasedAt  string   `json:"released_at"`
	Status      string   `json:"status"`
	Changes     string   `json:"changes"`
	EvidenceRef string   `json:"evidence_ref"`
	Modules     []Module `json:"modules"`
}
type Module struct {
	ModuleID      string `json:"module_id"`
	RepositoryRef string `json:"repository_ref"`
	Ref           string `json:"ref"`
	CommitSHA     string `json:"commit_sha"`
}
type Resource struct {
	Kind           string `json:"kind"`
	Ref            string `json:"ref"`
	Purpose        string `json:"purpose"`
	Scope          Scope  `json:"scope"`
	GitURL         string `json:"git_url,omitempty"`
	GitRef         string `json:"git_ref,omitempty"`
	SourceDisabled bool   `json:"source_disabled,omitempty"`
}
type Signature struct {
	Kind        string `json:"kind"`
	Pattern     string `json:"pattern"`
	EvidenceRef string `json:"evidence_ref"`
	Scope       Scope  `json:"scope"`
}
type Compatibility struct {
	ID               string   `json:"id"`
	RelatedProductID string   `json:"related_product_id"`
	Usage            string   `json:"usage"`
	Scope            Scope    `json:"scope"`
	RelatedScope     Scope    `json:"related_scope"`
	Result           string   `json:"result"`
	Conditions       []string `json:"conditions"`
	EvidenceRef      string   `json:"evidence_ref"`
	VerifiedAt       string   `json:"verified_at"`
	Status           string   `json:"status"`
}
