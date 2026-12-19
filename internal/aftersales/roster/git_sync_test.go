package roster

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGitSyncStatusIsolationAndValidation(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	const kb = "8ec720a1-85de-405c-b377-407228181caa"
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_ROOT", root)
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_TENANT", "1")
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_CHANNEL", "test")
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_KB", kb)
	read := func() gitSyncStatus { return readGitSync(1, "test") }
	require.Equal(t, "unknown", read().State)
	path := filepath.Join(root, "status.json")
	record := map[string]any{
		"product_id": "nsag", "channel_id": "test", "tenant_id": "1", "kb_id": kb,
		"attempted_at": "2026-12-19T09:11:22Z", "state": "started", "stage": "list_source_modules",
		"extra": "private-path",
	}
	save := func() {
		raw, err := json.Marshal(record)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0600))
	}
	save()
	require.Equal(t, "started", read().State)
	require.Nil(t, read().LastSuccessAt)
	record["state"], record["stage"], record["reason"] = "failed", "fetch_knowledge", "connect_timeout"
	save()
	require.Equal(t, "failed", read().State)
	require.Nil(t, read().LastSuccessAt)
	const success = "2026-12-18T11:12:13Z"
	record["last_success_at"], record["last_success_commit"] = success, strings.Repeat("a", 40)
	save()
	got, err := json.Marshal(read())
	require.NoError(t, err)
	require.JSONEq(t, `{"product_id":"nsag","attempted_at":"2026-12-19T09:11:22Z","state":"failed",
		"stage":"fetch_knowledge","reason":"connect_timeout","last_success_at":"2026-12-18T11:12:13Z",
		"last_success_commit":"aaaaaaaaaaaa"}`, string(got))
	require.Equal(t, "unbound", readGitSync(2, "test").State)
	require.Equal(t, "unbound", readGitSync(1, "other").State)
	for _, key := range []string{"tenant_id", "channel_id", "kb_id", "product_id"} {
		old := record[key]
		record[key] = "other"
		save()
		require.Equal(t, "unbound", read().State)
		require.Nil(t, read().LastSuccessAt)
		record[key] = old
	}
	for _, key := range []string{"state", "attempted_at", "last_success_at", "last_success_commit", "reason", "stage"} {
		old := record[key]
		record[key] = "private-path"
		save()
		require.Equal(t, "unavailable", read().State, key)
		record[key] = old
	}
	delete(record, "stage")
	delete(record, "reason")
	record["state"] = "ready"
	save()
	require.Equal(t, "unavailable", read().State, "success belongs to an older attempt")
	record["last_success_at"] = "2026-12-19T09:11:26Z"
	save()
	require.Equal(t, "ready", read().State)
	require.NoError(t, os.Chmod(path, 0644))
	require.Equal(t, "unavailable", read().State)
	require.NoError(t, os.Chmod(path, 0600))
	require.NoError(t, os.Rename(path, path+".target"))
	require.NoError(t, os.Symlink(path+".target", path))
	require.Equal(t, "unavailable", read().State)
}
