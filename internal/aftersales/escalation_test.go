package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type pilot struct {
	c   a.Config
	r   *gin.Engine
	now time.Time
	rev int
}

func newPilot(t *testing.T) *pilot {
	t.Helper()
	p := &pilot{c: setup(t), r: gin.New(), now: time.Date(2026, 12, 17, 15, 59, 59, 0, time.UTC)}
	p.c.Clock = func() time.Time { return p.now }
	p.c.ProductDB = p.c.DB
	p.c.CorpID = "corp"
	g := p.r.Group("/support")
	center.Register(g.Group("/products"), p.c.DB)
	roster.Register(g, p.c.DB)
	a.RegisterDeliveries(g, p.c.DB)
	for _, code := range []string{"NSAG", "AISG", "CA"} {
		p.call(t, "POST", "/products", map[string]any{"name": code, "code": code, "enabled": true}, 200)
	}
	return p
}
func (p *pilot) call(t *testing.T, method, path string, data any, status int) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(data)
	require.NoError(t, err)
	req := httptest.NewRequest(method, "/support"+path, bytes.NewReader(b))
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, uint64(1))
	ctx = context.WithValue(ctx, types.UserIDContextKey, "operator")
	w := httptest.NewRecorder()
	p.r.ServeHTTP(w, req.WithContext(ctx))
	require.Equal(t, status, w.Code, w.Body.String())
	var res struct{ Data json.RawMessage }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	return res.Data
}
func (p *pilot) roster(t *testing.T, schedule map[string][]string) {
	t.Helper()
	people := []string{"a", "b", "c", "d"}
	if p.rev == 0 {
		require.NoError(t, p.c.DB.Exec(`INSERT INTO support_directory_sync(tenant_id,channel_id,bot_identity,snapshot_json)
 VALUES(1,'channel','dingtalk:bot',?)`, `{"organization":{"status":"ready","synced_ms":1,"people":[
 {"staff_id":"a","name":"工程师a"},{"staff_id":"b","name":"工程师b"},{"staff_id":"c","name":"工程师c"},{"staff_id":"d","name":"工程师d"}]}}`).Error)
	}
	shifts := []any{}
	for product, ids := range schedule {
		for _, id := range ids {
			shifts = append(shifts, map[string]any{"product_id": product, "date": "2026-12-17", "staff_id": id})
		}
	}
	p.call(t, "PUT", "/roster", map[string]any{
		"channel_id": "channel", "revision": p.rev, "shifts": shifts,
		"groups": []any{map[string]any{"chat_id": "room", "name": "试点", "enabled": true, "default_products": []string{"nsag"}, "staff_ids": people}}}, 200)
	p.rev++
}
func register(t *testing.T, in codex.Input, product, object string) duty.Registration {
	t.Helper()
	raw := toolResult(t, in, "escalate", map[string]any{"product_id": product, "object_ref": object, "reason": "缺少现场信息", "summary": "登录异常", "pending": []string{"请核实原因"}})
	var r duty.Registration
	require.NoError(t, json.Unmarshal([]byte(raw), &r), raw)
	require.NotEmpty(t, r.MatterRef)
	return r
}
func decision(r duty.Registration) duty.Decision {
	return duty.Decision{ProductID: r.ProductID, EventID: r.EventID, ConfirmRefs: []string{r.MatterRef}, CancelRefs: []string{}, Details: map[string]duty.Detail{r.MatterRef: {Summary: "登录异常 " + r.ObjectRef, Pending: []string{"请检查策略"}, VerificationRefs: []string{}}}, CancelReasons: map[string]string{}}
}
func final(t *testing.T, ds ...duty.Decision) codex.Result {
	res := codex.Result{ThreadID: "thread", AnswerItems: []codex.AnswerItem{}, Escalations: []json.RawMessage{}}
	for _, d := range ds {
		b, err := json.Marshal(d)
		require.NoError(t, err)
		res.Escalations = append(res.Escalations, b)
	}
	return res
}
func none(t *testing.T, s *a.Service) {
	t.Helper()
	ok, err := s.Deliver(t.Context(), func(context.Context, a.Delivery) a.Confirmation { t.Fatal("意外外发"); return a.Confirmation{} })
	require.NoError(t, err)
	require.False(t, ok)
}
func TestT09T10T11T12PersistentEscalation(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a", "b", "c"}, "aisg": {"d"}})
	var s *a.Service
	p.c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		var first [2]duty.Registration
		t.Run("concurrent", func(t *testing.T) {
			for i := range first {
				t.Run("register", func(t *testing.T) {
					t.Parallel()
					first[i] = register(t, in, "nsag", "")
				})
			}
		})
		r := first[0]
		require.Equal(t, r, first[1])
		other := register(t, in, "aisg", "")
		none(t, s)
		return final(t, decision(r), decision(other)), nil
	})
	s = open(t, p.c)
	m := message("m1", "member", "NSAG 7.0.28 和 AISG 3.1.0 登录失败，请分别转研发", p.now.UnixMilli())
	receive(t, s, m)
	require.True(t, receive(t, s, m).Duplicate)
	process(t, s)
	p.now = p.now.Add(2 * time.Minute)
	p.roster(t, map[string][]string{"nsag": {"b", "c", "d"}, "aisg": {"a"}})
	s = open(t, p.c)
	seen := map[string][]string{}
	for i := 0; i < 2; i++ {
		msg := deliver(t, s, "sent")
		require.Equal(t, "room", msg.ChatID)
		seen[msg.ProductID] = msg.AtUserIDs
	}
	require.ElementsMatch(t, []string{"b", "c", "d"}, seen["nsag"])
	require.Equal(t, []string{"a"}, seen["aisg"])
	none(t, s)
}

func TestT55AndT62ExactDecisions(t *testing.T) {
	for _, mode := range []string{"partial", "omit", "forged", "cancel", "timeout", "assertion"} {
		t.Run(mode, func(t *testing.T) {
			p := newPilot(t)
			rejections := verificationLog(&p.c)
			p.roster(t, map[string][]string{"nsag": {"a", "b"}, "ca": {"c"}})
			p.c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
				if mode == "forged" {
					return final(t, decision(duty.Registration{EventID: "fake", MatterRef: "invented", ProductID: "nsag"})), nil
				}
				primary := register(t, in, "nsag", "nsag-1")
				if mode == "timeout" {
					return codex.Result{}, context.DeadlineExceeded
				}
				spare := register(t, in, "nsag", "nsag-2")
				ca := register(t, in, "ca", "ca-1")
				one := decision(spare)
				detail := one.Details[spare.MatterRef]
				detail.Pending = []string{"请确认客户端证书登录是否兼容"}
				if mode == "assertion" {
					detail.Pending[0] += "，已经验证支持"
				}
				one.Details[spare.MatterRef] = detail
				one.CancelRefs = []string{primary.MatterRef}
				one.CancelReasons[primary.MatterRef] = "已经定位"
				if mode == "omit" {
					return final(t, one), nil
				}
				two := duty.Decision{ProductID: "ca", EventID: ca.EventID, CancelRefs: []string{ca.MatterRef}, CancelReasons: map[string]string{ca.MatterRef: "签发端已确认"}, ConfirmRefs: []string{}, Details: map[string]duty.Detail{}}
				if mode == "cancel" {
					one.ConfirmRefs = []string{}
					one.CancelRefs = append(one.CancelRefs, spare.MatterRef)
					one.CancelReasons[spare.MatterRef] = "已解决"
					one.Details = map[string]duty.Detail{}
				}
				return final(t, one, two), nil
			})
			s := open(t, p.c)
			m := message("test", "one", "NSAG 主机 7.0.28，备机 7.0.29.2，CA 5.1.0 登录异常", 10)
			receive(t, s, m)
			if mode == "partial" || mode == "cancel" {
				process(t, s)
				msg := deliver(t, s, "sent")
				require.NotContains(t, msg.Text, "nsag-1")
				require.NotContains(t, msg.Text, "ca-1")
				if mode == "partial" {
					require.Contains(t, msg.Text, "nsag-2")
					require.Contains(t, msg.Text, "是否兼容")
					require.ElementsMatch(t, []string{"a", "b"}, msg.AtUserIDs)
				} else {
					require.Empty(t, msg.AtUserIDs)
					require.Contains(t, msg.Text, "取消")
				}
			} else {
				ok, err := s.Process(t.Context())
				require.True(t, ok)
				require.Error(t, err)
				if mode != "timeout" {
					require.Equal(t, []string{"invalid_decision"}, rejections())
				}
				if mode != "forged" {
					notice := deliver(t, s, "sent")
					require.Empty(t, notice.AtUserIDs)
					require.Empty(t, notice.ProductID)
					require.Contains(t, notice.Text, "尚未通知研发")
					require.NotContains(t, notice.Text, "已经验证支持")
					if mode != "timeout" {
						require.Contains(t, notice.Text, "NSAG")
						require.Contains(t, notice.Text, "CA")
					}
				}
				require.Equal(t, "blocked", receive(t, s, m).Status)
			}
			none(t, s)
		})
	}
}

func TestSingleGroupPilotDoesNotDrainOtherGroups(t *testing.T) {
	p := operationPilot(t)
	original := p.one(t, false)
	next := message("second", "another", "NSAG 排查登录", p.now.UnixMilli()+10)
	receive(t, original, next)
	p.c.OnlyChatID = "isolated"
	pilot := open(t, p.c)
	_, err := pilot.Receive(t.Context(), message("new", "other", "NSAG", p.now.UnixMilli()+20))
	require.ErrorIs(t, err, a.ErrInput)
	did, err := pilot.Process(t.Context())
	require.NoError(t, err)
	require.False(t, did)
	none(t, pilot)
	require.ElementsMatch(t, []string{"a", "b"}, deliver(t, original, "sent").AtUserIDs)
	process(t, original)
}

func TestT17ExpiredGroupReplyCannotBeApprovedForResend(t *testing.T) {
	p := operationPilot(t)
	p.c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		return final(t, decision(register(t, in, "nsag", ""))), nil
	})
	s := open(t, p.c)
	m := message("expire", "one", "NSAG 登录异常，请转研", p.now.UnixMilli())
	m.WebhookExpiry = p.now.Add(time.Minute).UnixMilli()
	receive(t, s, m)
	process(t, s)
	p.now = p.now.Add(2 * time.Minute)
	require.Empty(t, deliver(t, s, "sent").Text)
	row := deliveries(t, p)
	require.Equal(t, "blocked", row["status"])
	require.Equal(t, "expired", row["reason"])
	require.Equal(t, false, row["can_retry"])
	none(t, s)
}

func TestT66LateAcceptanceDuringApprovedRetry(t *testing.T) {
	p := operationPilot(t)
	s := p.one(t, false)
	deliver(t, s, "failed")
	var id string
	require.NoError(t, p.c.DB.Table("support_delivery_tasks").Select("id").Where("kind='escalation'").Scan(&id).Error)
	deliver(t, s, "sent") // independent fallback
	p.call(t, "POST", "/deliveries/"+id+"/action", map[string]any{
		"channel_id": "channel", "attempt_no": 1, "action": "retry", "reason": "已核对失败"}, 200)
	p.c.ValidateDelivery = func(d a.Delivery) error {
		// An earlier receipt arrives after approval but before the second handoff.
		return p.c.DB.Exec("UPDATE support_delivery_attempts SET late_status='sent' WHERE task_id=? AND attempt_no=1", id).Error
	}
	s = open(t, p.c)
	require.Empty(t, deliver(t, s, "sent").Text)
	var reason string
	require.NoError(t, p.c.DB.Table("support_delivery_tasks").Select("reason").Where("id=?", id).Scan(&reason).Error)
	require.Equal(t, "conflicting_receipt", reason)
	none(t, s)
}

func TestT69ProgressNamesProductAndNeverRegistersAgain(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	s := p.one(t, false)
	require.NotEmpty(t, deliver(t, s, "unknown").Text)
	p.c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		t.Fatal("查原单时不应再次调用模型登记")
		return codex.Result{}, nil
	})
	s = open(t, p.c)
	receive(t, s, message("query", "one", "NSAG 通知研发了吗？", p.now.UnixMilli()+1))
	process(t, s)
	msg := deliver(t, s, "sent")
	require.Contains(t, msg.Text, "回执未知")
	require.Empty(t, msg.AtUserIDs)
	none(t, s)
}
func TestT66RetryAfterNewTopicThenClear(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a", "b"}})
	s := p.one(t, true)
	deliver(t, s, "failed")
	deliver(t, s, "sent")
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(p.call(t, "GET", "/deliveries?channel_id=channel", nil, 200), &rows))
	var event string
	for _, row := range rows {
		if row["kind"] == "escalation" {
			event = row["id"].(string)
		}
	}
	require.NotEmpty(t, event)
	now := p.now.UnixMilli()
	p.c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		return ask("version", "请确认 CA 的完整版本。"), nil
	})
	s = open(t, p.c)
	receive(t, s, message("topic", "one", "另一个问题，CA 怎么升级", now+10))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "CA")
	approve := func(n, want int) {
		p.call(t, "POST", "/deliveries/"+event+"/action", map[string]any{"channel_id": "channel", "attempt_no": n, "action": "retry", "reason": "已核对失败原因"}, want)
	}
	approve(1, 200)
	require.NotContains(t, deliver(t, s, "failed").Text, "AISG")
	none(t, s)
	receive(t, s, message("clear", "one", "/clear", now+20))
	approve(2, 409)
	require.Contains(t, deliver(t, s, "sent").Text, "已清空")
	none(t, s)
}

func TestGeneralGroupVersusIsolatedPilot(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	m := message("one", "member", "NSAG 7.0.28 登录失败", 100)
	m.ChatID = "other"
	p.c.ConfiguredGroupsOnly = true
	_, err := open(t, p.c).Receive(t.Context(), m)
	require.ErrorIs(t, err, a.ErrInput)
	p.c.ConfiguredGroupsOnly = false
	p.c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		require.NotContains(t, in.Prompt, "group_default_products")
		return final(t, decision(register(t, in, "nsag", ""))), nil
	})
	s := open(t, p.c)
	receive(t, s, m)
	process(t, s)
	require.Empty(t, deliver(t, s, "sent").Text)
	fallback := deliver(t, s, "sent")
	require.Equal(t, "other", fallback.ChatID)
	require.Empty(t, fallback.AtUserIDs)
	require.Contains(t, fallback.Text, "暂未完成")
	none(t, s)
}

func TestT18ReopenOnlyBeforeHandoff(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a", "b"}})
	var first duty.Registration
	p.c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		reg := register(t, in, "nsag", "")
		if first.EventID == "" {
			first = reg
			return codex.Result{}, context.DeadlineExceeded
		}
		require.Equal(t, first.EventID, reg.EventID)
		require.Equal(t, first.Date, reg.Date)
		require.NotEqual(t, first.MatterRef, reg.MatterRef)
		return final(t, decision(reg)), nil
	})
	s := open(t, p.c)
	receive(t, s, message("initial", "me", "NSAG 7.0.28，登录失败需研发协助", 100))
	_, err := s.Process(t.Context())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, false, deliveries(t, p)["can_reopen"])
	receipt := deliver(t, s, "unknown")
	require.Empty(t, receipt.AtUserIDs)
	require.Contains(t, receipt.Text, first.EventID)
	none(t, s)
	row := deliveries(t, p)
	require.Equal(t, true, row["can_reopen"])
	require.Equal(t, false, row["can_retry"])
	p.now = p.now.Add(2 * time.Minute)
	p.call(t, "POST", "/deliveries/"+first.EventID+"/action", map[string]any{"channel_id": "channel", "attempt_no": 0, "decision_revision": 1, "action": "reopen", "reason": "登记后模型中断，确认未发送"}, 200)
	process(t, s)
	msg := deliver(t, s, "sent")
	require.Contains(t, msg.Text, first.EventID)
	require.Len(t, msg.AtUserIDs, 2)
	require.EqualValues(t, 1, deliveries(t, p)["confirmed"])
	none(t, s)
}

func TestT69RenewalRequiresExplicitRequest(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	s := p.one(t, false)
	deliver(t, s, "sent")
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Contains(t, in.Prompt, "重新升级到 7.0.29.2 后")
		require.NotContains(t, in.Prompt, "existing_matters")
		require.NotContains(t, in.Prompt, "5.1.0")
		return ask("time", "请补充备机的报错时间。"), nil
	})
	s = open(t, p.c)
	for _, text := range []string{"不要再次通知研发", "再次转研了吗？", "NSAG 请不要重新联系研发。", "NSAG 再次转研？", "请不要为备机再次通知研发", "NSAG 主机再次转研了吗？", "NSAG 请再次转给研发了吗？", "NSAG 不要再次通知研发跟进。"} {
		receive(t, s, message(text, "one", text, p.now.UnixMilli()+1))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, "钉钉已受理")
		require.Empty(t, d.AtUserIDs)
		none(t, s)
	}
	receive(t, s, message("upgrade", "one", "NSAG 备机重新升级到 7.0.29.2 后仍然报错，怎么查？", p.now.UnixMilli()+2))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "报错时间")
	none(t, s)
}

func TestT69RenewalRequiresKnownDeviceAndReceipt(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	s := p.one(t, false)
	deliver(t, s, "unknown")
	p.c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		t.Fatal("未知回执或无匹配事项不得重开")
		return codex.Result{}, nil
	})
	s = open(t, p.c)
	for text, want := range map[string]string{
		"请重新通知研发":         "回执未知",
		"NSAG 请再次转给研发。":   "回执未知",
		"NSAG 再次通知研发跟进。":  "回执未知",
		"NSAG：请重新联系研发处理。": "回执未知",
		"请仅为备机再次转研":       "未找到",
		"请仅为主机再次转研":       "未找到", // an unlabeled device need not be the primary
		"AISG 请再次转研":      "未找到",
	} {
		receive(t, s, message(text, "one", text, p.now.UnixMilli()+1))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, want)
		require.Empty(t, d.AtUserIDs)
		none(t, s)
	}
	receive(t, s, message("new", "other", "NSAG 请再次转研", p.now.UnixMilli()+2))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "未找到")
	none(t, s)
}

func TestT69RenewalRequiresRoleOnSelectedProduct(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}, "aisg": {"b"}})
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		return final(t, decision(register(t, in, "nsag", "")), decision(register(t, in, "aisg", ""))), nil
	})
	s := open(t, p.c)
	receive(t, s, message("initial", "one", "NSAG 主机和 AISG 均登录失败，请分别转研", 100))
	process(t, s)
	deliver(t, s, "sent")
	deliver(t, s, "sent")
	p.c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		t.Fatal("不能把 NSAG 主机当作 AISG 主机，也不能代选产品")
		return codex.Result{}, nil
	})
	s = open(t, p.c)
	for text, want := range map[string]string{"AISG 请仅为主机再次升级": "未找到", "请仅为主机再次升级": "产品"} {
		receive(t, s, message(text, "one", text, 200))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, want)
		require.Empty(t, d.AtUserIDs)
		none(t, s)
	}
}

func TestT69RenewalCannotCreateMatterForAnotherProduct(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}, "aisg": {"b"}})
	s := p.one(t, false)
	first := deliver(t, s, "sent")
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var payload struct {
			Matters []duty.Registration `json:"existing_matters"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &payload))
		require.Len(t, payload.Matters, 1)
		ref := payload.Matters[0].MatterRef
		args := map[string]any{"product_id": "aisg", "reason": "请重新转研", "summary": "登录失败"}
		require.Equal(t, "error", toolResult(t, in, "escalate", args))
		args["matter_ref"] = ref
		require.Equal(t, "error", toolResult(t, in, "escalate", args))
		args["product_id"] = "nsag"
		raw := toolResult(t, in, "escalate", args)
		var next duty.Registration
		require.NoError(t, json.Unmarshal([]byte(raw), &next), raw)
		require.NotEqual(t, ref, next.MatterRef)
		require.NotContains(t, first.Text, next.EventID)
		return final(t, decision(next)), nil
	})
	s = open(t, p.c)
	receive(t, s, message("repeat", "one", "NSAG 请再一次申请转研发", p.now.UnixMilli()+1))
	process(t, s)
	require.Equal(t, []string{"a"}, deliver(t, s, "sent").AtUserIDs)
	none(t, s)
}

func TestHandoffProgressWithoutVerifiedRoles(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	var event string
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, event)
		one := register(t, in, "nsag", "nsag-1")
		two := register(t, in, "nsag", "nsag-2")
		event = one.EventID
		d := decision(one)
		d.ConfirmRefs = append(d.ConfirmRefs, two.MatterRef)
		d.Details[two.MatterRef] = decision(two).Details[two.MatterRef]
		return final(t, d), nil
	})
	s := open(t, p.c)
	receive(t, s, message("initial", "me", "NSAG 登录异常，NSAG 备机也登录失败，请转研发。", 100))
	process(t, s)
	require.Equal(t, []string{"a"}, deliver(t, s, "sent").AtUserIDs)
	receive(t, s, message("query", "me", "NSAG 转研进度？", 200))
	process(t, s)
	status := deliver(t, s, "sent")
	require.Empty(t, status.AtUserIDs)
	require.NotContains(t, status.Text, "主机")
	require.NotContains(t, status.Text, "nsag-")
	require.Contains(t, status.Text, "NSAG 事项 1 · 钉钉已受理，尚未登记解决〔"+event+"〕")
	require.Contains(t, status.Text, "NSAG 事项 2 · 钉钉已受理，尚未登记解决〔"+event+"〕")
	none(t, s)
}

func TestT69OnlyReplaceConfirmedMatter(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a", "b"}})
	var old, spare duty.Registration
	var renewed string
	runs := 0
	p.c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		runs++
		if runs == 1 {
			old = register(t, in, "nsag", "nsag-1")
			spare = register(t, in, "nsag", "nsag-2")
			d := decision(old)
			d.ConfirmRefs = append(d.ConfirmRefs, spare.MatterRef)
			d.Details[spare.MatterRef] = decision(spare).Details[spare.MatterRef]
			return final(t, d), nil
		}
		require.Contains(t, in.Prompt, spare.MatterRef)
		require.NotContains(t, in.Prompt, old.MatterRef)
		for _, invalid := range []map[string]any{
			{"matter_ref": old.MatterRef}, {"matter_ref": spare.MatterRef, "object_ref": old.ObjectRef},
			{"object_ref": old.ObjectRef}, {"object_ref": spare.ObjectRef}, {},
		} {
			invalid["product_id"], invalid["reason"], invalid["summary"] = "nsag", "请再次转研", "登录仍失败"
			require.Equal(t, "error", toolResult(t, in, "escalate", invalid))
		}
		raw := toolResult(t, in, "escalate", map[string]any{"product_id": "nsag", "matter_ref": spare.MatterRef, "reason": "客户要求再次升级", "summary": "备机仍失败"})
		var next duty.Registration
		require.NoError(t, json.Unmarshal([]byte(raw), &next), raw)
		require.NotEqual(t, old.EventID, next.EventID)
		require.Equal(t, spare.ObjectRef, next.ObjectRef)
		renewed = next.EventID
		return final(t, decision(next)), nil
	})
	s := open(t, p.c)
	receive(t, s, message("initial", "me", "NSAG 主机 7.0.28，备机 7.0.29.2，均需转研发", 100))
	process(t, s)
	require.Contains(t, deliver(t, s, "failed").Text, "nsag-1")
	require.Contains(t, deliver(t, s, "sent").Text, "未完成")
	receive(t, s, message("check", "me", "通知了吗？", 200))
	process(t, s)
	msg := deliver(t, s, "sent")
	require.Empty(t, msg.AtUserIDs)
	require.Contains(t, msg.Text, old.EventID)
	require.Contains(t, msg.Text, "NSAG 主机 · 发送失败")
	require.Contains(t, msg.Text, "NSAG 备机 · 发送失败")
	require.NotContains(t, msg.Text, "nsag-")
	require.Equal(t, 1, runs)
	receive(t, s, message("ambiguous", "me", "请再次转研", 250))
	process(t, s)
	question := deliver(t, s, "sent")
	require.Contains(t, question.Text, "主机")
	require.Contains(t, question.Text, "备机")
	require.Empty(t, question.AtUserIDs)
	require.Equal(t, 1, runs)
	receive(t, s, message("repeat", "me", "请仅为备机再次升级", 300))
	process(t, s)
	notified := deliver(t, s, "sent")
	require.Contains(t, notified.Text, "nsag-2")
	require.NotContains(t, notified.Text, "nsag-1")
	receive(t, s, message("after-repeat", "me", "NSAG 转研进度？", 301))
	process(t, s)
	status := deliver(t, s, "sent")
	require.Empty(t, status.AtUserIDs)
	require.Contains(t, status.Text, "NSAG 主机 · 发送失败，需管理员核实后批准补发〔"+old.EventID+"〕")
	require.Contains(t, status.Text, "NSAG 备机 · 钉钉已受理，尚未登记解决〔"+renewed+"〕")
	require.NotContains(t, status.Text, "nsag-")
	require.Equal(t, 2, runs)
	p.call(t, "POST", "/deliveries/"+old.EventID+"/action", map[string]any{"channel_id": "channel", "attempt_no": 1, "action": "retry", "reason": "核实失败后补发主机事项"}, 200)
	retry := deliver(t, s, "sent")
	require.Contains(t, retry.Text, "nsag-1")
	require.NotContains(t, retry.Text, "nsag-2")
	none(t, s)
}

func TestT17UnknownDoesNotTriggerResend(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	s := p.one(t, true)
	var id string
	ok, err := s.Deliver(t.Context(), func(ctx context.Context, d a.Delivery) a.Confirmation {
		id = d.TurnID
		p.now = p.now.Add(3 * time.Minute)
		other := open(t, p.c)
		require.Empty(t, deliver(t, other, "sent").Text)
		row := deliveries(t, p)
		require.Equal(t, "unknown", row["status"])
		require.Equal(t, false, row["can_retry"])
		none(t, other)
		return a.Confirmation{Status: "sent", MessageID: "late"}
	})
	require.True(t, ok)
	require.NoError(t, err)
	row := deliveries(t, p)
	require.Equal(t, id, row["turn_id"])
	require.Equal(t, "unknown", row["status"])
	require.Equal(t, false, row["can_retry"])
	p.call(t, "POST", "/deliveries/"+row["id"].(string)+"/action", map[string]any{"channel_id": "channel", "attempt_no": 1, "action": "failed", "reason": "错误核对"}, 409)
	p.call(t, "POST", "/deliveries/"+row["id"].(string)+"/action", map[string]any{"channel_id": "channel", "attempt_no": 1, "action": "sent", "reason": "核对已送达"}, 200)
	require.Empty(t, deliver(t, s, "sent").Text)
	require.Equal(t, "sent", deliveries(t, p)["status"])
	none(t, s)
}

func TestT19RevokedProductPreventsNotification(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	s := p.one(t, true)
	p.call(t, "PUT", "/products/nsag", map[string]any{"id": "nsag", "code": "NSAG", "name": "NSAG", "enabled": false, "revision": 1}, 200)
	require.Empty(t, deliver(t, s, "sent").Text)
	row := deliveries(t, p)
	require.Equal(t, "blocked", row["status"])
	require.Equal(t, false, row["can_retry"])
	none(t, s)
}
func TestT09OversizeNeverDropsRecipients(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a", "b", "c"}})
	p.c.ValidateDelivery = func(msg a.Delivery) error {
		if msg.ProductID != "" {
			require.Len(t, msg.AtUserIDs, 3)
			return a.ErrInput
		}
		return nil
	}
	s := p.one(t, false)
	require.Empty(t, deliver(t, s, "sent").Text)
	msg := deliver(t, s, "sent")
	require.Empty(t, msg.AtUserIDs)
	require.Contains(t, msg.Text, "暂未完成")
	none(t, s)
}

func (p *pilot) one(t *testing.T, mixed bool) *a.Service {
	p.c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		d := decision(register(t, in, "nsag", ""))
		res := final(t, d)
		if mixed {
			res.AnswerItems = ask("time", "请补充 AISG 发生故障的时间。").AnswerItems
		}
		return res, nil
	})
	s := open(t, p.c)
	receive(t, s, message("event", "one", "NSAG 7.0.28 登录失败转研发，AISG 5.1.0 告警", p.now.UnixMilli()))
	process(t, s)
	return s
}

func TestT10SwapBetweenClaimAndHandoff(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	first := true
	p.c.ValidateDelivery = func(d a.Delivery) error {
		if first {
			first = false
			p.roster(t, map[string][]string{"nsag": {"b", "c"}})
		}
		return nil
	}
	s := p.one(t, false)
	require.ElementsMatch(t, []string{"b", "c"}, deliver(t, s, "sent").AtUserIDs)
	none(t, s)
}

func TestT18ClearAtHandoff(t *testing.T) {
	for _, inFlight := range []bool{false, true} {
		p := newPilot(t)
		p.roster(t, map[string][]string{"nsag": {"a"}})
		var s *a.Service
		clear := func() { receive(t, s, message("clear", "one", "/clear", p.now.UnixMilli()+1)) }
		p.c.ValidateDelivery = func(d a.Delivery) error {
			if d.ProductID != "" && !inFlight {
				clear()
			}
			return nil
		}
		s = p.one(t, true)
		calls := 0
		ok, err := s.Deliver(t.Context(), func(ctx context.Context, d a.Delivery) a.Confirmation {
			calls++
			clear()
			return a.Confirmation{Status: "failed"}
		})
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, inFlight, calls == 1)
		require.Contains(t, deliver(t, s, "sent").Text, "已清空")
		none(t, s)
	}
}

func TestHandoffRetryDoesNotReplayAnOutdatedFailure(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mixed, review bool
	}{
		{"status_only", false, false},
		{"ordinary_and_status", true, false},
		{"reviewed_retry", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPilot(t)
			p.roster(t, map[string][]string{"nsag": {"a"}})
			s := p.one(t, tc.mixed)
			require.Equal(t, []string{"a"}, deliver(t, s, "failed").AtUserIDs)
			retry := func(kind string, allowed bool) {
				t.Helper()
				var rows []map[string]any
				require.NoError(t, json.Unmarshal(p.call(t, "GET", "/deliveries?channel_id=channel", nil, 200), &rows))
				for _, row := range rows {
					if row["kind"] != kind {
						continue
					}
					require.Equal(t, allowed, row["can_retry"], kind)
					req := action("retry")
					req["attempt_no"] = row["attempt_no"]
					p.call(t, "POST", "/deliveries/"+row["id"].(string)+"/action", req, map[bool]int{false: 409, true: 200}[allowed])
					return
				}
				t.Fatal("missing delivery", kind)
			}
			// The original notice must finish before either side can retry.
			retry("escalation", false)
			ok, err := s.Deliver(t.Context(), func(_ context.Context, d a.Delivery) a.Confirmation {
				require.Contains(t, d.Text, "暂未完成研发通知")
				require.Empty(t, d.AtUserIDs)
				retry("escalation", false)
				return a.Confirmation{Status: "failed"}
			})
			require.NoError(t, err)
			require.True(t, ok)
			retry("escalation", true)
			retry("reply", false)
			outcome := "sent"
			if tc.review {
				outcome = "unknown"
			}
			recovered := deliver(t, s, outcome)
			require.Equal(t, []string{"a"}, recovered.AtUserIDs)
			require.NotContains(t, recovered.Text, "AISG")
			if tc.review {
				retry("reply", false)
				retry("escalation", false)
				var id string
				require.NoError(t, p.c.DB.Table("support_delivery_tasks").Where("kind='escalation'").Pluck("id", &id).Error)
				p.call(t, "POST", "/deliveries/"+id+"/action", action("sent"), 200)
				retry("reply", false)
				require.Empty(t, deliver(t, s, "sent").Text)
			}
			retry("reply", tc.mixed)
			if tc.mixed {
				ordinary := deliver(t, s, "sent")
				require.Contains(t, ordinary.Text, "AISG")
				require.NotContains(t, ordinary.Text, "暂未完成")
				require.Empty(t, ordinary.AtUserIDs)
			}
			none(t, s)
		})
	}
}

func TestT74DeliveryOwnershipAndT66Retry(t *testing.T) {
	for _, outcome := range []string{"no_roster", "failed", "unknown", "sent"} {
		t.Run(outcome, func(t *testing.T) {
			p := newPilot(t)
			if outcome != "no_roster" {
				p.roster(t, map[string][]string{"nsag": {"a", "b"}})
			} else {
				p.roster(t, nil)
			}
			s := p.one(t, true)
			sent := deliver(t, s, outcome)
			if outcome == "no_roster" {
				require.Empty(t, sent.Text)
			} else {
				require.Contains(t, sent.Text, "AISG")
			}
			find := func() map[string]any {
				var rows []map[string]any
				require.NoError(t, json.Unmarshal(p.call(t, "GET", "/deliveries?channel_id=channel", nil, 200), &rows))
				for _, row := range rows {
					if row["kind"] == "escalation" {
						return row
					}
				}
				t.Fatal("missing escalation")
				return nil
			}
			row := find()
			cmd := func(name string, n, want int) {
				p.call(t, "POST", "/deliveries/"+row["id"].(string)+"/action", map[string]any{"channel_id": "channel", "action": name, "attempt_no": n, "reason": "已核对原群回执及人员"}, want)
			}
			if outcome == "sent" {
				none(t, s)
				cmd("retry", 1, 409)
				cmd("resolve", 1, 200)
				require.Positive(t, find()["resolved_at"])
				return
			}
			if outcome == "unknown" {
				none(t, s)
				cmd("retry", 1, 409)
				cmd("failed", 1, 200)
				require.Empty(t, deliver(t, s, "sent").Text)
			}
			reply := deliver(t, s, "sent")
			require.Empty(t, reply.AtUserIDs)
			require.Contains(t, reply.Text, "AISG")
			require.Contains(t, reply.Text, "暂未完成")
			none(t, s)
			p.roster(t, map[string][]string{"nsag": {"c"}})
			cmd("retry", 1, 200)
			cmd("retry", 1, 409)
			msg := deliver(t, open(t, p.c), "sent")
			require.NotContains(t, msg.Text, "AISG")
			require.Contains(t, msg.Text, "登录异常")
			if outcome == "no_roster" {
				require.Equal(t, []string{"c"}, msg.AtUserIDs)
			} else {
				require.ElementsMatch(t, []string{"a", "b"}, msg.AtUserIDs)
			}
			require.EqualValues(t, 2, find()["attempt_no"])
			none(t, s)
		})
	}
}
