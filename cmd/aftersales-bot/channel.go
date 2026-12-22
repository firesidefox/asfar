package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/im"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var errBinding = errors.New("请核对售后频道、租户、企业、机器人、智能体及密钥是否匹配")

// No DingTalk or runtime secret in the database. Store separate checks for the
// durable encryption key and the rotatable Stream credential. The former must
// survive credential rotation so persisted work remains readable.
type identity struct {
	ClientID  string `json:"client_id"`
	CorpID    string `json:"corp_id"`
	KeyTag    string `json:"key_tag"`
	SecretTag string `json:"secret_tag"`
}

func (o options) identity(id string) identity {
	tag := func(label, value string) string {
		msg, _ := json.Marshal([]any{"aftersales/v1", o.tenant, id, o.bot, o.corp, label, value})
		h := hmac.New(sha256.New, o.key)
		h.Write(msg)
		return hex.EncodeToString(h.Sum(nil))
	}
	return identity{o.bot, o.corp, tag("key", ""), tag("stream", o.secret)}
}

func (v identity) credentials() im.Credentials {
	raw, _ := json.Marshal(v)
	return im.Credentials(raw)
}

func (o options) configure(db *gorm.DB) (aftersales.Binding, bool, error) {
	b := aftersales.Binding{TenantID: o.tenant, BotID: o.bot, AgentID: o.agent, ChannelID: o.channel}
	if o.mode != "disable" {
		var agent types.CustomAgent
		err := db.Select("config").Where("id=? AND tenant_id=? AND is_builtin=?", o.agent, o.tenant, false).Take(&agent).Error
		if err != nil || !agent.IsAgentMode() {
			return b, false, aftersales.ErrAgent
		}
	}
	if o.mode == "provision" {
		b.ChannelID = uuid.NewString()
		ch := im.IMChannel{ID: b.ChannelID, TenantID: o.tenant, AgentID: o.agent, Platform: "dingtalk", Scenario: "after_sales", Mode: "websocket", SessionMode: "user", Name: "钉钉售后", Enabled: true, Credentials: o.identity(b.ChannelID).credentials()}
		// The native partial unique index also rules out a second ordinary
		// channel for this app. Never repurpose or overwrite an existing bot.
		if db.Create(&ch).Error != nil {
			return b, false, errors.New("创建售后频道失败，请核对数据库迁移及机器人是否已被绑定")
		}
		b.Revision, b.Connection = ch.BindingRevision, ch.ConnectionEpoch
		return b, ch.Enabled, nil
	}
	var ch im.IMChannel
	if err := o.channelScope(db).Take(&ch).Error; err != nil {
		return b, false, errBinding
	}
	var current identity
	want := o.identity(ch.ID)
	if json.Unmarshal(ch.Credentials, &current) != nil || current.CorpID != o.corp || current.ClientID != o.bot || !hmac.Equal([]byte(current.KeyTag), []byte(want.KeyTag)) {
		return b, false, errBinding
	}
	match := hmac.Equal([]byte(current.SecretTag), []byte(want.SecretTag))
	if !match && o.mode != "rotate" && o.mode != "disable" {
		return b, false, errBinding
	}
	b.Revision, b.Connection = ch.BindingRevision, ch.ConnectionEpoch
	updates := map[string]any{}
	switch o.mode {
	case "enable", "disable":
		enabled := o.mode == "enable"
		if enabled != ch.Enabled {
			ch.Enabled = enabled
			b.Revision++
			updates["binding_revision"] = b.Revision
			updates["enabled"] = enabled
		}
	case "rotate":
		if !match {
			updates["credentials"] = want.credentials()
		}
	case "serve":
		if !ch.Enabled {
			return b, false, errors.New("请先启用售后频道")
		}
	}
	if len(updates) != 0 {
		b.Connection++
		updates["connection_epoch"] = b.Connection
		updates["updated_at"] = time.Now().UTC()
		err := db.Transaction(func(tx *gorm.DB) error {
			r := o.channelScope(tx).Where("binding_revision=? AND connection_epoch=?", ch.BindingRevision, ch.ConnectionEpoch).UpdateColumns(updates)
			if r.Error != nil || r.RowsAffected != 1 {
				return errBinding
			}
			if o.mode == "disable" {
				return o.blockOldWork(tx, ch.BindingRevision)
			}
			return nil
		})
		if err != nil {
			return b, false, errBinding
		}
	}
	return b, ch.Enabled, nil
}

// Called in the transaction that fenced the old binding. A worker may have
// claimed a delivery without contacting the provider. Only handed_ms proves
// that a request could have escaped. Leave recent handoffs to their senders.
func (o options) blockOldWork(tx *gorm.DB, revision int64) error {
	turns := func() *gorm.DB {
		return tx.Table("support_turns").Where("tenant_id=? AND channel_id=? AND platform='dingtalk' AND bot_identity=? AND binding_revision=?",
			o.tenant, o.channel, "dingtalk:"+o.bot, revision)
	}
	if err := turns().Where("status IN ('queued','running','committed')").Updates(map[string]any{
		"status": "blocked", "lease_until": 0, "failure_code": "channel_disabled",
	}).Error; err != nil {
		return err
	}
	now := time.Now()
	for _, change := range []struct{ status, reason string }{{"blocked", "channel_disabled"}, {"unknown", "receipt_unknown"}} {
		tasks := tx.Table("support_delivery_tasks d").Select("d.id").
			Joins("LEFT JOIN support_delivery_attempts a ON a.task_id=d.id AND a.attempt_no=d.attempt_no").
			Where("d.turn_id IN (?)", turns().Select("id"))
		if change.status == "blocked" {
			tasks = tasks.Where("d.status IN ('registered','reopened','pending') OR (d.status='sending' AND a.status='sending' AND a.handed_ms=0)")
		} else {
			tasks = tasks.Where("d.status='sending' AND a.status='sending' AND a.handed_ms>0 AND a.handed_ms<=?", now.Add(-2*time.Minute).UnixMilli())
		}
		if err := tx.Table("support_matters").Where("event_id IN (?) AND status IN ('registered','reopened','pending','sending')", tasks).
			Update("status", change.status).Error; err != nil {
			return err
		}
		update := map[string]any{"status": change.status, "reason": change.reason}
		if err := tx.Table("support_delivery_tasks").Where("id IN (?)", tasks).Updates(update).Error; err != nil {
			return err
		}
		update["finished_ms"] = now.UnixMilli()
		if err := tx.Table("support_delivery_attempts").Where(`status='sending' AND EXISTS (
 SELECT 1 FROM support_delivery_tasks d WHERE d.id=support_delivery_attempts.task_id
 AND d.attempt_no=support_delivery_attempts.attempt_no AND d.turn_id IN (?) AND d.status=? AND d.reason=?)`,
			turns().Select("id"), change.status, change.reason).Updates(update).Error; err != nil {
			return err
		}
	}
	return nil
}

func (o options) channelScope(db *gorm.DB) *gorm.DB {
	return db.Model(&im.IMChannel{}).Where(`id=? AND tenant_id=? AND agent_id=? AND platform='dingtalk' AND scenario='after_sales'
		AND session_mode='user' AND mode='websocket' AND bot_identity=?`, o.channel, o.tenant, o.agent, "dingtalk:"+o.bot)
}
