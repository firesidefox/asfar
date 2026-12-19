package roster

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strconv"
	"time"
)

type gitSyncStatus struct {
	ProductID         string     `json:"product_id"`
	State             string     `json:"state"`
	AttemptedAt       *time.Time `json:"attempted_at,omitempty"`
	Stage             string     `json:"stage,omitempty"`
	Reason            string     `json:"reason,omitempty"`
	LastSuccessAt     *time.Time `json:"last_success_at,omitempty"`
	LastSuccessCommit string     `json:"last_success_commit,omitempty"`
}

var syncCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// The scheduled full publication covers NSAG only. Manual local imports,
// document approvals and the independently loaded volumes cannot attest to a
// successful upstream fetch. Never infer this status from their timestamps.
func readGitSync(tenant uint64, channel string) gitSyncStatus {
	const prefix = "WEKNORA_SUPPORT_GIT_SYNC_"
	const product = "nsag"
	root, kb := os.Getenv(prefix+"ROOT"), os.Getenv(prefix+"KB")
	id := strconv.FormatUint(tenant, 10)
	unbound := gitSyncStatus{ProductID: product, State: "unbound"}
	if root == "" || kb == "" || channel == "" || os.Getenv(prefix+"TENANT") != id || os.Getenv(prefix+"CHANNEL") != channel {
		return unbound
	}
	raw, err := readPrivateStatus(root)
	if errors.Is(err, os.ErrNotExist) {
		return gitSyncStatus{ProductID: product, State: "unknown"}
	}
	var file struct {
		gitSyncStatus
		TenantID  string `json:"tenant_id"`
		ChannelID string `json:"channel_id"`
		KBID      string `json:"kb_id"`
	}
	bad := gitSyncStatus{ProductID: product, State: "unavailable"}
	if err != nil || json.Unmarshal(raw, &file) != nil {
		return bad
	}
	if file.TenantID != id || file.ChannelID != channel || file.KBID != kb || file.ProductID != product {
		return unbound
	}
	s := file.gitSyncStatus
	if s.AttemptedAt == nil || s.AttemptedAt.IsZero() {
		return bad
	}
	if s.LastSuccessAt != nil || s.LastSuccessCommit != "" {
		if s.LastSuccessAt == nil || s.LastSuccessAt.IsZero() || !syncCommit.MatchString(s.LastSuccessCommit) {
			return bad
		}
		s.LastSuccessCommit = s.LastSuccessCommit[:12]
	}
	switch s.State {
	case "ready":
		if s.Stage != "" || s.Reason != "" || s.LastSuccessAt == nil || s.LastSuccessAt.Before(*s.AttemptedAt) {
			return bad
		}
	case "started", "failed":
		if s.LastSuccessAt != nil && s.LastSuccessAt.After(*s.AttemptedAt) {
			return bad
		}
		switch s.Stage {
		case "list_source_modules", "fetch_knowledge", "fetch_sources", "publish_full":
		default:
			return bad
		}
		if s.State == "started" && s.Reason == "" {
			return s
		}
		if s.State != "failed" {
			return bad
		}
		switch s.Reason {
		case "connect_timeout", "process_timeout", "host_key", "permission", "git_error", "invalid", "failed":
		default:
			return bad
		}
	default:
		return bad
	}
	return s
}
