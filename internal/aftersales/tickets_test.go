package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/utils"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTicketArchiveRetainsDeliveredConversationAndScreenshots(t *testing.T) {
	c := setup(t)
	c.ArchiveKey = bytes.Repeat([]byte{4}, 32)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	image := pngData(t, 42)
	downloads := 0
	c.Image = func(context.Context, string) ([]byte, error) { downloads++; return image, nil }
	c.ImageOCR = func(context.Context, []byte) (string, error) { return "截图显示异常", nil }
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if strings.Contains(in.Prompt, "7.0.29.2") {
			return ask("fault_time", "何时发生？"), nil
		}
		return ask("version", "请补充完整版本。"), nil
	})
	s := open(t, c)
	first := message("begin", "alice", "NSAG 找不到诊断入口。", 900)
	first.SenderName, first.GroupName = "张三", "实施支持群"
	first.Images = []ingress.Image{{Number: 1, Code: "download-secret"}}
	first.Webhook = "private-webhook"
	id := receive(t, s, first).TurnID
	require.True(t, receive(t, s, first).Duplicate)
	process(t, s)
	deliver(t, s, "sent")
	second := message("follow", "alice", "7.0.29.2", 1100)
	second.SenderName = "张三"
	receive(t, s, second)
	process(t, s)
	deliver(t, s, "sent")
	require.Equal(t, 1, downloads)
	// Clear only the runtime conversation, preserving business history.
	receive(t, s, message("clear", "alice", "/clear", 1200))
	var transient int64
	require.NoError(t, c.DB.Table("support_turns").Where("kind='question' AND (input_cipher<>'' OR result_cipher<>'')").Count(&transient).Error)
	require.Zero(t, transient)

	r := gin.New()
	a.RegisterTickets(r.Group("/support"), c.DB, c.ArchiveKey)
	call := func(tenant uint64, method, path, payload string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/support"+path, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		ctx := context.WithValue(t.Context(), types.TenantIDContextKey, tenant)
		ctx = context.WithValue(ctx, types.UserIDContextKey, "admin")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(ctx))
		require.Equal(t, status, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		return w
	}
	path := "/tickets/" + id + "?channel_id=channel"
	var list struct {
		Data struct {
			Total int
			Items []struct {
				ID, Question string
				TurnCount    int `json:"turn_count"`
			}
		}
	}
	require.NoError(t, json.Unmarshal(call(1, "GET", "/tickets?channel_id=channel", "", 200).Body.Bytes(), &list))
	require.Equal(t, 1, list.Data.Total)
	require.Len(t, list.Data.Items, 1)
	require.Equal(t, id, list.Data.Items[0].ID)
	require.Equal(t, 2, list.Data.Items[0].TurnCount)
	require.Equal(t, first.Text, list.Data.Items[0].Question)
	detail := call(1, "GET", path, "", 200).Body.String()
	require.Contains(t, detail, "张三")
	require.Contains(t, detail, "实施支持群")
	require.Contains(t, detail, "7.0.29.2")
	require.Contains(t, detail, "完整版本")
	require.Contains(t, detail, `"images":[1]`)
	require.NotContains(t, detail, "private-webhook")
	require.NotContains(t, detail, "download-secret")
	imgPath := "/tickets/" + id + "/turns/" + id + "/images/1?channel_id=channel"
	w := call(1, "GET", imgPath, "", 200)
	require.Equal(t, "image/png", w.Header().Get("Content-Type"))
	require.Equal(t, image, w.Body.Bytes())
	call(2, "GET", path, "", 404)
	call(2, "GET", imgPath, "", 404)
	call(1, "GET", "/tickets/"+id+"?channel_id=other", "", 404)
	call(2, "POST", "/tickets/"+id+"/resolution?channel_id=channel", `{"resolved":true}`, 404)
	call(1, "POST", "/tickets/"+id+"/resolution?channel_id=channel", `{"resolved":true}`, 200)
	require.Contains(t, call(1, "GET", path, "", 200).Body.String(), `"resolved_by":"admin"`)
	call(1, "POST", "/tickets/"+id+"/resolution?channel_id=channel", `{"resolved":false}`, 200)
	require.Contains(t, call(1, "GET", path, "", 200).Body.String(), `"resolved_ms":0`)
	var cipher string
	require.NoError(t, c.DB.Table("support_turns").Where("id=?", id).Pluck("archive_input_cipher", &cipher).Error)
	require.NotContains(t, cipher, "张三")
	require.Contains(t, cipher, "enc:v1:")
	// A history import can attach a group member's direct quote without
	// creating a bot turn or a delivery attempt.
	plain, err := utils.DecryptAESGCM(cipher, c.ArchiveKey)
	require.NoError(t, err)
	var archived map[string]any
	require.NoError(t, json.Unmarshal([]byte(plain), &archived))
	archived["related_messages"] = []map[string]any{{"source_message_id": "quote", "sender_name": "研发同事", "text": "已确认原问题", "created_ms": 1300}}
	value, err := json.Marshal(archived)
	require.NoError(t, err)
	cipher, err = utils.EncryptAESGCMAlways(string(value), c.ArchiveKey)
	require.NoError(t, err)
	require.NoError(t, c.DB.Exec("UPDATE support_turns SET archive_input_cipher=? WHERE id=?", cipher, id).Error)
	require.Contains(t, call(1, "GET", path, "", 200).Body.String(), `"related_messages":[{"source_message_id":"quote","sender_name":"研发同事","text":"已确认原问题","created_ms":1300}]`)
}

func TestTicketTransferStatusTracksExistingResolution(t *testing.T) {
	p := operationPilot(t)
	seedAttempt(t, p, "sent", "")
	require.NoError(t, p.c.DB.Exec("UPDATE support_turns SET ticket_id=id WHERE id='turn'").Error)
	a.RegisterTickets(p.r.Group("/support"), p.c.DB, p.c.Key)
	path := "/tickets/turn?channel_id=channel"
	first := string(p.call(t, "GET", path, nil, 200))
	require.Contains(t, first, `"transfer_status":"sent"`)
	require.Contains(t, first, `"available":false`)
	require.Contains(t, first, `"resolved_ms":0`)
	p.call(t, "POST", actionPath, action("resolve"), 200)
	resolved := string(p.call(t, "GET", path, nil, 200))
	require.Contains(t, resolved, `"transfer_status":"resolved"`)
	var data struct {
		ResolvedMS int64 `json:"resolved_ms"`
	}
	require.NoError(t, json.Unmarshal([]byte(resolved), &data))
	require.Positive(t, data.ResolvedMS)
	p.call(t, "POST", "/tickets/turn/resolution?channel_id=channel", map[string]any{"resolved": false}, 200)
	require.Contains(t, string(p.call(t, "GET", path, nil, 200)), `"resolved_ms":0`)
}
