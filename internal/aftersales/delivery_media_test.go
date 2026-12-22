package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
)

// Verify the actual source keys and revisions granted by the installed
// publication. No image is approved, stored or sent by this test.
func TestPublishedNSAGImageBindings(t *testing.T) {
	c := publishedPilot(t)(t)
	query := retrieval.Query{ProductID: "nsag", Purpose: "answer", VersionRole: "current", Version: "7.0.29.2", Query: "主备心跳 IP 互通"}
	result, err := c.Knowledge.Search(t.Context(), query)
	require.NoError(t, err)
	var images []a.PublishedImage
	for _, h := range result.Evidence {
		if !h.Readable || h.SourceType != "document" || h.ReviewStatus != "approved" {
			continue
		}
		images = append(images, a.PublishedImage{ProductID: query.ProductID, SourceRef: h.SourceRef, Revision: h.SourceRevision})
	}
	require.NotEmpty(t, images)
	stale := images[0]
	stale.Revision += "-stale"
	tenant, err := strconv.ParseUint(os.Getenv("WEKNORA_B10_TENANT"), 10, 64)
	require.NoError(t, err)
	db := openNSAGReplayDB(t, os.Getenv("WEKNORA_B10_SQLITE"))
	report := a.CheckPublishedImages(t.Context(), db, tenant, append(images, stale))
	t.Logf("current=%d stale=%d unverified=%d", report.Available, report.Mismatched, report.Unverified)
	require.Equal(t, len(images), report.Available)
	require.Equal(t, 1, report.Mismatched)
	require.Zero(t, report.Unverified)
	require.Equal(t, map[string]int{"revision_mismatch": 1}, report.Reasons)
}

func TestPublishedImageHintFollowsDeliveredGuidance(t *testing.T) {
	const heading = "**请在系统诊断页导出诊断日志。** 先核对菜单位置。"
	const hint = "请逐项对照下图示位置。"
	const steps = "\n\n请逐项对照下图示位置，并核对诊断日志的导出时间。请查看你发来的截图。"
	const source = "〔nsag · 诊断日志〕"
	c := setup(t)
	c.ComposeGuidance = true
	now := time.UnixMilli(1000)
	c.Clock = func() time.Time { return now }
	all := retrieval.Scope{All: true}
	doc := retrieval.Item{ID: "log", DocumentID: "logs", Title: "诊断日志", GitPath: "logs.md",
		Content: heading + steps, Original: heading + steps, Revision: "1", Approved: true, Scope: all}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "kb", Scope: all, Items: []retrieval.Item{doc}}}}})
	require.NoError(t, err)
	c.ReplyImages = []a.PublishedImage{{ID: "menu", ProductID: "nsag", SourceRef: "kb/log", Revision: "1",
		Expires: now.Add(time.Minute), Data: pngData(t, 1)}}
	c.Image = func(context.Context, string) ([]byte, error) { return pngData(t, 2), nil }
	var selected bool
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = heading + hint + steps
		if selected {
			r.Images = []string{"menu"}
		}
		return r, nil
	})
	s := open(t, c)
	for _, user := range []string{"text", "attachment", "screenshot"} {
		selected = user == "attachment"
		m := message("first-"+user, user, "NSAG 7.0.29.2 诊断日志怎么导出？", 900)
		if user == "screenshot" {
			m.Images = []ingress.Image{{Number: 1, Code: "screen"}}
		}
		receive(t, s, m)
		process(t, s)
		d := deliver(t, s, "sent")
		require.True(t, d.Composed, d.Text)
		want := heading + hint + steps + source
		if user == "text" {
			want = heading + steps + source
		}
		require.Equal(t, want, d.Text, user)
		if selected {
			require.Equal(t, [][]byte{pngData(t, 1)}, d.Images)
		} else {
			require.Empty(t, d.Images)
		}
		receive(t, s, message("again-"+user, user, "再发一次", 1100))
		process(t, s)
		repeat := deliver(t, s, "sent")
		require.Equal(t, d.Text, repeat.Text)
		require.Equal(t, d.Images, repeat.Images)
	}
	require.Equal(t, 3, calls)
}

func TestPublishedImageHandoff(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"sent", ""}, {"upload", "image_upload_failed"}, {"partial", "image_upload_failed"},
		{"empty", "image_upload_failed"}, {"webhook", "invalid_webhook"},
		{"size", "message_limit"}, {"expired", "expired"}, {"revoked", "publication_changed"},
		{"stale", "publication_changed"}, {"clear", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPilot(t)
			p.c.ArchiveKey = bytes.Repeat([]byte{4}, 32)
			p.c.ProductDB, p.c.CorpID = nil, ""
			p.c.Knowledge = fixture(t)
			p.c.ReplyImages = []a.PublishedImage{
				{ID: "a", ProductID: "nsag", SourceRef: "manual/D", Revision: "1", Data: pngData(t, 3), Expires: p.now.Add(time.Minute)},
				{ID: "b", ProductID: "nsag", SourceRef: "manual/D", Revision: "1", Data: pngData(t, 4), Expires: p.now.Add(time.Minute)},
			}
			p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				r := guide(lookup(t, in).ID)
				r.Images = []string{"b", "a"}
				return r, nil
			})
			var s *a.Service
			uploads, sends := 0, 0
			ids := []string{"@secret-b", "@secret-a"}
			p.c.PrepareImages = func(ctx context.Context, d a.Delivery) ([]string, error) {
				uploads++
				require.Empty(t, d.MediaIDs)
				require.Equal(t, [][]byte{pngData(t, 4), pngData(t, 3)}, d.Images)
				switch tc.name {
				case "upload":
					return nil, errors.New("secret-provider-detail")
				case "partial":
					return ids[:1], nil
				case "empty":
					return []string{ids[0], ""}, nil
				case "webhook":
					return nil, a.ErrInvalidWebhook
				case "expired":
					p.now = p.now.Add(15 * time.Second)
				case "revoked":
					p.now = p.now.Add(time.Minute)
				case "clear":
					receive(t, s, message("clear", "one", "/clear", p.now.UnixMilli()+1))
				}
				return ids, nil
			}
			p.c.ValidateDelivery = func(d a.Delivery) error {
				if len(d.MediaIDs) != 0 && tc.name == "size" {
					return errors.New("oversize")
				}
				return nil
			}
			s = open(t, p.c)
			m := message("q", "one", "诊断日志", p.now.UnixMilli())
			m.WebhookExpiry = p.now.Add(2 * time.Minute).UnixMilli()
			if tc.name == "expired" {
				m.WebhookExpiry = p.now.Add(15 * time.Second).UnixMilli()
			}
			ticketID := receive(t, s, m).TurnID
			process(t, s)
			if tc.name == "stale" {
				p.now = p.now.Add(time.Minute)
			}
			ok, err := s.Deliver(t.Context(), func(_ context.Context, d a.Delivery) a.Confirmation {
				sends++
				require.Equal(t, ids, d.MediaIDs)
				raw, err := json.Marshal(d)
				require.NoError(t, err)
				require.NotContains(t, string(raw), "secret")
				return a.Confirmation{Status: "sent"}
			})
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, tc.name != "stale", uploads == 1)
			require.Equal(t, tc.name == "sent", sends == 1)
			var archived int64
			require.NoError(t, p.c.DB.Table("support_ticket_reply_images").Count(&archived).Error)
			if tc.name == "sent" {
				require.EqualValues(t, 2, archived)
				var transient string
				require.NoError(t, p.c.DB.Table("support_turns").Where("id=?", ticketID).Pluck("result_cipher", &transient).Error)
				require.Empty(t, transient, "the image archive must survive runtime cleanup")
				var ciphertexts []string
				require.NoError(t, p.c.DB.Table("support_ticket_reply_images").Order("number").Pluck("data_cipher", &ciphertexts).Error)
				for _, ciphertext := range ciphertexts {
					require.True(t, strings.HasPrefix(ciphertext, "enc:v1:"))
				}
				a.RegisterTickets(p.r.Group("/support"), p.c.DB, p.c.ArchiveKey)
				var detail struct {
					Turns []struct {
						ID      string `json:"id"`
						Replies []struct {
							TaskID    string `json:"task_id"`
							AttemptNo int64  `json:"attempt_no"`
							Images    []int  `json:"images"`
						} `json:"replies"`
					} `json:"turns"`
				}
				body := p.call(t, "GET", "/tickets/"+ticketID+"?channel_id=channel", nil, 200)
				require.NotContains(t, string(body), "@secret-")
				require.NotContains(t, string(body), "enc:v1:")
				require.NoError(t, json.Unmarshal(body, &detail))
				require.Len(t, detail.Turns, 1)
				require.Len(t, detail.Turns[0].Replies, 1)
				reply := detail.Turns[0].Replies[0]
				require.EqualValues(t, 1, reply.AttemptNo)
				require.Equal(t, []int{1, 2}, reply.Images)
				base := "/support/tickets/" + ticketID + "/turns/" + ticketID + "/replies/" + reply.TaskID
				fetch := func(tenant uint64, path string, status int) *httptest.ResponseRecorder {
					req := httptest.NewRequest("GET", path, nil)
					w := httptest.NewRecorder()
					p.r.ServeHTTP(w, req.WithContext(context.WithValue(t.Context(), types.TenantIDContextKey, tenant)))
					require.Equal(t, status, w.Code)
					require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
					return w
				}
				first := base + "/1/images/1?channel_id=channel"
				w := fetch(1, first, 200)
				require.Equal(t, "image/png", w.Header().Get("Content-Type"))
				require.Equal(t, pngData(t, 4), w.Body.Bytes())
				require.Equal(t, pngData(t, 3), fetch(1, base+"/1/images/2?channel_id=channel", 200).Body.Bytes())
				fetch(1, base+"/2/images/1?channel_id=channel", 404)
				fetch(1, base+"/1/images/3?channel_id=channel", 404)
				fetch(1, base+"/1/images/5?channel_id=channel", 400)
				fetch(1, strings.Replace(first, "/turns/"+ticketID, "/turns/wrong", 1), 404)
				fetch(1, strings.Replace(first, "channel_id=channel", "channel_id=other", 1), 404)
				fetch(2, first, 404)
			} else {
				require.Zero(t, archived, "pre-handoff failures must not archive images as attempted replies")
			}
			if tc.name == "clear" {
				require.Contains(t, deliver(t, s, "sent").Text, "已清空")
			}
			if tc.reason != "" {
				row := deliveries(t, p)
				require.Equal(t, "blocked", row["status"])
				require.Equal(t, tc.reason, row["reason"])
			}
			none(t, s)
		})
	}
}
