package issueindex

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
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
		{"id":14,"role":"research"},{"id":15,"version":"7.0.29.2-patch001","kind":"fix"}]`))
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
	require.NotContains(t, result[0].Summary, "已关闭")
	q.ID, q.Query, q.Explicit = "", "#12", true
	_, err = read(ctx, q)
	require.NoError(t, err)
	q.Query = ""
	for _, id := range []string{"14", "15", "99", "012", "12;false"} {
		q.ID = id
		_, err = read(ctx, q)
		require.NoError(t, err)
	}
	require.NoFileExists(t, path+".calls")
	q.ID = "12"
	result, err = read(ctx, q)
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Contains(t, result[0].Summary, "已关闭")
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
	for _, body := range []string{
		"echo forbidden >&2; exit 4", "echo malformed", "exec sleep 30",
		start + `"id":13,"project":{"id":19}}}'`,
		start + `"id":12,"project":{"id":20}}}'`,
		start + `"id":12,"project":{"id":19},"is_private":true}}'`,
		`echo '{"ok":true,"data":{"id":12,"project":{"id":19},"url":"https://dev.koal.com/issues/12","status":{"name":"private"}}}'`,
	} {
		read, err := idx.WithKWS(fakeKWS(t, body))
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		result, err := read(ctx, q)
		cancel()
		require.NoError(t, err)
		require.Equal(t, base, result)
	}
}
