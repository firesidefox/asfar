package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/firesidefox/asfar/internal/utils"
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
	require.Contains(t, archived["product_ids"], "nsag")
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

func TestTicketDeliveryActionsAreScopedToTheTicket(t *testing.T) {
	p := operationPilot(t)
	seedAttempt(t, p, "unknown", "receipt_unknown")
	db := p.c.DB
	require.NoError(t, db.Exec("UPDATE support_turns SET ticket_id=id WHERE id='turn'").Error)
	require.NoError(t, db.Exec("UPDATE support_delivery_tasks SET kind='reply' WHERE id='event'").Error)
	a.RegisterTickets(p.r.Group("/support"), db, p.c.Key)
	path := "/tickets/turn?channel_id=channel"
	var detail struct {
		DeliveryAttention bool `json:"delivery_attention"`
		Deliveries        []struct {
			ID           string `json:"id"`
			Status       string `json:"status"`
			CanReconcile bool   `json:"can_reconcile"`
			CanRetry     bool   `json:"can_retry"`
		} `json:"deliveries"`
	}
	raw := p.call(t, "GET", path, nil, 200)
	require.NotContains(t, string(raw), "hidden-message")
	require.NoError(t, json.Unmarshal(raw, &detail))
	require.True(t, detail.DeliveryAttention)
	require.Len(t, detail.Deliveries, 1)
	require.Equal(t, "event", detail.Deliveries[0].ID)
	require.True(t, detail.Deliveries[0].CanReconcile)
	require.False(t, detail.Deliveries[0].CanRetry)
	p.call(t, "POST", actionPath, action("retry"), 409)
	p.call(t, "POST", actionPath, action("failed"), 200)
	require.NoError(t, json.Unmarshal(p.call(t, "GET", path, nil, 200), &detail))
	require.Equal(t, "review_failed", detail.Deliveries[0].Status)
	require.False(t, detail.Deliveries[0].CanRetry)
	// The worker applies the reviewed outcome before a resend becomes eligible.
	require.NoError(t, db.Exec("UPDATE support_delivery_tasks SET status='failed' WHERE id='event'").Error)
	require.NoError(t, json.Unmarshal(p.call(t, "GET", path, nil, 200), &detail))
	require.True(t, detail.Deliveries[0].CanRetry)
	p.call(t, "POST", actionPath, action("retry"), 200)
	require.NoError(t, json.Unmarshal(p.call(t, "GET", path, nil, 200), &detail))
	require.Equal(t, "pending", detail.Deliveries[0].Status)
	require.False(t, detail.DeliveryAttention)
}

func TestTicketSenderMatchesOrganizationDirectory(t *testing.T) {
	p := operationPilot(t)
	p.c.ArchiveKey = bytes.Repeat([]byte{5}, 32)
	require.NoError(t, p.c.DB.Exec(`UPDATE support_directory_sync SET snapshot_json=?
 WHERE tenant_id=1 AND channel_id='channel' AND bot_identity='dingtalk:bot'`, `{"organization":{"status":"ready","synced_ms":10,"people":[{"staff_id":"questioner","name":"真实姓名","departments":["实施部"]}]},"groups":{"room":{"status":"ready","member_ids":[]}}}`).Error)
	s := open(t, p.c)
	a.RegisterTickets(p.r.Group("/support"), p.c.DB, p.c.ArchiveKey)
	for _, item := range []struct{ id, staff, sender, want string }{
		{"known", "questioner", "群昵称", "真实姓名"},
		{"unknown", "another", "未匹配姓名", "未匹配姓名"},
	} {
		m := message(item.id, ingress.UserIdentity(p.c.CorpID, item.staff), "NSAG 登录问题", p.now.UnixMilli())
		m.SenderName = item.sender
		id := receive(t, s, m).TurnID
		detail := string(p.call(t, "GET", "/tickets/"+id+"?channel_id=channel", nil, 200))
		require.Contains(t, detail, `"sender_name":"`+item.want+`"`)
		if item.id == "known" {
			require.Contains(t, detail, `"sender_departments":["实施部"]`)
		} else {
			require.NotContains(t, detail, "sender_departments")
		}
	}
}

func TestBackfillTicketSendersPreservesHistoryAndSkipsActiveTurns(t *testing.T) {
	p := operationPilot(t)
	p.c.ArchiveKey = bytes.Repeat([]byte{5}, 32)
	db := p.c.DB
	s := open(t, p.c)
	archive := func(id string) string {
		t.Helper()
		var cipher string
		require.NoError(t, db.Table("support_turns").Where("id=?", id).Pluck("archive_input_cipher", &cipher).Error)
		return cipher
	}
	create := func(id, staff, state string) string {
		t.Helper()
		m := message(id, ingress.UserIdentity(p.c.CorpID, staff), "NSAG 登录问题", p.now.UnixMilli())
		m.SenderName = "群昵称"
		tid := receive(t, s, m).TurnID
		require.NoError(t, db.Exec("UPDATE support_turns SET status=? WHERE id=?", state, tid).Error)
		return tid
	}
	known := create("known", "questioner", "sent")
	unknown := create("unknown", "other", "sent")
	active := create("active", "questioner", "queued")
	unknownCipher, activeCipher := archive(unknown), archive(active)
	plain, err := utils.DecryptAESGCM(archive(known), p.c.ArchiveKey)
	require.NoError(t, err)
	var original map[string]any
	require.NoError(t, json.Unmarshal([]byte(plain), &original))
	original["product_ids"] = []any{"nsag"}
	original["related_messages"] = []any{map[string]any{"source_message_id": "quote", "sender_name": "研发同事", "text": "群内回复"}}
	original["import_extra"] = map[string]any{"source": "historical import"}
	raw, err := json.Marshal(original)
	require.NoError(t, err)
	cipher, err := utils.EncryptAESGCMAlways(string(raw), p.c.ArchiveKey)
	require.NoError(t, err)
	require.NoError(t, db.Exec("UPDATE support_turns SET archive_input_cipher=? WHERE id=?", cipher, known).Error)
	require.NoError(t, db.Exec(`UPDATE support_directory_sync SET snapshot_json=?
 WHERE tenant_id=1 AND channel_id='channel' AND bot_identity='dingtalk:bot'`, `{"organization":{"status":"ready","synced_ms":10,"people":[{"staff_id":"questioner","name":"真实姓名","departments":["实施部","交付部"]}]}}`).Error)
	result, err := a.BackfillTicketSenders(t.Context(), db, p.c.Binding, p.c.CorpID, p.c.ArchiveKey)
	require.NoError(t, err)
	require.Equal(t, a.TicketSenderBackfill{Tickets: 3, MatchedTickets: 1, Turns: 3, MatchedTurns: 1, UpdatedTurns: 1, UnmatchedTurns: 1, SkippedTurns: 1}, result)
	updatedCipher := archive(known)
	plain, err = utils.DecryptAESGCM(updatedCipher, p.c.ArchiveKey)
	require.NoError(t, err)
	var updated map[string]any
	require.NoError(t, json.Unmarshal([]byte(plain), &updated))
	original["sender_name"] = "真实姓名"
	original["sender_departments"] = []any{"实施部", "交付部"}
	require.Equal(t, original, updated)
	require.Equal(t, unknownCipher, archive(unknown))
	require.Equal(t, activeCipher, archive(active))
	a.RegisterTickets(p.r.Group("/support"), db, p.c.ArchiveKey)
	for _, path := range []string{"/tickets?channel_id=channel", "/tickets/" + known + "?channel_id=channel"} {
		data := string(p.call(t, "GET", path, nil, 200))
		require.Contains(t, data, `"sender_name":"真实姓名"`)
		require.Contains(t, data, `"sender_departments":["实施部","交付部"]`)
	}
	result, err = a.BackfillTicketSenders(t.Context(), db, p.c.Binding, p.c.CorpID, p.c.ArchiveKey)
	require.NoError(t, err)
	require.Zero(t, result.UpdatedTurns)
	require.Equal(t, updatedCipher, archive(known))
}

func TestTicketSearchFiltersWholeHistoryBeforePagination(t *testing.T) {
	p := newPilot(t)
	a.RegisterTickets(p.r.Group("/support"), p.c.DB, p.c.Key)
	db := p.c.DB
	require.NoError(t, db.Exec(`INSERT INTO support_session_state(id,tenant_id,platform,channel_id,chat_id,user_id,agent_id) VALUES
 ('state-a',1,'dingtalk','channel','room-a','alice','agent'),('state-b',1,'dingtalk','channel','room-b','bob','agent')`).Error)
	zone := time.FixedZone("Shanghai", 8*60*60)
	first := time.Date(2026, 12, 17, 23, 59, 0, 0, zone).UnixMilli()
	second := time.Date(2026, 12, 18, 0, 0, 0, 0, zone).UnixMilli()
	seal := func(value any) string {
		data, err := json.Marshal(value)
		require.NoError(t, err)
		cipher, err := utils.EncryptAESGCMAlways(string(data), p.c.Key)
		require.NoError(t, err)
		return cipher
	}
	insert := func(id, ticket, state, room string, seq int, ms int64, input map[string]any) {
		t.Helper()
		require.NoError(t, db.Exec(`INSERT INTO support_turns(id,tenant_id,platform,channel_id,chat_id,source_message_id,source_created_at,bot_identity,binding_revision,state_id,session_epoch,seq,kind,status,created_ms,ticket_id,archive_input_cipher)
 VALUES (?,1,'dingtalk','channel',?,?,?,'dingtalk:bot',1,?,1,?,'question','sent',?,?,?)`, id, room, "msg-"+id, ms, state, seq, ms, ticket, seal(input)).Error)
	}
	insert("old", "old", "state-a", "room-a", 1, first, map[string]any{"sender_name": "张三", "group_name": "实施群", "text": "NSAG 登录失败"})
	insert("follow", "old", "state-a", "room-a", 2, first+1000, map[string]any{"text": "补充现场版本", "sender_departments": []string{"实施部"}, "related_messages": []map[string]any{{"source_message_id": "quote", "sender_name": "研发", "text": "研判结果唯一标记", "created_ms": first + 2000}}})
	require.NoError(t, db.Exec(`INSERT INTO support_delivery_tasks(id,turn_id,kind,target,status,attempt_no) VALUES ('event','follow','escalation','nsag','sent',1)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO support_delivery_tasks(id,turn_id,kind,target,status,attempt_no,reason) VALUES ('ordinary-unknown','follow','reply','ordinary','unknown',1,'receipt_unknown')`).Error)
	reply, err := utils.EncryptAESGCMAlways("TLS Handshake 检查结果", p.c.Key)
	require.NoError(t, err)
	require.NoError(t, db.Exec(`INSERT INTO support_delivery_attempts(task_id,attempt_no,decision_revision,status,started_ms,archive_reply_cipher) VALUES ('event',1,1,'sent',1,?)`, reply).Error)
	for i := 1; i <= 22; i++ {
		id := fmt.Sprintf("new-%02d", i)
		input := map[string]any{"sender_name": "李四", "sender_departments": []string{"交付部"}, "group_name": "其他群", "text": "其他问题", "product_ids": []string{"aisg"}}
		if i == 2 {
			input["sender_departments"] = []string{"交付部", "研发部"}
		}
		if i == 1 || i == 3 {
			delete(input, "product_ids")
		}
		insert(id, id, "state-b", "room-b", i, second+int64(i), input)
	}
	// Older tickets can have only the original answer's verified citation.
	require.NoError(t, db.Exec(`INSERT INTO support_delivery_tasks(id,turn_id,kind,target,status,attempt_no) VALUES ('citation','new-03','reply','ordinary','sent',1)`).Error)
	citation, err := utils.EncryptAESGCMAlways("请核查菜单。\n来源 NSAG · 版本手册", p.c.Key)
	require.NoError(t, err)
	require.NoError(t, db.Exec(`INSERT INTO support_delivery_attempts(task_id,attempt_no,decision_revision,status,started_ms,archive_reply_cipher) VALUES ('citation',1,1,'sent',1,?)`, citation).Error)
	require.NoError(t, db.Exec(`INSERT INTO support_ticket_resolutions(tenant_id,channel_id,ticket_id,resolved_ms,actor) VALUES(1,'channel','new-02',?,'admin')`, second).Error)
	query := func(values string) map[string]any {
		t.Helper()
		var data map[string]any
		require.NoError(t, json.Unmarshal(p.call(t, "GET", "/tickets?channel_id=channel"+values, nil, 200), &data))
		return data
	}
	firstPage := query("")
	require.EqualValues(t, 23, firstPage["total"])
	require.Len(t, firstPage["items"], 20)
	options := firstPage["options"].(map[string]any)
	require.Len(t, options["departments"], 3)
	for _, raw := range options["senders"].([]any) {
		sender := raw.(map[string]any)
		if sender["id"] == "alice" {
			require.Equal(t, []any{"实施部"}, sender["departments"])
		} else {
			require.ElementsMatch(t, []any{"交付部", "研发部"}, sender["departments"])
		}
	}
	for _, row := range firstPage["items"].([]any) {
		require.NotEqual(t, "old", row.(map[string]any)["id"])
	}
	criteria := []string{"&q=补充现场版本", "&q=tls+研判结果唯一标记", "&q=登录失败", "&user_id=alice&department=实施部&chat_id=room-a&product_id=nsag&start_date=2026-12-17&end_date=2026-12-17&transfer_status=sent&resolution_status=open&q=TLS", "&start_date=2026-12-17&end_date=2026-12-17", "&department=实施部", "&department=实施部&user_id=alice"}
	for _, criteria := range criteria {
		result := query(criteria)
		require.EqualValues(t, 1, result["total"], criteria)
		row := result["items"].([]any)[0].(map[string]any)
		require.Equal(t, "old", row["id"])
		require.Equal(t, []any{"实施部"}, row["sender_departments"])
		require.Contains(t, row["product_ids"], "nsag")
		require.Len(t, result["options"].(map[string]any)["senders"], 2)
	}
	require.EqualValues(t, 0, query("&department=实施部&user_id=bob")["total"])
	attention := query("&delivery_status=attention&department=实施部&user_id=alice")
	require.EqualValues(t, 1, attention["total"])
	require.Equal(t, "old", attention["items"].([]any)[0].(map[string]any)["id"])
	require.Equal(t, true, attention["items"].([]any)[0].(map[string]any)["delivery_attention"])
	require.EqualValues(t, 0, query("&delivery_status=attention&user_id=bob")["total"])
	var oldDetail struct {
		Deliveries []struct {
			ID string `json:"id"`
		} `json:"deliveries"`
	}
	require.NoError(t, json.Unmarshal(p.call(t, "GET", "/tickets/old?channel_id=channel", nil, 200), &oldDetail))
	require.Len(t, oldDetail.Deliveries, 2)
	require.Equal(t, "event", oldDetail.Deliveries[0].ID)
	require.Equal(t, "ordinary-unknown", oldDetail.Deliveries[1].ID)
	secondPage := query("&department=交付部&user_id=bob&page=2")
	require.EqualValues(t, 22, secondPage["total"])
	require.Len(t, secondPage["items"], 2)
	secondary := query("&department=研发部&user_id=bob")
	require.EqualValues(t, 1, secondary["total"])
	require.Equal(t, "new-02", secondary["items"].([]any)[0].(map[string]any)["id"])
	matched := query("&q=tls+研判结果唯一标记")["items"].([]any)[0].(map[string]any)
	require.EqualValues(t, 2, matched["search_hit_count"])
	hits := matched["search_hits"].([]any)
	require.Len(t, hits, 2)
	replyHit := hits[0].(map[string]any)
	require.Equal(t, "reply", replyHit["kind"])
	require.Equal(t, "follow", replyHit["turn_id"])
	require.Equal(t, "event", replyHit["task_id"])
	require.EqualValues(t, 1, replyHit["attempt_no"])
	require.Contains(t, replyHit["excerpt"], "TLS Handshake")
	groupHit := hits[1].(map[string]any)
	require.Equal(t, "group_reply", groupHit["kind"])
	require.Equal(t, "quote", groupHit["source_message_id"])
	require.Contains(t, groupHit["excerpt"], "研判结果唯一标记")
	question := query("&q=登录失败")["items"].([]any)[0].(map[string]any)["search_hits"].([]any)[0].(map[string]any)
	require.Equal(t, "question", question["kind"])
	require.Equal(t, "old", question["turn_id"])
	require.Contains(t, question["excerpt"], "NSAG 登录失败")
	byID := query("&q=new-02")["items"].([]any)[0].(map[string]any)
	require.Equal(t, "new-02", byID["id"])
	require.NotContains(t, byID, "search_hits")
	require.EqualValues(t, 1, query("&resolution_status=resolved")["total"])
	require.EqualValues(t, 1, query("&product_id=__unknown__")["total"])
	require.EqualValues(t, 2, query("&product_id=nsag")["total"])
	require.EqualValues(t, 22, query("&start_date=2026-12-18&end_date=2026-12-18")["total"])
	for _, invalid := range []string{"&start_date=invalid", "&start_date=2026-12-19&end_date=2026-12-18", "&transfer_status=bad", "&delivery_status=bad"} {
		p.call(t, "GET", "/tickets?channel_id=channel"+invalid, nil, 400)
	}
	// Search cannot retrieve another tenant's archive even with a known keyword.
	request := httptest.NewRequest("GET", "/support/tickets?channel_id=channel&q=TLS", nil)
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, uint64(2))
	w := httptest.NewRecorder()
	p.r.ServeHTTP(w, request.WithContext(ctx))
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"total":0`)
	require.NotContains(t, w.Body.String(), "张三")
}
