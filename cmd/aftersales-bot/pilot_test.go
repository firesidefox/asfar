package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"github.com/google/uuid"
)

var isolatedPilot = flag.Bool("isolated-dingtalk-pilot", false, "Enable the single-use isolated DingTalk pilot test")

const pilotSummary = "联调测试，无需处理"
const pilotPending = "仅验证提醒，无需操作"
const pilotText = "**NSAG · 需要研发协助**\n\n**现象** " + pilotSummary + "\n\n**请协助** " + pilotPending + "\n\n**关联记录**\n\n"

type pilotConfig struct {
	bot, corp, chat, sender, challenge, staff string
}

type pilotGate struct {
	sync.Mutex
	bot, chat, actor, trigger string
	staff                     []string
	start, expiry             int64
	webhook                   string
	used                      bool
}

func (p pilotConfig) gate() *pilotGate {
	valid := regexp.MustCompile(`^[A-Za-z0-9_./+=:-]{1,128}$`)
	for _, id := range []string{p.bot, p.corp, p.chat, p.sender} {
		if !valid.MatchString(id) {
			return nil
		}
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(p.challenge) {
		return nil
	}
	staff := strings.Split(p.staff, ",")
	for i, id := range staff {
		id = strings.TrimSpace(id)
		if !valid.MatchString(id) || strings.EqualFold(id, "all") {
			return nil
		}
		staff[i] = id
	}
	slices.Sort(staff)
	staff = slices.Compact(staff)
	if len(staff) > 3 {
		return nil
	}
	pair, _ := json.Marshal([2]string{p.corp, p.sender})
	digest := sha256.Sum256(pair)
	return &pilotGate{bot: p.bot, chat: p.chat, actor: hex.EncodeToString(digest[:]), trigger: "NSAG " + pilotSummary + " " + p.challenge, staff: staff, start: time.Now().UnixMilli()}
}

// Check the authenticated member digest and the original Stream target before
// admitting anything to SQLite. Replace the trigger with a fixed fake question.
func (g *pilotGate) accept(m *ingress.Message) bool {
	g.Lock()
	defer g.Unlock()
	now := time.Now().UnixMilli()
	if g.webhook != "" || m.ChatID != g.chat || m.RobotCode != g.bot || m.UserID != g.actor ||
		!m.Mentioned || m.Quoted || m.ReplyToBot || m.Command != "" || len(m.Images) != 0 || m.Text != g.trigger ||
		m.ID == "" || m.Webhook == "" || m.WebhookExpiry <= now || m.CreatedAt < g.start || m.CreatedAt > now+5000 {
		return false
	}
	g.webhook, g.expiry = m.Webhook, m.WebhookExpiry
	m.Text = "NSAG " + pilotSummary + "，请研发协助验证提醒"
	return true
}

// Whitelist the full generated notification. A fallback reply, different set
// of users, stale webhook or second call must never reach the network.
func (g *pilotGate) allow(d dingtalk.SupportDelivery) bool {
	g.Lock()
	defer g.Unlock()
	ids := slices.Clone(d.AtUserIDs)
	slices.Sort(ids)
	ref, ok := strings.CutPrefix(d.Text, pilotText)
	id, err := uuid.Parse(ref)
	if g.used || g.webhook == "" || d.Webhook != g.webhook || d.WebhookExpiry != g.expiry || d.WebhookExpiry <= time.Now().UnixMilli() ||
		!slices.Equal(ids, g.staff) || !ok || err != nil || id.String() != ref || d.ValidatePayload() != nil {
		return false
	}
	g.used = true
	return true
}

func TestIsolatedDingTalkPilot(t *testing.T) {
	if !*isolatedPilot {
		t.Skip("manual isolated pilot is disabled")
	}
	p := pilotConfig{
		bot: os.Getenv("WEKNORA_PILOT_CLIENT_ID"), corp: os.Getenv("WEKNORA_PILOT_CORP_ID"),
		chat: os.Getenv("WEKNORA_PILOT_CHAT_ID"), sender: os.Getenv("WEKNORA_PILOT_SENDER_ID"),
		staff: os.Getenv("WEKNORA_PILOT_AT_ID"), challenge: os.Getenv("WEKNORA_PILOT_CHALLENGE"),
	}
	secret := os.Getenv("WEKNORA_DINGTALK_SECRET")
	gate := p.gate()
	if gate == nil || strings.TrimSpace(secret) == "" {
		t.Fatal("联调参数不完整或格式有误")
	}

	sdk, calls := localEscalationSDK(t, pilotSummary, pilotPending)
	path, db := databaseFixture(t)
	// The fixture creates an isolated database and sets synthetic environment
	// values. Supply the real credential only to the dedicated Stream client.
	o := testHost(t, sdk, "gpt-5", path, "fixture")
	o.mode, o.channel, o.bot, o.corp, o.secret, o.chat = "provision", "", p.bot, p.corp, secret, p.chat
	o.maxMentions = len(gate.staff)
	_, _ = rand.Read(o.key)
	b, _, err := o.configure(db)
	if err != nil {
		t.Fatal("测试频道初始化失败")
	}
	o.mode, o.channel = "serve", b.ChannelID
	installTestRoster(t, db, b.ChannelID, []roster.Group{{ChatID: p.chat, Name: "联调", Enabled: true, StaffIDs: gate.staff}})

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	connect := func(receive receiver) stream {
		return o.connect(func(ctx context.Context, m ingress.Message) error {
			if !gate.accept(&m) {
				return nil
			}
			if err := receive(ctx, m); err != nil {
				return err
			}
			t.Log("隔离联调指令已匹配并交给收件服务")
			return nil
		})
	}
	post := func(_ context.Context, d dingtalk.SupportDelivery) (dingtalk.SupportReceipt, error) {
		defer cancel()
		if ctx.Err() != nil || !gate.allow(d) {
			return dingtalk.SupportReceipt{Status: "failed"}, errors.New("isolated pilot refused delivery")
		}
		return dingtalk.SendSupportReply(ctx, d)
	}
	if err := o.serve(ctx, db, b, connect, post, nil, nil); err != nil {
		t.Fatal("联调专用宿主启动或连接失败")
	}
	var n int64
	err = db.Table("support_delivery_tasks").Where("kind='escalation' AND target='nsag' AND status='sent' AND attempt_no=1").Count(&n).Error
	if err != nil || n != 1 || calls.Load() != 2 {
		t.Fatal("超时或未拿到明确的联调回执，请先人工核实群内结果，勿直接重试")
	}
	t.Log("隔离联调完成，钉钉明确受理一条转研，请核查真实提醒")
}
