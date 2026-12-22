package roster_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
)

func TestPublicationLoadHistory(t *testing.T) {
	db, r := api(t)
	roster.RegisterPublication(r.Group(""), db)
	ctx := t.Context()
	require.NoError(t, db.Exec("UPDATE im_channels SET enabled=true WHERE id='c'").Error)
	get := func() string {
		req := httptest.NewRequest("GET", "/publication?channel_id=c", nil)
		x := context.WithValue(ctx, types.TenantIDContextKey, uint64(1))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(context.WithValue(x, types.TenantRoleContextKey, types.TenantRoleAdmin)))
		require.Equal(t, 200, w.Code)
		var data struct {
			Data struct{ History json.RawMessage }
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &data))
		return string(data.Data.History)
	}
	require.JSONEq(t, `{"state":"empty","loads":[]}`, get())
	p, err := publication.Load(ctx, db, 1, "D")
	require.NoError(t, err)
	h := &roster.LoadRecorder{DB: db, Tenant: 1, Channel: "c", Revision: 1, Connection: 1,
		Guidance: "guidance-v144", Bridge: strings.Repeat("b", 64), Snapshot: strings.Repeat("d", 64)}
	write := func(model string, direct bool) { require.NoError(t, h.Record(ctx, p.ID, p.Engine, model, direct)) }
	write("MiniMax-M3.1-Flash", false)
	write("MiniMax-M3.1-Flash", false)
	one := get()
	require.Contains(t, one, `"current":true`)
	require.Contains(t, one, `"documents":0`)
	require.NotContains(t, one, "changes")
	require.Equal(t, 1, strings.Count(one, "loaded_at"))
	require.NotContains(t, one, p.ID)
	require.NotContains(t, one, h.Bridge)
	require.NotContains(t, one, "manifest")
	require.Equal(t, one, get(), "viewing the history must not modify it")
	write("qwen3:4b-instruct", true)
	two := get()
	require.Equal(t, 2, strings.Count(two, "loaded_at"))
	require.Less(t, strings.Index(two, "qwen3"), strings.Index(two, "MiniMax"))
	require.Contains(t, two, `"direct_images":true`)
	require.Contains(t, two, `"originals":0`)
	require.Contains(t, two, `"reviews":0`)
	require.NoError(t, db.Exec("UPDATE im_channels SET connection_epoch=2 WHERE id='c'").Error)
	require.Error(t, h.Record(ctx, p.ID, p.Engine, "stale", false))
	require.Equal(t, two, get())
	h = &roster.LoadRecorder{DB: db, Tenant: 1, Channel: "c", Revision: 1, Connection: 2, Guidance: h.Guidance, Bridge: h.Bridge}
	p.ID = strings.Repeat("a", 64)
	write("qwen3:4b-instruct", true)
	require.Contains(t, get(), `"current":false`)
	for i := range 24 {
		write("model", i%2 == 0)
	}
	require.Equal(t, 20, strings.Count(get(), "loaded_at"))
	require.NotContains(t, get(), "MiniMax")
	require.Error(t, h.Record(ctx, p.ID, p.Engine, "sk-private", false))
	require.Error(t, h.Record(ctx, p.ID, p.Engine, "https://private", false))
	require.NoError(t, db.Exec("UPDATE support_publication_loads SET manifest='private' WHERE id=(SELECT min(id) FROM support_publication_loads)").Error)
	require.JSONEq(t, `{"state":"unavailable","loads":[]}`, get())
	require.NoError(t, db.Exec("UPDATE im_channels SET binding_revision=2 WHERE id='c'").Error)
	require.JSONEq(t, `{"state":"empty","loads":[]}`, get())
	require.Error(t, h.Record(ctx, p.ID, p.Engine, "old-binding", false))
	require.NoError(t, db.Exec("DROP TABLE support_publication_loads").Error)
	require.JSONEq(t, `{"state":"unavailable","loads":[]}`, get())
}
