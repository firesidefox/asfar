package roster_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
)

func TestPublicationChannelIsolationAndReload(t *testing.T) {
	db, r := api(t)
	roster.RegisterPublication(r.Group(""), db)
	get := func(tenant uint64, role types.TenantRole, channel string, want int) string {
		req := httptest.NewRequest("GET", "/publication?channel_id="+channel, nil)
		ctx := context.WithValue(req.Context(), types.TenantIDContextKey, tenant)
		ctx = context.WithValue(ctx, types.TenantRoleContextKey, role)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(ctx))
		require.Equal(t, want, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		return w.Body.String()
	}
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	t.Setenv("WEKNORA_SUPPORT_SNAPSHOT_ROOT", root)
	t.Setenv("WEKNORA_SUPPORT_SNAPSHOT_TENANT", "1")
	t.Setenv("WEKNORA_SUPPORT_SNAPSHOT_CHANNEL", "c")
	t.Setenv("WEKNORA_SUPPORT_GIT_SYNC_ROOT", "")
	admin := types.TenantRoleAdmin
	get(0, admin, "c", 401)
	get(1, types.TenantRoleViewer, "c", 403)
	get(1, "", "c", 403)
	get(1, admin, "ordinary", 404)
	get(1, admin, "other", 404)
	get(1, admin, "c&path=/etc", 400)
	get(1, admin, "c&channel_id=c", 400)
	body := get(1, admin, "c", 200)
	require.Contains(t, body, `"state":"unavailable"`)
	require.Contains(t, body, `"git_sync":{"product_id":"nsag","state":"unbound"}`)

	// The very first refresh can fail before any installation exists.
	path := filepath.Join(root, "status.json")
	firstFailure := `{"attempted_at":"2026-12-18T03:04:05Z","error_source":"storage"}`
	require.NoError(t, os.WriteFile(path, []byte(firstFailure), 0600))
	require.Contains(t, get(1, admin, "c", 200), `"snapshot":{"state":"failed"`)

	versions := map[string]string{"client": strings.Repeat("a", 64), "scope": strings.Repeat("b", 64),
		"client_sources": strings.Repeat("c", 64), "gateway_sources": strings.Repeat("d", 64)}
	raw, err := json.Marshal(versions)
	require.NoError(t, err)
	version := fmt.Sprintf("%x", sha256.Sum256(raw))
	state := map[string]any{"versions": versions, "version": version, "attempted_at": "2026-12-18T03:04:05Z",
		"last_success_at": "2026-12-18T03:04:05Z", "source_gaps": []string{"private-name"},
		"needs_reload": false, "extra": "private-info"}
	save := func() {
		raw, err := json.Marshal(state)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0600))
	}
	save()
	unavailable := func() {
		t.Helper()
		require.Contains(t, get(1, admin, "c", 200), `"snapshot":{"state":"unavailable","needs_reload":false}`)
	}
	// A successful refresh record alone cannot establish an installed pair.
	unavailable()
	// refresh_snapshots.py digest(projection_pair(versions)) for this fixture.
	const pair = "c7b1842e4b282ef16945414fe8158e090923564167492a37b90dece4c5788fe5"
	generation := filepath.Join(root, pair)
	require.NoError(t, os.Mkdir(generation, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(generation, "knowledge.sqlite"), []byte("client"), 0400))
	require.NoError(t, os.WriteFile(filepath.Join(generation, "nsag-redmine.json"), []byte("scope"), 0600))
	current := filepath.Join(root, "current")
	require.NoError(t, os.Symlink(pair, current))
	body = get(1, types.TenantRoleOwner, "c", 200)
	for _, want := range []string{`"state":"ready"`, `"needs_reload":true`, `"missing_mirrors":1`, version[:12], `"documents":0`, `"group":"D"`} {
		require.Contains(t, body, want)
	}
	for _, unwanted := range []string{"private-", version, root, "dingtalk:bot", "agent_id", "api_key", "credentials"} {
		require.NotContains(t, body, unwanted)
	}
	require.Contains(t, get(2, admin, "other", 200), `"state":"unbound"`)
	t.Setenv("WEKNORA_SUPPORT_SNAPSHOT_TENANT", "2")
	require.Contains(t, get(1, admin, "c", 200), `"state":"unbound"`)
	t.Setenv("WEKNORA_SUPPORT_SNAPSHOT_TENANT", "1")
	t.Setenv("WEKNORA_SUPPORT_SNAPSHOT_CHANNEL", "other")
	require.Contains(t, get(1, admin, "c", 200), `"state":"unbound"`)
	t.Setenv("WEKNORA_SUPPORT_SNAPSHOT_CHANNEL", "c")

	state["loaded_version"], state["loaded_at"] = version, "2026-12-18T03:05:05Z"
	save()
	require.Contains(t, get(1, admin, "c", 200), `"loaded_version":"`+version[:12]+`"`)
	// A prior acknowledgment must not hide missing or replaced projections.
	for name, limit := range map[string]int64{"knowledge.sqlite": 128 << 20, "nsag-redmine.json": 2 << 20} {
		file := filepath.Join(generation, name)
		require.NoError(t, os.Rename(file, file+".target"))
		unavailable()
		require.NoError(t, os.Symlink(name+".target", file))
		unavailable()
		require.NoError(t, os.Remove(file))
		require.NoError(t, os.WriteFile(file, nil, 0600))
		unavailable()
		require.NoError(t, os.Truncate(file, limit+1))
		unavailable()
		require.NoError(t, os.Truncate(file, 1))
		require.NoError(t, os.Chmod(file, 0644))
		unavailable()
		require.NoError(t, os.Rename(file+".target", file))
	}
	other := filepath.Join(root, version)
	require.NoError(t, os.Rename(generation, other))
	unavailable()
	require.NoError(t, os.Remove(current))
	require.NoError(t, os.Symlink(version, current))
	unavailable()
	require.NoError(t, os.Remove(current))
	require.NoError(t, os.Symlink(pair, current))
	require.NoError(t, os.Symlink(version, generation))
	unavailable()
	require.NoError(t, os.Remove(generation))
	require.NoError(t, os.Rename(other, generation))

	state["error_source"] = "client"
	save()
	body = get(1, admin, "c", 200)
	require.Contains(t, body, `"state":"failed"`)
	require.Contains(t, body, `"needs_reload":false`)
	require.Contains(t, body, `"loaded_version":"`+version[:12]+`"`)
	state["error_source"] = "private-name"
	save()
	require.NotContains(t, get(1, admin, "c", 200), "private-name")
	state["error_source"] = ""
	versions["scope"] = strings.Repeat("e", 64)
	save()
	require.Contains(t, get(1, admin, "c", 200), `"state":"unavailable"`)
	versions["scope"] = strings.Repeat("b", 64)
	client, scope := versions["client"], versions["scope"]
	for _, tc := range []struct {
		name     string
		versions map[string]string
		want     string
	}{
		{"no source", map[string]string{"client": client, "scope": scope}, "ready"},
		{"client only", map[string]string{"client": client, "scope": scope, "client_sources": versions["client_sources"]}, "ready"},
		{"gateway only", map[string]string{"client": client, "scope": scope, "gateway_sources": versions["gateway_sources"]}, "ready"},
		{"missing scope", map[string]string{"client": client, "client_sources": versions["client_sources"]}, "unavailable"},
		{"missing client", map[string]string{"scope": scope, "gateway_sources": versions["gateway_sources"]}, "unavailable"},
		{"unknown", map[string]string{"client": client, "scope": scope, "other": client}, "unavailable"},
		{"bad digest", map[string]string{"client": client, "scope": scope, "client_sources": ""}, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.versions)
			require.NoError(t, err)
			digest := fmt.Sprintf("%x", sha256.Sum256(raw))
			state["versions"], state["version"], state["loaded_version"] = tc.versions, digest, digest
			save()
			body := get(1, admin, "c", 200)
			require.Contains(t, body, `"snapshot":{"state":"`+tc.want+`"`)
			if tc.want == "ready" {
				require.Contains(t, body, `"loaded_version":"`+digest[:12]+`"`)
				require.Contains(t, body, `"needs_reload":false`)
			}
		})
	}
	state["versions"], state["version"], state["loaded_version"] = versions, version, version
	save()
	require.NoError(t, os.Rename(path, path+".target"))
	require.NoError(t, os.Symlink(path+".target", path))
	require.Contains(t, get(1, admin, "c", 200), `"state":"unavailable"`)
}
