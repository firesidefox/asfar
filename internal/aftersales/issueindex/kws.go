package issueindex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
)

// WithKWS opts in to a status check using the local operator's KWS session.
// Scope membership alone never authorizes a live query. The caller sets
// Explicit only for an ID present in the original user's message.
func (idx *Index) WithKWS(path string) (func(context.Context, a.IssueQuery) ([]a.Issue, error), error) {
	st, err := os.Lstat(path)
	if err != nil || !filepath.IsAbs(path) || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 || st.Mode().Perm()&0022 != 0 {
		return nil, errors.New("expected an absolute path to a trusted local KWS executable")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, q a.IssueQuery) ([]a.Issue, error) {
		items, err := idx.Read(ctx, q)
		if err != nil || len(items) != 1 || !q.Explicit || q.ID == "" {
			return items, err
		}
		id, _ := strconv.Atoi(q.ID) // Read already checked the canonical decimal ID.
		var project int
		for _, r := range idx.rows[id] {
			if r.Role != "" && r.Project > 0 {
				if project != 0 && project != r.Project {
					return items, nil
				}
				project = r.Project
			}
		}
		if project != 0 {
			if status := readStatus(ctx, path, home, id, project); status != "" {
				items[0].Summary += "。本次仅核对了 Redmine 工单状态「" + status + "」。"
				items[0].Details = "通过 KWS 核对了 dev 实例的单号、项目归属和状态。未核验正文、评论或附件，状态不能说明现场问题已解决或补丁已交付。"
			}
		}
		return items, nil
	}, nil
}

// KWS includes journals even without downloads. Never log its stdout, stderr
// or errors, and decode only fields needed to bind and label the status.
func readStatus(ctx context.Context, path, home string, id, project int) string {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	number := strconv.Itoa(id)
	cmd := exec.CommandContext(ctx, path, "redmine", "issue", "get", number,
		"--instance", "dev", "--no-include-images", "--no-include-files", "--json")
	cmd.Dir = "/"
	cmd.Env = []string{
		"HOME=" + home, "PATH=/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin:" + filepath.Join(home, ".local/bin"),
		"UV_OFFLINE=1", "PYTHONDONTWRITEBYTECODE=1", "SKILL_TELEMETRY_ENABLED=false", "SKILL_TELEMETRY_AUTO_EXPORT=false",
	}
	cmd.WaitDelay = time.Second
	var out boundedOutput
	cmd.Stdout = &out
	if cmd.Run() != nil || ctx.Err() != nil {
		return ""
	}
	var reply struct {
		OK   bool `json:"ok"`
		Data struct {
			ID      int                   `json:"id"`
			URL     string                `json:"url"`
			Private bool                  `json:"is_private"`
			Project struct{ ID int }      `json:"project"`
			Status  struct{ Name string } `json:"status"`
		} `json:"data"`
	}
	if json.Unmarshal(out.buf.Bytes(), &reply) != nil || !reply.OK || reply.Data.Private ||
		reply.Data.ID != id || reply.Data.Project.ID != project || reply.Data.URL != "https://dev.koal.com/issues/"+number {
		return ""
	}
	switch name := reply.Data.Status.Name; name {
	case "新建", "已分配", "待处理", "处理中", "进行中", "已确认", "已反馈", "待验证", "已验证", "已解决", "已关闭", "已拒绝", "已重开", "已取消", "已完成",
		"New", "Assigned", "In Progress", "Resolved", "Feedback", "Closed", "Rejected", "Reopened":
		return name
	}
	return ""
}

type boundedOutput struct{ buf bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 1<<20 {
		return 0, io.ErrShortWrite
	}
	return b.buf.Write(p)
}
