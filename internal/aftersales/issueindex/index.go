// Package issueindex reads a deliberately narrow offline projection. An
// accepted membership is not permission to read an issue. A release-note
// entry is not evidence that a particular customer's problem is resolved.
package issueindex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	a "github.com/firesidefox/asfar/internal/aftersales"
)

const Project = "nsag-redmine"
const maxBytes = 2 << 20

var (
	invalid   = errors.New("invalid or non-private NSAG Redmine scope snapshot")
	patch     = regexp.MustCompile(`^[0-9]{1,3}(?:\.[0-9]{1,3}){3}-patch[0-9]{3}$`)
	kindNames = map[string]string{"fix": "修复项", "change": "变更项", "feature": "功能项"}
	roleNames = map[string]string{"research": "研发", "support": "售后"}
)

type row struct {
	ID      int    `json:"id"`
	Role    string `json:"role"`
	Project int    `json:"project"`
	Version string `json:"version"`
	Kind    string `json:"kind"`
}

type Index struct {
	revision string
	rows     map[int][]row
	patches  map[string][]int
}

// Revision changes when the projected rows change, including withdrawals.
func (idx *Index) Revision() string { return idx.revision }

// Open validates the complete snapshot once. The returned index is immutable.
func Open(path string) (*Index, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > maxBytes {
		return nil, invalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	if current, err := f.Stat(); err != nil || !os.SameFile(st, current) {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	var envelope struct {
		SHA256 string          `json:"sha256"`
		Rows   json.RawMessage `json:"rows"`
	}
	if err != nil || len(data) > maxBytes || json.Unmarshal(data, &envelope) != nil ||
		envelope.SHA256 != fmt.Sprintf("%x", sha256.Sum256(envelope.Rows)) {
		return nil, invalid
	}
	var rows []row
	decoder := json.NewDecoder(bytes.NewReader(envelope.Rows))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&rows) != nil || len(rows) == 0 {
		return nil, invalid
	}
	idx := &Index{revision: envelope.SHA256, rows: make(map[int][]row), patches: make(map[string][]int)}
	for _, r := range rows {
		if r.ID <= 0 || r.ID > 999999999 {
			return nil, invalid
		}
		if r.Role != "" {
			if roleNames[r.Role] == "" || r.Version != "" || r.Kind != "" || r.Project < 0 || r.Project > 999999999 {
				return nil, invalid
			}
		} else {
			if !patch.MatchString(r.Version) || kindNames[r.Kind] == "" || r.Project != 0 {
				return nil, invalid
			}
			if !slices.Contains(idx.patches[r.Version], r.ID) {
				idx.patches[r.Version] = append(idx.patches[r.Version], r.ID)
			}
		}
		idx.rows[r.ID] = append(idx.rows[r.ID], r)
	}
	return idx, nil
}

// Read accepts a project-local issue number or an exact patch identifier.
// Search deliberately cannot enumerate unrelated issues by an arbitrary query.
func (idx *Index) Read(ctx context.Context, q a.IssueQuery) ([]a.Issue, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q.ProductID != "nsag" || q.Project != Project {
		return nil, nil
	}
	query := strings.TrimSpace(q.Query)
	var ids []int
	if q.ID != "" {
		id, err := strconv.Atoi(q.ID)
		if err != nil || strconv.Itoa(id) != q.ID || query != "" {
			return nil, nil
		}
		ids = []int{id}
	} else if ticket := q.IndexTicketID(); ticket != "" {
		id, _ := strconv.Atoi(ticket)
		ids = []int{id}
	} else {
		ids = idx.patches[query]
		if len(ids) == 0 || !compatible(q.Version, query) {
			return nil, nil
		}
		q.Version = query
	}
	var out []a.Issue
	// Project membership alone does not place a ticket in a named patch.
	// For a patch-scoped ticket, require a matching release-note row.
	exactPatch := patch.MatchString(q.Version)
	status := ""
	if q.ID != "" {
		status = "index_only"
	}
	for _, id := range ids {
		var notes []string
		for _, r := range idx.rows[id] {
			if r.Role != "" {
				if !exactPatch {
					notes = append(notes, roleNames[r.Role]+"范围收录")
				}
			} else if compatible(q.Version, r.Version) {
				notes = append(notes, "补丁目录 "+r.Version+"（"+kindNames[r.Kind]+"）")
			}
		}
		if len(notes) > 0 {
			out = append(out, a.Issue{
				ID:          strconv.Itoa(id),
				StatusState: status,
				Summary:     "NSAG 索引快照（非实时）" + strings.Join(notes, "，"),
				Details:     "仅有范围或补丁目录记录，未读取工单正文、附件或实时状态。不能据此确认标准版适用性、版本继承、交付、现场安装生效情况或现场是否已解决。",
				Verified:    false,
			})
		}
	}
	return out, nil
}

func compatible(version, release string) bool {
	base, _, _ := strings.Cut(release, "-patch")
	return version == "" || version == base || version == release
}
