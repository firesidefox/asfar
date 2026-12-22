package issueindex

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/stretchr/testify/require"
)

func snapshot(t *testing.T, rows string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nsag-redmine.json")
	data := fmt.Sprintf(`{"sha256":"%x","rows":%s}`, sha256.Sum256([]byte(rows)), rows)
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	return path
}

func TestReadBoundedSnapshot(t *testing.T) {
	path := snapshot(t, `[{"id":12,"role":"support"},{"id":12,"role":"research"},
		{"id":12,"version":"7.0.29.2-patch001","kind":"change"},
		{"id":15,"version":"7.0.29.2-patch001","kind":"fix"},
		{"id":16,"version":"7.0.29.2-patch002","kind":"feature"}]`)
	idx, err := Open(path)
	require.NoError(t, err)
	require.Regexp(t, "^[a-f0-9]{64}$", idx.Revision())
	other, err := Open(snapshot(t, `[{"id":12,"role":"research"}]`))
	require.NoError(t, err)
	require.NotEqual(t, idx.Revision(), other.Revision())
	read := func(q a.IssueQuery) []a.Issue {
		items, err := idx.Read(context.Background(), q)
		require.NoError(t, err)
		return items
	}
	q := a.IssueQuery{ProductID: "nsag", Project: Project, Query: "Redmine #12"}
	got := read(q)
	require.Len(t, got, 1)
	require.Equal(t, "12", got[0].ID)
	require.Contains(t, got[0].Summary, "售后")
	require.Contains(t, got[0].Summary, "研发")
	require.Contains(t, got[0].Summary, "非实时")
	require.Contains(t, got[0].Summary, "7.0.29.2-patch001")
	require.False(t, got[0].Verified)
	q.Query, q.ID, q.Version = "", "12", "7.0.28.0"
	require.NotContains(t, read(q)[0].Summary, "patch001")
	q.ID = "15"
	require.Empty(t, read(q))
	q.Version = "7.0.29.2"
	got = read(q)
	require.Len(t, got, 1)
	require.Contains(t, got[0].Summary, "补丁目录")
	require.NotContains(t, got[0].Summary, "收录")
	require.Contains(t, got[0].Details, "附件")
	require.False(t, got[0].Verified)
	q.ID, q.Query = "", "7.0.29.2-patch001"
	require.Len(t, read(q), 2)
	q.Version = "7.0.29.2-patch002"
	require.Empty(t, read(q))
	q.Query = "无法登录"
	require.Empty(t, read(q))
	q.Query = "#16"
	q.Project = "different"
	require.Empty(t, read(q))
	q.ProductID, q.Project = "aisg", Project
	require.Empty(t, read(q))
}

func TestRejectUntrustedSnapshot(t *testing.T) {
	for _, rows := range []string{
		`[]`, `[{"id":0,"role":"support"}]`, `[{"id":1,"role":"pending"}]`,
		`[{"id":1,"role":"research","notes":"private"}]`,
		`[{"id":1,"role":"support","kind":"fix","version":"7.0.29.2-patch003"}]`,
		`[{"id":1,"kind":"fix","version":"7.0.29.2-custom"}]`,
		`[{"id":1,"kind":"unverified","version":"7.0.29.2-patch002"}]`,
	} {
		_, err := Open(snapshot(t, rows))
		require.Error(t, err)
	}
	path := snapshot(t, `[{"id":7,"role":"research"}]`)
	require.NoError(t, os.Chmod(path, 0644))
	_, err := Open(path)
	require.Error(t, err)
	require.NoError(t, os.Chmod(path, 0600))
	require.NoError(t, os.WriteFile(path, []byte(`{"sha256":"bad","rows":[{"id":1,"role":"support"}]}`), 0600))
	_, err = Open(path)
	require.Error(t, err)
}
