package dingtalk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/roster"
	"github.com/stretchr/testify/require"
)

func TestDirectoryClientOrganizationAndGroupPagination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data map[string]any
		if r.Method == http.MethodPost {
			require.NoError(t, json.NewDecoder(r.Body).Decode(&data))
		}
		w.Header().Set("Content-Type", "application/json")
		var reply string
		switch r.URL.Path {
		case "/auth/scopes":
			reply = `{"errcode":0,"auth_org_scopes":{"authed_dept":[1],"authed_user":["extra"]}}`
		case "/topapi/v2/department/listsub":
			if data["dept_id"] == float64(1) {
				reply = `{"errcode":0,"result":[{"dept_id":2,"name":"研发部"}]}`
			} else {
				reply = `{"errcode":0,"result":[]}`
			}
		case "/topapi/v2/user/list":
			if data["dept_id"] == float64(1) {
				reply = `{"errcode":0,"result":{"list":[],"has_more":false}}`
			} else if data["cursor"] == float64(0) {
				reply = `{"errcode":0,"result":{"list":[{"userid":"a","name":"甲","title":"研发"}],"has_more":true,"next_cursor":2}}`
			} else {
				reply = `{"errcode":0,"result":{"list":[{"userid":"b","name":"乙"}],"has_more":false}}`
			}
		case "/topapi/v2/user/get":
			reply = `{"errcode":0,"result":{"userid":"extra","name":"丙"}}`
		case "/v1.0/im/sceneGroups/members/batchQuery":
			require.Equal(t, "test", r.Header.Get("x-acs-dingtalk-access-token"))
			if data["nextToken"] == nil {
				reply = `{"success":true,"memberUserIds":["a"],"hasMore":true,"nextToken":"next"}`
			} else {
				reply = `{"success":true,"memberUserIds":["b"],"hasMore":false}`
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			w.WriteHeader(404)
		}
		_, _ = w.Write([]byte(reply))
	}))
	defer server.Close()
	c := &DirectoryClient{token: func(context.Context) (string, error) { return "test", nil }, client: server.Client(), legacy: server.URL, modern: server.URL}
	org, err := c.ReadOrganization(t.Context())
	require.NoError(t, err)
	require.True(t, org.FullScope)
	require.Len(t, org.People, 3)
	for _, p := range org.People {
		if p.StaffID == "a" {
			require.Equal(t, []string{"研发部"}, p.Departments)
			require.Equal(t, "研发", p.Title)
		}
	}
	members, err := c.ReadGroup(t.Context(), "room")
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b"}, members)
}

func TestDirectoryClientPermissionAndUnsupportedGroup(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/scopes":
			_, _ = w.Write([]byte(`{"errcode":0,"auth_org_scopes":{"authed_dept":[1]}}`))
		case "/topapi/v2/department/listsub":
			_, _ = w.Write([]byte(`{"errcode":88,"sub_code":"60011","errmsg":"private provider details"}`))
		default:
			var request struct {
				OpenConversationID string `json:"openConversationId"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			w.WriteHeader(400)
			if request.OpenConversationID == "ordinary" {
				_, _ = w.Write([]byte(`{"code":"auth.error","message":"insufficient permissions [or] 参数 coolAppCode 为空; 群模板权限校验不通过"}`))
			} else {
				_, _ = w.Write([]byte(`{"code":"groupPermissionDenied","message":"private provider details"}`))
			}
		}
	}))
	defer server.Close()
	c := &DirectoryClient{token: func(context.Context) (string, error) { return "test", nil }, client: server.Client(), legacy: server.URL, modern: server.URL}
	_, err := c.ReadOrganization(t.Context())
	require.ErrorIs(t, err, roster.DirectoryError("permission_denied"))
	_, err = c.ReadGroup(t.Context(), "room")
	require.ErrorIs(t, err, roster.DirectoryError("group_unsupported"))
	_, err = c.ReadGroup(t.Context(), "ordinary")
	require.ErrorIs(t, err, roster.DirectoryError("group_unsupported"))
}
