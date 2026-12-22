package center_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/types"
)

func TestOnlineReleasePinsAreCheckedBeforeTheyBecomeImmutable(t *testing.T) {
	const product = `{"code":"gw","name":"网关","enabled":true,"resources":[
		{"kind":"repository","ref":"console","scope":{"all":true},"git_url":"https://git.example.test/team/repo.git","git_ref":"HEAD"}],
		"versions":[{"version":"7.0.28","series":"7.x","status":"active","released_at":"2026-12-10","evidence_ref":"release-28",
		"modules":[{"module_id":"admin","repository_ref":"console","ref":"v7.0.28","commit_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}]}`
	c := api(testDB(t), 1)
	for _, ref := range []string{"v7.0.28", "HEAD", "refs/tags/bad..ref"} {
		c.call(t, "POST", "", strings.Replace(product, "v7.0.28", ref, 1), 400)
	}
	draft := c.call(t, "POST", "", strings.Replace(product, "active", "draft", 1), 200)
	activated := strings.Replace(draft, "draft", "active", 1)
	c.call(t, "PUT", "/gw", activated, 400)
	require.JSONEq(t, draft, c.call(t, "GET", "/gw", "", 200))
	saved := c.call(t, "PUT", "/gw", strings.Replace(activated, "v7.0.28", "refs/tags/v7.0.28", 1), 200)
	const another = `{"module_id":"api","repository_ref":"console","ref":"refs/tags/v7.0.28","commit_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`
	conflict := strings.Replace(saved, `"modules":[`, `"modules":[`+another+`,`, 1)
	c.call(t, "PUT", "/gw", conflict, 400)
	c.call(t, "PUT", "/gw", strings.Replace(conflict, "refs/tags/v7.0.28", "refs/heads/v7.0.28", 1), 200)

	// Disabled repositories can retain local labels. Enabling the URL
	// must not turn an ambiguous label into an online release pin.
	c = api(testDB(t), 1)
	disabled := c.call(t, "POST", "", strings.Replace(product, `"git_ref"`, `"source_disabled":true,"git_ref"`, 1), 200)
	c.call(t, "PUT", "/gw", strings.Replace(disabled, `"source_disabled":true`, `"source_disabled":false`, 1), 400)
}

func TestSourcePullRequiresSavedRepositoryAndAdmin(t *testing.T) {
	db := testDB(t)
	editor := api(db, 1)
	const product = `{"code":"gw","name":"网关","enabled":true,"resources":[
		{"kind":"repository","ref":"console","scope":{"all":true},"git_url":"https://git.example.test/team/repo.git","git_ref":"refs/heads/main"},
		{"kind":"repository","ref":"off","scope":{"all":true},"git_url":"https://git.example.test/team/old.git","source_disabled":true},
		{"kind":"repository","ref":"local","scope":{"all":true}},
		{"kind":"issue","ref":"tickets","scope":{"all":true}}
	]}`
	saved := editor.call(t, "POST", "", product, 200)
	editor.call(t, "POST", "", `{"code":"off","name":"停用","enabled":false,"resources":[{"kind":"repository","ref":"console","scope":{"all":true},"git_url":"https://git.example.test/team/repo.git"}]}`, 200)
	const suffix = "/gw/sources/pull"
	const body = `{"revision":1,"ref":"console"}`
	t.Setenv("WEKNORA_SUPPORT_SOURCE_ROOT", t.TempDir())
	t.Setenv("WEKNORA_SUPPORT_SOURCE_TENANT", "1")
	t.Setenv("WEKNORA_SUPPORT_GIT_HOSTS", "git.example.test")
	// No real git executable or network access, even if a check regresses.
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	as := func(tenant uint64, role types.TenantRole, apiKey bool) client {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			ctx := context.WithValue(c.Request.Context(), types.TenantRoleContextKey, role)
			if apiKey {
				ctx = types.WithTenantAPIKeyScope(ctx, types.TenantAPIKeyScope{FullAccess: true})
			}
			c.Request = c.Request.WithContext(ctx)
		})
		center.Register(r.Group(path), db)
		return client{r, tenant}
	}
	api(db, 0).call(t, "POST", suffix, body, 401)
	editor.call(t, "POST", suffix, body, 403)
	as(1, types.TenantRoleContributor, false).call(t, "POST", suffix, body, 403)
	as(1, types.TenantRoleAdmin, true).call(t, "POST", suffix, body, 403)
	as(2, types.TenantRoleOwner, false).call(t, "POST", suffix, body, 403)
	t.Setenv("WEKNORA_SUPPORT_SOURCE_TENANT", "2")
	as(2, types.TenantRoleOwner, false).call(t, "POST", suffix, body, 404)
	t.Setenv("WEKNORA_SUPPORT_SOURCE_TENANT", "1")
	admin := as(1, types.TenantRoleAdmin, false)
	admin.call(t, "POST", "/off/sources/pull", body, 400)
	for _, ref := range []string{"off", "local", "tickets", "unknown"} {
		admin.call(t, "POST", suffix, strings.Replace(body, "console", ref, 1), 400)
	}
	admin.call(t, "POST", suffix, `{"revision":2,"ref":"console"}`, 409)
	for _, bad := range []string{
		"", "null", "[]", "{}", body + "{}", body + strings.Repeat(" ", 4096),
		`{"revision":1}`, `{"ref":"console"}`, `{"revision":0,"ref":"console"}`,
		`{"revision":"1","ref":"console"}`, `{"revision":1,"ref":"console","ref":"off"}`,
		`{"revision":1,"Revision":2,"ref":"console"}`, `{"revision":1,"Ref":"console"}`,
		`{"revision":1,"ref":"console","git_url":"https://git.example.test/other/repo.git"}`,
		`{"revision":1,"ref":"console","git_ref":"refs/heads/other"}`,
		`{"revision":1,"ref":"console","tenant_id":2}`,
	} {
		admin.call(t, "POST", suffix, bad, 400)
	}
	admin.call(t, "POST", suffix+"?ref=off", body, 400)
	t.Setenv("WEKNORA_SUPPORT_SOURCE_TENANT", "")
	admin.call(t, "POST", suffix, body, 403)
	t.Setenv("WEKNORA_SUPPORT_SOURCE_TENANT", "1")
	t.Setenv("WEKNORA_SUPPORT_SOURCE_ROOT", "")
	admin.call(t, "POST", suffix, body, 503)
	t.Setenv("WEKNORA_SUPPORT_SOURCE_ROOT", t.TempDir())
	admin.call(t, "POST", suffix, body, 503)
	// This Git stand-in only accepts the stored URL and branch. A successful
	// fetch must not create a new product revision or return repository paths.
	const fakeGit = `#!/bin/sh
set -eu
for arg do
  case "$arg" in
    --git-dir=*) repo=${arg#--git-dir=} ;;
    init) /bin/mkdir -p "$repo/objects"; : >"$repo/config"; exit 0 ;;
    fetch) case "$*" in
      *" https://git.example.test/team/repo.git +refs/heads/main:refs/incoming/0") exit 0 ;;
      *) exit 1 ;;
    esac ;;
    cat-file) echo 0123456789012345678901234567890123456789; exit 0 ;;
    for-each-ref) case "$*" in
      *" for-each-ref --format=%(refname) refs/verified/") exit 0 ;;
      *) exit 1 ;;
    esac ;;
    update-ref) exit 0 ;;
  esac
done
exit 1
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(fakeGit), 0700))
	t.Setenv("WEKNORA_SUPPORT_GIT_HOSTS", "other.example.test,git.example.test.invalid")
	req := httptest.NewRequest("POST", path+suffix, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(context.WithValue(req.Context(), types.TenantIDContextKey, uint64(1)))
	w := httptest.NewRecorder()
	admin.router.ServeHTTP(w, req)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"success":false,"message":"未配置可拉取的仓库或 Git 主机未启用"}`, w.Body.String())
	t.Setenv("WEKNORA_SUPPORT_GIT_HOSTS", "other.example.test, git.example.test")
	const expected = `{"ref":"console","git_ref":"refs/heads/main","commit":"0123456789012345678901234567890123456789","verified_modules":0}`
	require.JSONEq(t, expected, admin.call(t, "POST", suffix, body, 200))
	require.JSONEq(t, expected, as(1, types.TenantRoleOwner, false).call(t, "POST", suffix, `{"ref":"console","revision":1}`, 200))
	require.JSONEq(t, saved, editor.call(t, "GET", "/gw", "", 200))
}
