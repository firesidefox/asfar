package roster_test

import (
	"context"
	"encoding/json"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitReleaseIsDistinctFromFetchAndLoad(t *testing.T) {
	db, r := api(t)
	roster.RegisterPublication(r.Group(""), db)
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_ROOT", t.TempDir())
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_TENANT", "1")
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_CHANNEL", "c")
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_KB", "selected")
	read := func() string {
		w := httptest.NewRecorder()
		ctx := context.WithValue(t.Context(), types.TenantIDContextKey, uint64(1))
		ctx = context.WithValue(ctx, types.TenantRoleContextKey, types.TenantRoleAdmin)
		r.ServeHTTP(w, httptest.NewRequest("GET", "/publication?channel_id=c", nil).WithContext(ctx))
		require.Equal(t, 200, w.Code)
		var b struct{ Data map[string]json.RawMessage }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &b))
		return string(b.Data["git_release"])
	}
	require.Empty(t, read())
	record := publication.GitRelease{TenantID: 1, KBID: "selected", CommitSHA: strings.Repeat("a", 40), Revision: 3, Approval: strings.Repeat("b", 64), Source: strings.Repeat("f", 64)}
	require.NoError(t, publication.SaveGitRelease(db, record))
	require.Contains(t, read(), `"state":"following"`)
	record.Pinned = true
	record.CommitSHA = strings.Repeat("c", 40)
	require.NoError(t, publication.SaveGitRelease(db, record))
	record.KBID = "other"
	record.Pinned = false
	require.NoError(t, publication.SaveGitRelease(db, record))
	record.KBID = "selected"
	record.TenantID = 2
	require.NoError(t, publication.SaveGitRelease(db, record))
	result := read()
	for _, s := range []string{`"state":"pinned"`, `"revision":3`, `"commit":"cccccccccccc"`, `"recorded_at"`} {
		require.Contains(t, result, s)
	}
	require.NotContains(t, result, record.Source)
	require.NotContains(t, result, record.CommitSHA)
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_CHANNEL", "another")
	require.Empty(t, read())
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_CHANNEL", "c")
	require.NoError(t, db.Exec("UPDATE support_git_publications SET commit_sha='private'").Error)
	require.JSONEq(t, `{"state":"unavailable"}`, read())
}
