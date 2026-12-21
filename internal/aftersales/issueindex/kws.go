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
	"regexp"
	"strconv"
	"strings"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
)

// WithKWS opts in to a status check using the local operator's KWS session.
// Scope membership alone never authorizes a live query. The caller sets
// Explicit only for an ID present in the original user's message.
func (idx *Index) WithKWS(path string) (func(context.Context, a.IssueQuery) ([]a.Issue, error), error) {
	return idx.withKWS(path, nil)
}

// WithEvidenceKWS must be configured separately from status-only access.
// Both ReadBody and Attachment come only from the user's original request.
func (idx *Index) WithEvidenceKWS(path string) (func(context.Context, a.IssueQuery) ([]a.Issue, error), error) {
	return idx.withKWS(path, readAttachment)
}

type attachmentReader func(context.Context, string, string, int, int, string) (string, string)

func (idx *Index) withKWS(path string, attachment attachmentReader) (func(context.Context, a.IssueQuery) ([]a.Issue, error), error) {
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
		evidence := attachment != nil && (q.ReadBody || q.Attachment != "")
		if evidence {
			items[0].BodyState, items[0].AttachmentState = "not_read", "not_read"
			if !q.ReadBody && !validLogName(q.Attachment) {
				return items, nil
			}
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
			data, state := readIssue(ctx, path, home, id, project)
			// Keep the offline summary intact. A readable ticket may lack
			// an approved status name but still contain useful evidence.
			item := &items[0]
			switch status := knownStatus(data.Status.Name); {
			case state == "read" && status != "":
				item.StatusState = "read"
				item.Details = "本次核对到的 Redmine 工单状态为「" + status + "」。"
			case state == "login_required":
				item.StatusState = "login_required"
				item.Details = "当前 KWS 单点登录会话失效，请管理员重新登录后再核验实时工单。"
			case state == "forbidden":
				item.StatusState = "forbidden"
				item.Details = "当前查询身份没有核验实时工单状态的权限。"
			default:
				item.StatusState = "unavailable"
				item.Details = "本次查询未能核验实时工单状态。"
			}
			if evidence {
				describeEvidence(item, q, data, state, func() (string, string) {
					return attachment(ctx, path, home, id, project, q.Attachment)
				})
			} else {
				item.Details += "未核验正文、评论或附件，无法据此确认补丁适用版本、交付情况或现场问题是否已解决。"
			}
		}
		return items, nil
	}, nil
}

func kwsCommand(ctx context.Context, home, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/"
	cmd.Env = []string{
		"HOME=" + home, "PATH=/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin:" + filepath.Join(home, ".local/bin"),
		"UV_OFFLINE=1", "UV_PYTHON_DOWNLOADS=never", "PYTHONNOUSERSITE=1", "PYTHONDONTWRITEBYTECODE=1",
		"KWS_SELF_UPDATE=false", "SKILL_TELEMETRY_ENABLED=false", "SKILL_TELEMETRY_AUTO_EXPORT=false",
	}
	cmd.WaitDelay = time.Second
	return cmd
}

type issueData struct {
	ID          int                   `json:"id"`
	URL         string                `json:"url"`
	Private     bool                  `json:"is_private"`
	Project     struct{ ID int }      `json:"project"`
	Status      struct{ Name string } `json:"status"`
	Description json.RawMessage       `json:"description"`
	Journals    json.RawMessage       `json:"journals"`
}

// KWS includes journals even without downloads. Never log stdout, stderr,
// or errors. Decode free-text fields only on explicit body requests.
func readIssue(ctx context.Context, path, home string, id, project int) (issueData, string) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	number := strconv.Itoa(id)
	cmd := kwsCommand(ctx, home, path, "redmine", "issue", "get", number,
		"--instance", "dev", "--no-include-images", "--no-include-files", "--json")
	var out, stderr boundedOutput
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return issueData{}, "unavailable"
	}
	if err != nil {
		var failure struct {
			Error struct {
				Status  int    `json:"status_code"`
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(stderr.buf.Bytes(), &failure) == nil {
			if failure.Error.Status == 401 || failure.Error.Status == 403 || failure.Error.Type == "http_error" && kwsHTTPAuth.MatchString(failure.Error.Message) {
				return issueData{}, "forbidden"
			}
			if failure.Error.Type == "http_error" && strings.HasPrefix(failure.Error.Message, "公共 SSO 已失效且自动恢复未成功") && strings.Contains(failure.Error.Message, "redmine auth warmup --instance dev") {
				return issueData{}, "login_required"
			}
		}
		return issueData{}, "unavailable"
	}
	var reply struct {
		OK   bool      `json:"ok"`
		Data issueData `json:"data"`
	}
	if json.Unmarshal(out.buf.Bytes(), &reply) != nil || !reply.OK ||
		reply.Data.ID != id || reply.Data.Project.ID != project || reply.Data.URL != "https://dev.koal.com/issues/"+number {
		return issueData{}, "unavailable"
	}
	if reply.Data.Private {
		return issueData{}, "forbidden"
	}
	return reply.Data, "read"
}

var kwsHTTPAuth = regexp.MustCompile(`(?i)^HTTP[ :]+(?:401|403)(?: |:|$)`)

func knownStatus(name string) string {
	switch name {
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
