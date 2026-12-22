package issueindex

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/stretchr/testify/require"
)

func fakeKWS(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kws")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0700))
	return path
}

func TestKWSOnlyExplicitAcceptedGet(t *testing.T) {
	idx, err := Open(snapshot(t, `[{"id":12,"role":"support","project":19},
		{"id":14,"role":"research"},{"id":15,"version":"7.0.29.2-patch001","kind":"fix"},
		{"id":16,"role":"support","project":19},{"id":16,"role":"research","project":20}]`))
	require.NoError(t, err)
	_, err = idx.WithKWS("kws")
	require.Error(t, err)
	t.Setenv("TEST_SERVICE_SECRET", "do-not-forward")
	path := fakeKWS(t, `
echo called >> "$0.calls"
[ -z "$TEST_SERVICE_SECRET" ] || exit 1
[ "$*" = "redmine issue get 12 --instance dev --no-include-images --no-include-files --json" ] || exit 2
echo '{"ok":true,"data":{"id":12,"url":"https://dev.koal.com/issues/12","project":{"id":19},
"status":{"name":"已关闭"},"subject":"private","description":"private","journals":[{"notes":"private"}],
"attachments":[{"filename":"private"}],"author":{"name":"private"}}}'`)
	read, err := idx.WithKWS(path)
	require.NoError(t, err)
	q := a.IssueQuery{ProductID: "nsag", Project: Project, ID: "12"}
	ctx := context.Background()
	result, err := read(ctx, q)
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Equal(t, "index_only", result[0].StatusState)
	summary := result[0].Summary
	require.NotContains(t, result[0].Summary, "已关闭")
	q.ID, q.Query, q.Explicit = "", "#12", true
	_, err = read(ctx, q)
	require.NoError(t, err)
	q.Query = ""
	for _, id := range []string{"14", "15", "16", "99", "012", "12;false"} {
		q.ID = id
		items, err := read(ctx, q)
		require.NoError(t, err)
		for _, item := range items {
			require.Equal(t, "index_only", item.StatusState)
		}
	}
	require.NoFileExists(t, path+".calls")
	q.ID = "12"
	result, err = read(ctx, q)
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Equal(t, "read", result[0].StatusState)
	require.Equal(t, summary, result[0].Summary)
	require.Contains(t, result[0].Details, "已关闭")
	require.NotContains(t, result[0].Summary+result[0].Details, "private")
	require.Contains(t, result[0].Details, "未核验")
	require.Contains(t, result[0].Details, "附件")
	require.False(t, result[0].Verified)
}

func TestKWSFailureKeepsSnapshot(t *testing.T) {
	idx, err := Open(snapshot(t, `[{"id":12,"role":"support","project":19}]`))
	require.NoError(t, err)
	q := a.IssueQuery{ProductID: "nsag", Project: Project, ID: "12", Explicit: true}
	base, err := idx.Read(context.Background(), q)
	require.NoError(t, err)
	const start = `echo '{"ok":true,"data":{"url":"https://dev.koal.com/issues/12","status":{"name":"已关闭"},`
	const timedOut = `echo '{"error":{"status_code":403}}' >&2; exec sleep 30`
	require.Equal(t, "index_only", base[0].StatusState)
	messages := make(map[string]string)
	for _, tc := range []struct{ cmd, state string }{
		{`echo '{"error":{"status_code":403,"message":"private"}}' >&2; exit 4`, "forbidden"},
		{`echo '{"error":{"status_code":401,"message":"private"}}' >&2; exit 4`, "forbidden"},
		{`echo '{"error":{"type":"http_error","message":"HTTP 403: private"}}' >&2; exit 4`, "forbidden"},
		{`echo '{"error":{"type":"http_error","message":"公共 SSO 已失效且自动恢复未成功，请执行 redmine auth warmup --instance dev；证书不可用时再扫码"}}' >&2; exit 4`, "login_required"},
		{start + `"id":12,"project":{"id":19},"is_private":true}}'`, "forbidden"},
		{"echo forbidden >&2; exit 4", "unavailable"},
		{"echo malformed", "unavailable"},
		{timedOut, "unavailable"},
		{start + `"id":13,"project":{"id":19}}}'`, "unavailable"},
		{start + `"id":12,"project":{"id":20}}}'`, "unavailable"},
		{`echo '{"ok":true,"data":{"id":12,"project":{"id":19},"url":"https://dev.koal.com/issues/12","status":{"name":"private"}}}'`, "unavailable"},
	} {
		read, err := idx.WithKWS(fakeKWS(t, tc.cmd))
		require.NoError(t, err)
		deadline := 5 * time.Second
		if tc.cmd == timedOut {
			deadline = 300 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), deadline)
		result, err := read(ctx, q)
		cancel()
		require.NoError(t, err)
		require.Len(t, result, 1)
		got := result[0]
		require.Equal(t, tc.state, got.StatusState)
		require.Equal(t, base[0].Summary, got.Summary)
		require.False(t, got.Verified)
		require.NotEqual(t, base[0].Details, got.Details)
		require.Contains(t, got.Details, "未核验正文")
		require.NotContains(t, got.Details, "已关闭")
		require.NotContains(t, got.Details, "private")
		require.NotContains(t, got.Details, "403")
		if prior, ok := messages[tc.state]; ok {
			require.Equal(t, prior, got.Details)
		}
		messages[tc.state] = got.Details
	}
	require.Contains(t, messages["forbidden"], "权限")
	require.NotContains(t, messages["unavailable"], "权限")
	require.NotEqual(t, messages["unavailable"], messages["forbidden"])
}
