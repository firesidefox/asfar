package aftersales

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The admin API has no runtime key or sender. It may approve a retry or
// report a verified outcome, but only the channel worker can apply either.
func RegisterDeliveries(group *gin.RouterGroup, db *gorm.DB) {
	group.GET("/deliveries", func(c *gin.Context) {
		tenant, ok := types.TenantIDFromContext(c.Request.Context())
		channel := c.Query("channel_id")
		if !ok || tenant == 0 {
			operationResult(c, nil, errStaff)
			return
		}
		if channel == "" {
			operationResult(c, nil, ErrInput)
			return
		}
		rows, err := deliveryRows(db.WithContext(c.Request.Context()), tenant, channel, "", "")
		operationResult(c, rows, err)
	})
	group.POST("/deliveries/:id/action", func(c *gin.Context) {
		ctx := c.Request.Context()
		tenant, _ := types.TenantIDFromContext(ctx)
		actor, _ := types.UserIDFromContext(ctx)
		if tenant == 0 || strings.TrimSpace(actor) == "" {
			operationResult(c, nil, errStaff)
			return
		}
		var a operation
		dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
		dec.DisallowUnknownFields()
		if dec.Decode(&a) != nil || dec.Decode(new(any)) != io.EOF || !a.valid() {
			operationResult(c, nil, ErrInput)
			return
		}
		id := c.Param("id")
		err := approveDelivery(db.WithContext(ctx), tenant, actor, id, a)
		operationResult(c, gin.H{"id": id, "action": a.Action, "attempt_no": *a.AttemptNo}, err)
	})
}

type deliveryRow struct {
	ID               string   `json:"id"`
	TurnID           string   `json:"turn_id"`
	ChatID           string   `json:"chat_id"`
	Kind             string   `json:"kind"`
	ProductID        string   `json:"product_id"`
	EventID          string   `json:"event_id"`
	Date             string   `json:"date"`
	Status           string   `json:"status"`
	AttemptNo        int64    `json:"attempt_no"`
	CreatedMS        int64    `json:"created_ms"`
	Reason           string   `json:"reason"`
	StaffIDs         []string `json:"staff_ids" gorm:"-"`
	Confirmed        int64    `json:"confirmed"`
	Cancelled        int64    `json:"cancelled"`
	CanRetry         bool     `json:"can_retry"`
	CanReconcile     bool     `json:"can_reconcile"`
	CanResolve       bool     `json:"can_resolve"`
	CanReopen        bool     `json:"can_reopen"`
	DecisionRevision int64    `json:"decision_revision"`
	ResolvedAt       int64    `json:"resolved_at"`
	LateStatus       string   `json:"late_status"`
	StaffJSON        string   `json:"-"`
	Bound            bool     `json:"-"`
	HasPayload       bool     `json:"-"`
	AtHead           bool     `json:"-"`
	Accepted         bool     `json:"-"`
	Eligible         int64    `json:"-"`
	WaitingForReply  bool     `json:"-"`
	FallbackFor      string   `json:"-"`
	WithReply        bool     `json:"-"`
	NoticeStatus     string   `json:"-"`
	NoticeFailed     bool     `json:"-"`
}

func operationScope(db *gorm.DB, tenant uint64, channel string) *gorm.DB {
	return db.Table("support_delivery_tasks d").
		Joins("JOIN support_turns t ON t.id=d.turn_id").
		Where("t.tenant_id=? AND t.channel_id=? AND t.platform='dingtalk' AND t.kind='question' AND d.kind IN ('reply','escalation')", tenant, channel)
}

func deliveryRows(db *gorm.DB, tenant uint64, channel, id, ticketID string) ([]deliveryRow, error) {
	q := operationScope(db, tenant, channel).
		Joins("JOIN im_channels c ON c.id=t.channel_id AND c.tenant_id=t.tenant_id AND c.scenario='after_sales' AND c.platform=t.platform AND c.deleted_at IS NULL").
		Joins("JOIN support_session_state s ON s.id=t.state_id AND s.tenant_id=t.tenant_id AND s.channel_id=t.channel_id AND s.chat_id=t.chat_id").
		Joins("LEFT JOIN support_delivery_attempts a ON a.task_id=d.id AND a.attempt_no=d.attempt_no AND a.decision_revision=d.decision_revision").
		Joins("LEFT JOIN support_delivery_tasks notice ON d.kind='reply' AND notice.turn_id=d.turn_id AND notice.decision_revision=d.decision_revision AND notice.kind='escalation' AND notice.target=d.fallback_for").
		Select(`d.id,d.turn_id,t.chat_id,d.kind,d.target AS product_id,d.business_date AS date,
 d.status,d.attempt_no,d.decision_revision,t.created_ms,d.reason,d.staff_json,d.resolved_ms AS resolved_at,
 d.with_reply,d.fallback_for,COALESCE(notice.status,'') AS notice_status,
 COALESCE((` + failedNoticeSQL + `),false) AS notice_failed,
 EXISTS(SELECT 1 FROM support_delivery_tasks r WHERE d.kind='escalation' AND r.turn_id=d.turn_id
  AND r.decision_revision=d.decision_revision AND r.kind='reply' AND r.fallback_for=d.target
  AND r.status IN ('pending','sending')) AS waiting_for_reply,
 COALESCE(a.late_status,'') AS late_status,
 EXISTS(SELECT 1 FROM support_delivery_attempts prev WHERE prev.task_id=d.id AND (prev.status='sent' OR prev.late_status='sent')) AS accepted,
 (c.enabled AND c.bot_identity=t.bot_identity AND c.binding_revision=t.binding_revision AND s.agent_id=c.agent_id) AS bound,
 (t.session_epoch=s.session_epoch AND t.status NOT IN ('cancelled','queued','running','ignored')
  AND t.failure_code='' AND t.input_cipher<>'' AND t.result_cipher<>'') AS has_payload,
 (t.session_epoch=s.session_epoch AND t.seq=s.next_seq AND t.status='blocked' AND t.input_cipher<>''
  AND t.execution_epoch=d.decision_revision
  AND NOT EXISTS (SELECT 1 FROM support_delivery_tasks x WHERE x.turn_id=t.id
    AND NOT (x.kind='control' AND x.target='registration')
    AND (x.attempt_no>0 OR x.status IN ('pending','sending','sent','unknown')))) AS at_head,
 (SELECT COUNT(*) FROM support_matters m WHERE m.event_id=d.id AND m.execution_epoch=d.decision_revision AND m.status NOT IN ('cancelled','superseded','registered')) AS confirmed,
 (SELECT COUNT(*) FROM support_matters m WHERE m.event_id=d.id AND m.execution_epoch=d.decision_revision AND m.status='cancelled') AS cancelled,
 (SELECT COUNT(*) FROM support_matters m WHERE m.event_id=d.id AND m.execution_epoch=d.decision_revision AND m.status IN ('failed','blocked')) AS eligible`)
	if id != "" {
		q = q.Where("d.id=?", id)
	}
	if ticketID != "" {
		q = q.Where("t.ticket_id=? AND t.status<>'ignored'", ticketID)
	} else {
		q = q.Limit(200)
	}
	rows := []deliveryRow{}
	if err := q.Order("t.created_ms DESC,t.seq DESC,d.id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	groupErrors := map[string]error{}
	for i := range rows {
		row := &rows[i]
		row.StaffIDs = []string{}
		if row.StaffJSON != "" && json.Unmarshal([]byte(row.StaffJSON), &row.StaffIDs) != nil {
			return nil, ErrUnverified
		}
		if row.Kind == "escalation" {
			row.EventID = row.ID
			if row.Status == "registered" || row.Status == "reopened" || row.Status == "blocked" && row.AttemptNo == 0 && !row.HasPayload {
				row.Kind = "registration"
				row.Confirmed = 0
			}
		} else {
			row.ProductID = ""
		}
		if !row.Bound {
			continue
		}
		if _, ok := groupErrors[row.ChatID]; !ok {
			_, err := roster.GroupFor(db, tenant, channel, row.ChatID)
			if err != nil && !errors.Is(err, roster.ErrGroup) {
				return nil, err
			}
			groupErrors[row.ChatID] = err
		}
		// Missing settings allow ordinary replies in a general group.
		// An explicit disable stops all actions, including replies.
		if err := groupErrors[row.ChatID]; err != nil && !(row.Kind == "reply" && errors.Is(err, roster.ErrUnconfigured)) {
			continue
		}
		row.CanReconcile = row.Status == "unknown"
		row.CanResolve = row.Kind == "escalation" && row.Status == "sent" && row.ResolvedAt == 0
		row.CanReopen = row.AtHead && row.Kind == "registration" && row.Status == "blocked" && (row.Reason == "invalid_decision" || row.Reason == "execution_failed")
		// A failed media upload precedes the group webhook. Only an explicit
		// approval can return the original task to the delivery worker.
		failed := row.Status == "failed" || row.Status == "blocked" &&
			(row.Reason == "roster_unavailable" || row.Reason == "message_limit" || row.Reason == "image_upload_failed")
		// Approval rechecks this under the session and turn locks. Never race
		// a notification against its own outstanding failure receipt.
		row.CanRetry = failed && !row.Accepted && row.HasPayload && !row.WaitingForReply &&
			(row.Kind == "reply" || row.Kind == "escalation" && row.Eligible > 0)
		if row.FallbackFor != "" {
			row.CanRetry = row.CanRetry && (row.NoticeFailed || row.NoticeStatus == "sent" && row.WithReply)
		}
	}
	return rows, nil
}

type operation struct {
	ChannelID        string `json:"channel_id"`
	AttemptNo        *int64 `json:"attempt_no"`
	DecisionRevision *int64 `json:"decision_revision"`
	Action           string `json:"action"`
	Reason           string `json:"reason"`
	RefreshRoster    bool   `json:"refresh_roster"`
}

func (a *operation) valid() bool {
	a.Reason = strings.TrimSpace(a.Reason)
	if a.RefreshRoster && a.Action != "retry" {
		return false
	}
	switch a.Action {
	case "sent", "failed", "retry", "resolve", "reopen":
		return a.ChannelID != "" && a.AttemptNo != nil && *a.AttemptNo >= 0 && a.Reason != "" && utf8.RuneCountInString(a.Reason) <= 240 && strings.IndexFunc(a.Reason, unicode.IsControl) < 0 && privacy.Text(a.Reason) == a.Reason
	}
	return false
}

func approveDelivery(db *gorm.DB, tenant uint64, actor, id string, a operation) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var ref struct{ StateID, TurnID, ChatID string }
		if err := operationScope(tx, tenant, a.ChannelID).Where("d.id=?", id).Select("t.state_id,d.turn_id,t.chat_id").Take(&ref).Error; err != nil {
			return err
		}
		// Same order as a dispatch claim. The first query above locates the
		// immutable parent IDs only. Recheck eligibility under the locks.
		if _, err := roster.GroupFor(tx, tenant, a.ChannelID, ref.ChatID); err != nil && !errors.Is(err, roster.ErrUnconfigured) {
			return err
		}
		var st session
		if err := lock(tx).Select("id").Where("id=? AND tenant_id=? AND channel_id=?", ref.StateID, tenant, a.ChannelID).Take(&st).Error; err != nil {
			return err
		}
		var t turn
		if err := lock(tx).Select("id").Where("id=? AND state_id=?", ref.TurnID, ref.StateID).Take(&t).Error; err != nil {
			return err
		}
		var d task
		if err := lock(tx).Where("id=? AND turn_id=?", id, t.ID).Take(&d).Error; err != nil {
			return err
		}
		if d.AttemptNo != *a.AttemptNo || a.DecisionRevision != nil && *a.DecisionRevision != d.DecisionRevision {
			return ErrStale
		}
		rows, err := deliveryRows(tx, tenant, a.ChannelID, id, "")
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			return ErrStale
		}
		row := rows[0]
		now := time.Now().UnixMilli()
		auditAction := a.Action
		changes := map[string]any{}
		switch {
		case a.Action == "reopen" && row.CanReopen:
			// No send was attempted, so attempt_no is still zero on every
			// failed execution. Require the execution revision on later ones.
			if a.DecisionRevision == nil && d.DecisionRevision != 1 {
				return ErrStale
			}
			if err := changed(tx.Model(&turn{}).Where("id=? AND status='blocked' AND execution_epoch=?", t.ID, d.DecisionRevision).
				Updates(map[string]any{"status": "queued", "failure_code": "", "lease_until": 0, "result_cipher": ""})); err != nil {
				return err
			}
			if err := tx.Model(&task{}).Where("turn_id=? AND id<>? AND kind='escalation' AND status='blocked' AND attempt_no=0 AND reason IN ('invalid_decision','execution_failed')", t.ID, id).
				Update("status", "reopened").Error; err != nil {
				return err
			}
			changes["status"] = "reopened"
		case a.Action == "resolve" && row.CanResolve:
			changes["resolved_ms"] = now
		case (a.Action == "sent" || a.Action == "failed") && row.CanReconcile:
			if row.LateStatus != "" && a.Action != row.LateStatus {
				return ErrStale
			}
			changes["status"] = "review_" + a.Action
		case a.Action == "retry" && row.CanRetry:
			if d.FallbackFor != "" && row.NoticeStatus == "sent" {
				// Only the independent ordinary body still needs delivery.
				changes["fallback_for"] = ""
			}
			if a.RefreshRoster {
				if row.Kind != "escalation" || len(row.StaffIDs) == 0 {
					return ErrStale
				}
				// Keep the original day and attempt snapshots. The worker
				// will validate the corrected list just before handoff.
				changes["staff_json"] = ""
				auditAction = "retry_roster"
			}
			if d.Kind == "escalation" {
				update := tx.Model(&matter{}).Where("event_id=? AND execution_epoch=? AND status IN ('failed','blocked')", id, d.DecisionRevision).Update("status", "pending")
				if update.Error != nil {
					return update.Error
				}
				if update.RowsAffected != row.Eligible {
					return ErrStale
				}
			}
			changes["status"] = "pending"
			changes["reason"] = ""
		default:
			return ErrStale
		}
		if err := changed(tx.Model(&task{}).Where("id=? AND attempt_no=? AND decision_revision=? AND status=?", id, d.AttemptNo, d.DecisionRevision, d.Status).Updates(changes)); err != nil {
			return err
		}
		return tx.Table("support_delivery_actions").Create(map[string]any{"id": uuid.NewString(), "task_id": id, "attempt_no": d.AttemptNo, "actor": actor, "action": auditAction, "reason": a.Reason, "created_ms": now}).Error
	})
}

var errStaff = errors.New("缺少有效的操作人或租户")

func operationResult(c *gin.Context, data any, err error) {
	if err == nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
		return
	}
	status, msg := http.StatusInternalServerError, "转研记录暂不可用"
	switch {
	case errors.Is(err, errStaff):
		status, msg = http.StatusUnauthorized, errStaff.Error()
	case errors.Is(err, ErrInput):
		status, msg = http.StatusBadRequest, "请核对频道、尝试编号及操作，并填写不含敏感信息的原因"
	case errors.Is(err, gorm.ErrRecordNotFound):
		status, msg = http.StatusNotFound, "找不到指定任务"
	case errors.Is(err, ErrStale), errors.Is(err, roster.ErrGroup):
		status, msg = http.StatusConflict, "任务、原群或回执已变更，请刷新后重新核查"
	}
	c.JSON(status, gin.H{"success": false, "message": msg})
}
