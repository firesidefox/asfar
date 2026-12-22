package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
)

func operationPilot(t *testing.T) *pilot {
	t.Helper()
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a", "b"}})
	return p
}

// Seed queued and finished attempts, as on a fresh API process pointed at
// the worker's database. All assertions go through the admin HTTP routes.
func seedAttempt(t *testing.T, p *pilot, status, why string) {
	t.Helper()
	db := p.c.DB
	require.NoError(t, db.Exec(`INSERT INTO support_session_state(id,tenant_id,platform,channel_id,chat_id,user_id,agent_id)
 VALUES('state',1,'dingtalk','channel','room','questioner','agent')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO support_turns(id,tenant_id,platform,channel_id,chat_id,source_message_id,source_created_at,bot_identity,binding_revision,state_id,session_epoch,seq,kind,status,input_cipher,result_cipher,created_ms,execution_epoch)
 VALUES ('turn',1,'dingtalk','channel','room','msg',1,'dingtalk:bot',1,'state',1,1,'question',?,'hidden-message','hidden-body',100,1)`, status).Error)
	require.NoError(t, db.Exec(`INSERT INTO support_delivery_tasks(id,turn_id,kind,target,status,attempt_no,business_date,staff_json,reason)
 VALUES('event','turn','escalation','nsag',?,2,'2026-12-17','["a","b"]',?),
 ('control','turn','control','ordinary','sent',1,'','','')`, status, why).Error)
	require.NoError(t, db.Exec(`INSERT INTO support_matters(id,event_id,case_id,object_ref,execution_epoch,status,request_cipher)
 VALUES('yes','event','case','primary',1,?,'secret-input'),
 ('no','event','case','standby',1,'cancelled','secret-input')`, status).Error)
}

func deliveries(t *testing.T, p *pilot) map[string]any {
	t.Helper()
	raw := p.call(t, "GET", "/deliveries?channel_id=channel", nil, 200)
	require.NotContains(t, string(raw), "hidden")
	require.NotContains(t, string(raw), "secret")
	require.NotContains(t, string(raw), "questioner")
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(raw, &rows))
	require.Len(t, rows, 1, string(raw))
	return rows[0]
}

func action(name string) map[string]any {
	return map[string]any{"channel_id": "channel", "action": name, "attempt_no": 2, "reason": "已核对原群和渠道记录"}
}

const actionPath = "/deliveries/event/action"

func TestUnknownDeliveryRequiresReviewBeforeRetry(t *testing.T) {
	p := operationPilot(t)
	seedAttempt(t, p, "unknown", "timeout")
	row := deliveries(t, p)
	require.Equal(t, "event", row["id"])
	require.Equal(t, "event", row["event_id"])
	require.Equal(t, "nsag", row["product_id"])
	require.Equal(t, "2026-12-17", row["date"])
	require.Equal(t, []any{"a", "b"}, row["staff_ids"])
	require.EqualValues(t, 1, row["confirmed"])
	require.EqualValues(t, 1, row["cancelled"])
	require.Equal(t, true, row["can_reconcile"])
	require.Equal(t, false, row["can_retry"])
	p.call(t, "POST", actionPath, action("retry"), 409)
	p.call(t, "POST", actionPath, action("resolve"), 409)
	p.call(t, "POST", actionPath, action("sent"), 200)
	p.call(t, "POST", actionPath, action("failed"), 409)
	require.Equal(t, "review_sent", deliveries(t, p)["status"])
}

func TestLateAcceptanceCannotBecomeARetry(t *testing.T) {
	for _, s := range []struct {
		status, late, deny, allow string
		lateNo                    int
	}{
		{"unknown", "sent", "failed", "sent", 2},
		{"unknown", "failed", "sent", "failed", 2},
		{"failed", "sent", "retry", "", 1},
	} {
		t.Run(s.status+"_"+s.late, func(t *testing.T) {
			p := operationPilot(t)
			seedAttempt(t, p, s.status, "receipt_unknown")
			require.NoError(t, p.c.DB.Exec(`INSERT INTO support_delivery_attempts(task_id,attempt_no,decision_revision,status,started_ms,late_status)
    VALUES('event',?,1,?,1,?)`, s.lateNo, s.status, s.late).Error)
			require.Equal(t, false, deliveries(t, p)["can_retry"])
			p.call(t, "POST", actionPath, action(s.deny), 409)
			if s.allow != "" {
				p.call(t, "POST", actionPath, action(s.allow), 200)
			}
		})
	}
}

func TestDeliveryApprovalIsScopedAndAtomic(t *testing.T) {
	p := operationPilot(t)
	seedAttempt(t, p, "failed", "rejected")
	row := deliveries(t, p)
	require.Equal(t, true, row["can_retry"])
	for field, value := range map[string]any{"action": "send_now", "reason": "账号=VerySecret", "attempt_no": nil, "staff_ids": []string{"all"}} {
		bad := action("retry")
		bad[field] = value
		p.call(t, "POST", actionPath, bad, 400)
	}
	bad := action("retry")
	bad["attempt_no"] = 1
	p.call(t, "POST", actionPath, bad, 409)
	bad["channel_id"] = "other"
	p.call(t, "POST", actionPath, bad, 404)
	request := func(tenant uint64, actor string) int {
		b, _ := json.Marshal(action("retry"))
		req := httptest.NewRequest("POST", "/support"+actionPath, bytes.NewReader(b))
		ctx := context.WithValue(req.Context(), types.TenantIDContextKey, tenant)
		ctx = context.WithValue(ctx, types.UserIDContextKey, actor)
		w := httptest.NewRecorder()
		p.r.ServeHTTP(w, req.WithContext(ctx))
		return w.Code
	}
	require.Equal(t, 401, request(1, ""))
	require.Equal(t, 404, request(2, "staff"))
	require.Equal(t, "failed", deliveries(t, p)["status"])
	start := make(chan struct{})
	result := make(chan int, 2)
	for _, operator := range []string{"first", "second"} {
		go func() { <-start; result <- request(1, operator) }()
	}
	close(start)
	require.ElementsMatch(t, []int{200, 409}, []int{<-result, <-result})
	after := deliveries(t, p)
	require.Equal(t, "pending", after["status"])
	require.EqualValues(t, 2, after["attempt_no"])
	require.EqualValues(t, 1, after["cancelled"])
	require.Equal(t, []any{"a", "b"}, after["staff_ids"])
}

func TestDeliveryRetryRequiresLiveDecision(t *testing.T) {
	cases := []struct {
		name, status, reason, change string
		allow                        bool
	}{
		{"unavailable", "blocked", "roster_unavailable", "", true},
		{"too-long", "blocked", "message_limit", "", true},
		{"upload-escalation", "blocked", "image_upload_failed", "", true},
		{"upload-reply", "blocked", "image_upload_failed", "UPDATE support_delivery_tasks SET kind='reply' WHERE id='event'", true},
		{"upload-after-clear", "blocked", "image_upload_failed", "UPDATE support_session_state SET session_epoch=2", false},
		{"upload-previously-accepted", "blocked", "image_upload_failed", "INSERT INTO support_delivery_attempts(task_id,attempt_no,decision_revision,status,started_ms) VALUES('event',1,1,'sent',1)", false},
		{"upload-unknown", "unknown", "image_upload_failed", "", false},
		{"unsupported", "blocked", "image_unsupported", "", false},
		{"withdrawn", "blocked", "publication_changed", "", false},
		{"cancelled", "failed", "rejected", "UPDATE support_turns SET status='cancelled'", false},
		{"cleared", "failed", "rejected", "UPDATE support_session_state SET session_epoch=2", false},
		{"disabled", "failed", "rejected", "UPDATE im_channels SET enabled=false", false},
		{"new-agent", "failed", "rejected", "UPDATE im_channels SET binding_revision=2", false},
		{"invalidated", "failed", "rejected", "UPDATE support_turns SET result_cipher=''", false},
		{"superseded", "failed", "rejected", "UPDATE support_matters SET status='superseded' WHERE id='yes'", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := operationPilot(t)
			seedAttempt(t, p, tc.status, tc.reason)
			if tc.change != "" {
				require.NoError(t, p.c.DB.Exec(tc.change).Error)
			}
			require.Equal(t, tc.allow, deliveries(t, p)["can_retry"])
			if tc.allow {
				p.call(t, "POST", actionPath, action("retry"), 200)
				require.Equal(t, "pending", deliveries(t, p)["status"])
			}
			p.call(t, "POST", actionPath, action("retry"), 409)
		})
	}
}

func TestRetryWithRosterCorrectionKeepsHistoricalRecipients(t *testing.T) {
	p := operationPilot(t)
	s := p.one(t, true)
	require.ElementsMatch(t, []string{"a", "b"}, deliver(t, s, "failed").AtUserIDs)
	require.Empty(t, deliver(t, s, "sent").AtUserIDs) // ordinary fallback
	p.now = p.now.Add(2 * time.Minute)                // after midnight, no shifts for today
	p.roster(t, map[string][]string{"nsag": {"c", "d"}})
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(p.call(t, "GET", "/deliveries?channel_id=channel", nil, 200), &rows))
	var id string
	for _, row := range rows {
		if row["kind"] == "escalation" {
			id = row["id"].(string)
		}
	}
	require.NotEmpty(t, id)
	req := action("retry")
	req["attempt_no"], req["refresh_roster"] = 1, true
	p.call(t, "POST", "/deliveries/"+id+"/action", req, 200)
	require.ElementsMatch(t, []string{"c", "d"}, deliver(t, s, "sent").AtUserIDs)
	var audit, previous string
	require.NoError(t, p.c.DB.Table("support_delivery_actions").Where("task_id=?", id).Pluck("action", &audit).Error)
	require.Equal(t, "retry_roster", audit)
	require.NoError(t, p.c.DB.Table("support_delivery_attempts").Where("task_id=? AND attempt_no=1", id).Pluck("staff_json", &previous).Error)
	require.JSONEq(t, `["a","b"]`, previous)
	none(t, s)
}

func TestRosterCorrectionOnlyAppliesToAnExistingList(t *testing.T) {
	p := operationPilot(t)
	seedAttempt(t, p, "failed", "rejected")
	req := action("retry")
	req["refresh_roster"] = true
	require.NoError(t, p.c.DB.Exec("UPDATE support_delivery_tasks SET kind='reply' WHERE id='event'").Error)
	p.call(t, "POST", actionPath, req, 409)
	require.NoError(t, p.c.DB.Exec("UPDATE support_delivery_tasks SET kind='escalation', staff_json='' WHERE id='event'").Error)
	p.call(t, "POST", actionPath, req, 409)
	req["action"] = "sent"
	p.call(t, "POST", actionPath, req, 400)
}

func TestAuditAfterClearDoesNotPermitResending(t *testing.T) {
	p := operationPilot(t)
	seedAttempt(t, p, "unknown", "receipt_unknown")
	require.NoError(t, p.c.DB.Exec("UPDATE support_session_state SET session_epoch=2").Error)
	require.NoError(t, p.c.DB.Exec("UPDATE support_turns SET input_cipher='',result_cipher=''").Error)
	require.Equal(t, true, deliveries(t, p)["can_reconcile"])
	p.call(t, "POST", actionPath, action("failed"), 200)
	require.Equal(t, "review_failed", deliveries(t, p)["status"])
	p.call(t, "POST", actionPath, action("retry"), 409)
}

func TestUnconfiguredGroupCanReviewOnlyReplies(t *testing.T) {
	for _, tc := range []struct {
		kind, status, command, flag string
		want                        int
	}{
		{"reply", "unknown", "sent", "can_reconcile", 200},
		{"reply", "failed", "retry", "can_retry", 200},
		{"escalation", "failed", "retry", "can_retry", 409},
	} {
		t.Run(tc.kind+"_"+tc.command, func(t *testing.T) {
			p := newPilot(t)
			seedAttempt(t, p, tc.status, "receipt_unknown")
			require.NoError(t, p.c.DB.Exec("UPDATE support_delivery_tasks SET kind=? WHERE id='event'", tc.kind).Error)
			require.Equal(t, tc.want == 200, deliveries(t, p)[tc.flag])
			p.call(t, "POST", actionPath, action(tc.command), tc.want)
		})
	}
}

func TestResolveIsSeparateFromReceipt(t *testing.T) {
	p := operationPilot(t)
	seedAttempt(t, p, "sent", "")
	require.Equal(t, true, deliveries(t, p)["can_resolve"])
	note := action("resolve")
	note["reason"] = strings.Repeat("记", 241)
	p.call(t, "POST", actionPath, note, 400)
	p.call(t, "POST", actionPath, action("resolve"), 200)
	p.call(t, "POST", actionPath, action("resolve"), 409)
	after := deliveries(t, p)
	require.Equal(t, "sent", after["status"])
	require.Equal(t, false, after["can_resolve"])
	require.Positive(t, after["resolved_at"])
}

func TestBlockedRegistrationsReopenOnlyAtQueueHead(t *testing.T) {
	for _, later := range []bool{false, true} {
		p := operationPilot(t)
		p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			nsag := register(t, in, "nsag", "")
			register(t, in, "aisg", "")
			return final(t, decision(nsag)), nil
		})
		s := open(t, p.c)
		m := message("first", "alice", "NSAG 7.0.28 与 AISG 3.1.0 登录失败，请转研", 100)
		receive(t, s, m)
		_, err := s.Process(t.Context())
		require.Error(t, err)
		receipt := deliver(t, s, "failed")
		require.Empty(t, receipt.AtUserIDs)
		require.Contains(t, receipt.Text, "尚未通知研发")
		none(t, s)
		if later {
			receive(t, s, message("new", "alice", "CA 证书问题", 200))
		}
		read := func() []map[string]any {
			var rows []map[string]any
			require.NoError(t, json.Unmarshal(p.call(t, "GET", "/deliveries?channel_id=channel", nil, 200), &rows))
			require.Len(t, rows, 2)
			return rows
		}
		rows := read()
		for _, row := range rows {
			require.Equal(t, "registration", row["kind"])
			require.Equal(t, !later, row["can_reopen"])
			require.Equal(t, false, row["can_retry"])
			require.EqualValues(t, 0, row["confirmed"])
		}
		req := action("reopen")
		req["attempt_no"] = 0
		req["decision_revision"] = 77
		path := "/deliveries/" + rows[0]["id"].(string) + "/action"
		p.call(t, "POST", path, req, 409)
		req["decision_revision"] = rows[0]["decision_revision"]
		if later {
			p.call(t, "POST", path, req, 409)
			require.Equal(t, "blocked", receive(t, s, m).Status)
			continue
		}
		p.call(t, "POST", path, req, 200)
		p.call(t, "POST", path, req, 409)
		for _, row := range read() {
			require.Equal(t, "reopened", row["status"])
			require.Equal(t, false, row["can_reopen"])
		}
		require.Equal(t, "queued", receive(t, s, m).Status)
		none(t, s)
	}
}
