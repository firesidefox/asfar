package dingtalk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/stretchr/testify/require"
)

func TestDirectoryClientOrganizationPagination(t *testing.T) {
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
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			w.WriteHeader(404)
		}
		_, _ = w.Write([]byte(reply))
	}))
	defer server.Close()
	c := &DirectoryClient{token: func(context.Context) (string, error) { return "test", nil }, client: server.Client(), legacy: server.URL}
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
}

func TestDirectoryClientPermissionDenied(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/scopes":
			_, _ = w.Write([]byte(`{"errcode":0,"auth_org_scopes":{"authed_dept":[1]}}`))
		case "/topapi/v2/department/listsub":
			_, _ = w.Write([]byte(`{"errcode":88,"sub_code":"60011","errmsg":"private provider details"}`))
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	c := &DirectoryClient{token: func(context.Context) (string, error) { return "test", nil }, client: server.Client(), legacy: server.URL}
	_, err := c.ReadOrganization(t.Context())
	require.ErrorIs(t, err, roster.DirectoryError("permission_denied"))
}
