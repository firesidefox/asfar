package aftersales_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedImageHandoff(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"sent", ""}, {"upload", "image_upload_failed"}, {"partial", "image_upload_failed"},
		{"empty", "image_upload_failed"}, {"webhook", "invalid_webhook"},
		{"size", "message_limit"}, {"expired", "expired"}, {"revoked", "publication_changed"},
		{"stale", "publication_changed"}, {"clear", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPilot(t)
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
			receive(t, s, m)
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
