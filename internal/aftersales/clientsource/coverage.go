package clientsource

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/source"
)

// Coverage describes the readable inventory, independently of any search
// hits. It conveys neither a release claim nor the contents of a repository.
type Coverage struct {
	Primary        string   `json:"primary,omitempty"`
	PrimaryMissing bool     `json:"primary_missing"`
	Available      []string `json:"available"`
	Missing        []string `json:"missing"`
	Unavailable    []string `json:"unavailable,omitempty"` // configured but unreadable
	NoSourceFiles  []string `json:"no_source_files,omitempty"`
	Shared         []string `json:"shared"`
	SharedOnly     bool     `json:"shared_only"`
}

// Scope classifies the actual hit. An installed primary cannot turn a
// shared dependency's match into evidence from the main implementation.
func (c Coverage) Scope(repo string) string {
	switch {
	case slices.Contains(c.Available, repo):
		if repo == c.Primary {
			return "main"
		}
		return "companion"
	case len(c.Available) > 0 && slices.Contains(c.Shared, repo):
		return "shared"
	default:
		return ""
	}
}

// nsag-client-support/SKILL.md lines 18 and 37–40 identify the main client
// implementations. SPA/_FACTS.toml names its primary_repo explicitly.
// A portal frontend or tunnel dependency is not the PPS or VPN main repo.
var primarySources = map[string]string{
	"oneconnect": "nsag-client-desktop-v2",
	"sslclient":  "sslclient",
	"sslproxy":   "SSLProxy",
	"scp":        "SSLProxy",
	"spa":        "spa-firewall",
}

func (r *Reader) Coverage(product string) (Coverage, error) {
	product = strings.ToLower(product)
	repos := r.groups[product]
	if len(repos) == 0 {
		return Coverage{}, unavailable
	}
	c := Coverage{Primary: primarySources[product], Available: []string{}, Missing: []string{}, Shared: []string{}}
	// Check only this product's configured pins and its shared components.
	// A reader's pinned manifest stays fixed, but files can disappear.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	readable := func(name string, shared bool) bool {
		err := r.git.CheckPinnedSnapshot(ctx, name, r.pins[name])
		switch {
		case err == nil:
			return true
		case shared && len(c.Available) == 0:
			// An unusable dependency says nothing about the missing product.
			return false
		case errors.Is(err, source.ErrNoSourceFiles):
			c.NoSourceFiles = append(c.NoSourceFiles, name)
		default:
			c.Unavailable = append(c.Unavailable, name)
		}
		return false
	}
	for _, name := range repos {
		if r.pins[name] == "" {
			c.Missing = append(c.Missing, name)
		} else if readable(name, false) {
			c.Available = append(c.Available, name)
		}
	}
	for _, name := range r.shared {
		if r.pins[name] != "" && readable(name, true) {
			c.Shared = append(c.Shared, name)
		}
	}
	if ctx.Err() != nil {
		return Coverage{}, unavailable
	}
	c.PrimaryMissing = c.Primary != "" && !slices.Contains(c.Available, c.Primary)
	c.SharedOnly = len(c.Available) == 0 && len(c.Shared) > 0
	return c, nil
}
