package aftersales_test

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestImageOwnerBoundaries(t *testing.T) {
	// Some failures prevent an ownership question. The rest must exercise a
	// real pending question, otherwise a missing feature would pass the test.
	for _, tc := range []struct {
		name     string
		askOwner bool
	}{
		{"first_delivery_failed", false},
		{"first_delivery_unknown", false},
		{"not_a_screen_request", false},
		{"no_device_in_original", false},
		{"two_devices_one_version", false},
		{"wrong_upload_quote", false},
		{"late_upload", false},
		{"ocr_other_product", false},
		{"ocr_other_version", false},
		{"trusted_other_version", false},
		{"owner_delivery_failed", true},
		{"owner_delivery_unknown", true},
		{"wrong_confirmation_quote", true},
		{"clear", true},
		{"late_confirmation", true},
		{"original_window_elapsed", true},
		{"expired_while_queued", true},
		{"other_user", true},
		{"other_group", true},
		{"other_product", true},
		{"generic_confirmation", true},
		{"new_image", true},
		{"new_image_quoted", true},
		{"changed_snapshot", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			c.ArchiveKey = bytes.Repeat([]byte{4}, 32)
			now := int64(1000)
			c.Clock = func() time.Time { return time.UnixMilli(now) }
			c.Image = func(_ context.Context, code string) ([]byte, error) {
				return pngData(t, code[0]), nil
			}
			switch tc.name {
			case "ocr_other_product":
				c.ImageOCR = func(context.Context, []byte) (string, error) { return "NSAG 7.0.29.2 登录错误", nil }
			case "ocr_other_version":
				c.ImageOCR = func(context.Context, []byte) (string, error) { return "AISG 7.0.8", nil }
			case "trusted_other_version":
				c.ImageText = func(context.Context, []byte) (string, error) { return "AISG 7.0.8", nil }
			}

			round := 1
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.Empty(t, in.ThreadID)
				if round == 1 {
					if tc.name != "no_device_in_original" {
						require.Contains(t, in.Prompt, `"observed_version":"7.0.6"`)
					}
					if tc.name == "not_a_screen_request" {
						return ask("fault_time", "请提供报错时间。"), nil
					}
					return ask("screenshot", "请补发刚才 502 的截图。"), nil
				}
				require.NotContains(t, in.Prompt, "访问应用时返回 502")
				require.NotContains(t, in.Prompt, `"observed_version":"7.0.6"`)
				require.NotContains(t, in.Prompt, `"previous_case"`)
				if round == 3 {
					if tc.name == "new_image" || tc.name == "new_image_quoted" {
						require.Len(t, in.Images, 1)
						data, err := os.ReadFile(in.Images[0])
						require.NoError(t, err)
						require.Equal(t, pngData(t, 'b'), data)
					} else {
						require.Empty(t, in.Images)
						require.NotContains(t, in.Prompt, `"image_no":`)
					}
				}
				return ask("product", "请确认产品名称或型号。"), nil
			})
			s := open(t, c)
			send := func(m ingress.Message, status string) string {
				t.Helper()
				r := receive(t, s, m)
				require.Equal(t, "queued", r.Status)
				if round == 3 && tc.name == "expired_while_queued" {
					now += time.Hour.Milliseconds()
				}
				process(t, s)
				require.Empty(t, nsagHandoffs(t, c.DB, r.TurnID))
				d := deliver(t, s, status)
				require.Empty(t, d.AtUserIDs)
				require.Empty(t, d.Images)
				none(t, s)
				return d.Text
			}

			first := message("report", "alice", "AISG 7.0.6，访问应用时返回 502。", now)
			firstStatus, ownerStatus := "sent", "sent"
			switch tc.name {
			case "first_delivery_failed":
				firstStatus = "failed"
			case "first_delivery_unknown":
				firstStatus = "unknown"
			case "owner_delivery_failed":
				ownerStatus = "failed"
			case "owner_delivery_unknown":
				ownerStatus = "unknown"
			case "no_device_in_original":
				first.Text = "访问应用时返回 502。"
			case "two_devices_one_version":
				first.Text = "两台 AISG 都是 7.0.6，访问应用时返回 502。"
			}
			reply := send(first, firstStatus)
			if tc.name != "not_a_screen_request" {
				require.Contains(t, reply, "补发刚才 502 的截图")
			}
			round++
			now += 100
			switch tc.name {
			case "late_upload":
				now += (11 * time.Minute).Milliseconds()
			case "original_window_elapsed":
				now += (6 * time.Minute).Milliseconds()
			}
			upload := message("upload", "alice", "", now)
			upload.Images = []ingress.Image{{Number: 1, Code: "a"}}
			if tc.name == "wrong_upload_quote" {
				upload.Quoted, upload.ReplyToBot, upload.QuotedID = true, true, "out-other"
			}
			reply = send(upload, ownerStatus)
			if tc.askOwner {
				require.Contains(t, reply, "同一台设备")
			} else {
				require.NotContains(t, reply, "同一台设备")
			}

			round++
			now += 100
			confirm := message("confirm", "alice", "同一台设备", now)
			switch tc.name {
			case "wrong_confirmation_quote":
				confirm.Quoted, confirm.ReplyToBot, confirm.QuotedID = true, true, "out-report"
			case "clear":
				receive(t, s, message("reset", "alice", "/clear", now-1))
				deliver(t, s, "sent")
			case "late_confirmation":
				now += (11 * time.Minute).Milliseconds()
				confirm.CreatedAt = now
			case "original_window_elapsed":
				now += (5 * time.Minute).Milliseconds()
				confirm.CreatedAt = now
			case "other_user":
				confirm.UserID = "bob"
			case "other_group":
				confirm.ChatID = "other"
			case "other_product":
				confirm.Text = "NSAG 登录失败，如何排查？"
			case "generic_confirmation":
				confirm.Text = "确认"
			case "new_image", "new_image_quoted":
				confirm.Images = []ingress.Image{{Number: 1, Code: "b"}}
				if tc.name == "new_image_quoted" {
					confirm.Text = ""
					confirm.Quoted, confirm.ReplyToBot, confirm.QuotedID = true, true, "out-upload"
				}
			case "changed_snapshot":
				c.Snapshot += "-updated"
				s = open(t, c)
			}
			reply = send(confirm, "sent")
			require.NotContains(t, reply, "访问应用时返回 502")
			require.NotContains(t, reply, "7.0.6")
			// A host-only rejection must not silently move the screenshot
			// onto the original ticket even when no model was invoked.
			var independent int64
			require.NoError(t, c.DB.Table("support_turns").Where("kind='question' AND id=ticket_id").Count(&independent).Error)
			require.Equal(t, int64(3), independent)
		})
	}
}
