// Package clientsource locates literals in client or auxiliary gateway snapshots.
// A snapshot describes code at one commit, not a released or installed build.
package clientsource

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/source"
)

type Hit struct {
	Repo   string `json:"repo"`
	Commit string `json:"commit"`
	File   string `json:"file"`
	Line   int    `json:"line"`
}

type Reader struct {
	git      *source.Reader
	pins     map[string]string
	groups   map[string][]string
	shared   []string
	revision string
}

// Explicit client families and shared components from nsag-client-support.
var (
	unavailable = errors.New("缺少可用的源码快照")
	sha1        = regexp.MustCompile(`^[0-9a-f]{40}$`)
	proxy       = []string{"SSLProxy", "scp_config", "context-parser", "AutoUpdate", "StreamDivert"}
	families    = map[string][]string{
		"oneconnect": {"nsag-client-desktop-v2", "desktop-web-v2", "pki-service", "onion", "health_check", "tray", "spa-client"},
		"sslclient":  {"sslclient", "PM_USBkey", "PMEngine", "net_blocker"},
		"sslproxy":   proxy, "scp": proxy,
	}
	shared  = []string{"unified-policy", "FixMeister", "LicenseAgent", "skf2evp", "SKF-CSPAdapter", "tiny-skf-service", "cert-sso-client", "sso-logout-plugins", "secure-encrypt", "usb-notify", "codesign", "data-provider", "cmake-base"}
	gateway = map[string][]string{
		"apisix": {"apisix"},
		"pps":    {"gateway-portal"},
		"vpn":    {"pasovat"},
		"spa":    {"spa-firewall", "spa-fw-agent", "spa-install", "spa-kernel"},
	}
)

// New takes an immutable view of the active inventory. Deploying new source
// pins leaves an in-flight reader on its original objects.
func New(root string) (*Reader, error) {
	return newReader(root, families, shared)
}

// NewGateway isolates the additional module fact sources from client lookups.
func NewGateway(root string) (*Reader, error) {
	return newReader(root, gateway, nil)
}

func newReader(root string, groups map[string][]string, common []string) (*Reader, error) {
	git, err := source.New(root)
	if err != nil {
		return nil, unavailable
	}
	manifest := filepath.Join(root, "manifest.json")
	info, err := os.Lstat(manifest)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 {
		return nil, unavailable
	}
	data, err := os.ReadFile(manifest)
	var pins map[string]string
	if err != nil || json.Unmarshal(data, &pins) != nil || len(pins) == 0 {
		return nil, unavailable
	}
	for name, sha := range pins {
		known := slices.Contains(common, name)
		for _, repos := range groups {
			known = known || slices.Contains(repos, name)
		}
		if !known || !sha1.MatchString(sha) {
			return nil, unavailable
		}
	}
	canonical, _ := json.Marshal(pins)
	sum := sha256.Sum256(canonical)
	return &Reader{git: git, pins: pins, groups: groups, shared: common, revision: hex.EncodeToString(sum[:])}, nil
}

func (r *Reader) Revision() string { return r.revision }

// OnlyRepository narrows both inventory and lookup before any Git command.
// Preserve the family so a companion still cannot claim to be its main repo.
func (r *Reader) OnlyRepository(family, repo string) (*Reader, error) {
	if r != nil {
		family = strings.ToLower(family)
		for _, name := range r.groups[family] {
			if strings.EqualFold(name, repo) {
				view := *r
				view.groups = map[string][]string{family: {name}}
				view.shared = nil
				return &view, nil
			}
		}
	}
	return nil, unavailable
}

func (r *Reader) Lookup(ctx context.Context, product, term string) ([]Hit, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var hits []Hit
	var matchedFamily bool
	for _, repos := range [][]string{r.groups[strings.ToLower(product)], r.shared} {
		for _, name := range repos {
			sha := r.pins[name]
			if sha == "" {
				continue
			}
			rows, err := r.git.ReadPinnedSnapshot(ctx, name, sha, term)
			if err != nil {
				// Keep healthy product mirrors usable after a partial loss.
				// Never turn a rejected query or timeout into an empty match.
				if ctx.Err() == nil && (errors.Is(err, source.ErrPinnedSnapshot) || errors.Is(err, source.ErrNoSourceFiles)) {
					continue
				}
				return nil, unavailable
			}
			matchedFamily = true
			for _, row := range rows {
				hits = append(hits, Hit{Repo: name, Commit: sha[:12], File: row.File, Line: row.Line})
				if len(hits) == 5 {
					return hits, nil
				}
			}
		}
		if !matchedFamily {
			return nil, unavailable
		}
	}
	return hits, nil
}
