package aftersales_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestSupportProductScreen(t *testing.T) {
	const first = "内网访问提示连接失败。"
	for _, tc := range []struct {
		name, answer, version     string
		ocr, list, restart, quote bool
	}{
		{"direct", "是 NSAG 7.0.29.2，只有内网用户受影响。", "7.0.29.2", false, false, false, false},
		{"short", "NSAG", "", false, false, false, false},
		{"ocr", "产品是 NSAG，只有内网用户受影响。", "", true, false, false, false},
		{"after list", "NSAG 7.0.29.2", "7.0.29.2", true, true, true, false},
		{"after restart", "是 NSAG", "", false, true, true, false},
		{"verified-direct", "是 NSAG 7.0.29.2，只有内网用户受影响。", "7.0.29.2", false, false, false, true},
		{"verified-ocr", "NSAG", "", true, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			at := time.UnixMilli(1000)
			c.Clock = func() time.Time { return at }
			raw := pngData(t, 64)
			var calls, downloads, reads int
			c.Image = func(context.Context, string) ([]byte, error) { downloads++; return raw, nil }
			if tc.ocr {
				c.ImageOCR = func(context.Context, []byte) (string, error) { reads++; return "连接失败 E201", nil }
			}
			var originalID, object, answerID string
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				var p struct {
					Previous *struct{ Original string } `json:"previous_case"`
					Site     catalog.Observations       `json:"observations"`
					Images   []struct {
						Number int    `json:"image_no"`
						Ref    string `json:"message_ref"`
						Object string `json:"object_ref"`
						OCR    string `json:"ocr_text"`
					} `json:"images"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.NotContains(t, in.Prompt, "引文占位")
				require.Len(t, p.Images, 1)
				pic := p.Images[0]
				require.Equal(t, originalID, pic.Ref)
				require.Equal(t, 1, pic.Number)
				if tc.ocr {
					require.Empty(t, in.Images)
					require.Equal(t, "连接失败 E201", pic.OCR)
				} else {
					require.Len(t, in.Images, 1)
					b, err := os.ReadFile(in.Images[0])
					require.NoError(t, err)
					require.Equal(t, raw, b)
				}
				if calls == 1 {
					object = pic.Object
					require.NotEmpty(t, object)
					require.Empty(t, p.Site)
					return ask("product", "请确认产品名称。"), nil
				}
				require.Equal(t, object, pic.Object)
				require.NotNil(t, p.Previous)
				require.Equal(t, first, p.Previous.Original)
				require.Len(t, p.Site, 1)
				o := p.Site[0]
				require.Equal(t, object, o.ObjectRef)
				require.Equal(t, answerID, o.Source)
				require.Equal(t, at.UnixMilli(), o.At)
				require.Equal(t, "nsag", o.ProductID)
				require.Equal(t, tc.version, o.Version)
				r := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "隔离测试标记", "object_ref": object, "version": tc.version})
				var result retrieval.Result
				require.NoError(t, json.Unmarshal([]byte(r), &result))
				require.Len(t, result.Evidence, 1)
				require.Equal(t, "隔离测试标记 nsag", result.Evidence[0].Excerpt)
				return ask("time", "请说明发生时间。"), nil
			})
			s := open(t, c)
			m := message("first", "me", first, at.UnixMilli())
			m.Images = []ingress.Image{{Number: 1, Code: "once"}}
			originalID = receive(t, s, m).TurnID
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "产品名称")
			if tc.list {
				at = at.Add(time.Minute)
				receive(t, s, message("list", "me", "产品列表", at.UnixMilli()))
				process(t, s)
				require.Contains(t, deliver(t, s, "sent").Text, "NSAG · ")
			}
			if tc.restart {
				s = open(t, c)
			}
			at = at.Add(time.Minute)
			reply := message("answer", "me", tc.answer, at.UnixMilli())
			if tc.quote {
				reply.Quoted, reply.ReplyToBot, reply.QuotedID = true, true, "out-first"
				// Only the verified receipt links the original upload. Ignore
				// the inline quote text and any attachment supplied with it.
				reply.QuotedText = "引文占位"
				reply.QuotedImages = []ingress.Image{{Number: 1, Code: "quoted"}}
			}
			answerID = receive(t, s, reply).TurnID
			process(t, s)
			d := deliver(t, s, "sent")
			require.Contains(t, d.Text, "发生时间")
			require.Empty(t, d.AtUserIDs)
			require.Equal(t, 2, calls)
			require.Equal(t, 1, downloads)
			require.Equal(t, tc.ocr, reads == 1)
		})
	}
}

func TestSupportProductScreenBoundaries(t *testing.T) {
	const first = "内网访问提示连接失败。"
	const detail = "是 NSAG 7.0.29.2，只有内网用户受影响。"
	for _, tc := range []struct {
		name, answer, label string
	}{
		{"other-product", detail, "AISG 7.0.6"},
		{"other-product-bare", "NSAG", "AISG 7.0.6"},
		{"other-version", detail, "NSAG 7.0.28.1"},
		{"installed-label", detail, "产品：NSAG\n当前安装版本：7.0.28.1"},
		{"version-in-answer", "NSAG 7.0.29.2，NSAG 7.0.28.1 也失败。", ""},
		{"multiple-products", "是 NSAG，AISG 也有问题。", ""},
		{"node", "是 NSAG 主机 7.0.29.2。", ""},
		{"new-question", "是 NSAG，另外一个问题是怎么升级？", ""},
		{"target", "是 NSAG 目标版本 7.0.29.2。", ""},
		{"multiple-images", detail, ""},
		{"missing-second", detail, ""},
		{"quoted", detail, ""},
		{"wrong-quote", detail, ""},
		{"other-sender", detail, ""},
		{"verified-conflict", detail, "NSAG 7.0.28.1"},
		{"verified-new-image", detail, ""},
		{"verified-text-only", detail, ""},
		{"new-image", detail, ""},
		{"other-user", detail, ""},
		{"unknown", detail, ""},
		{"list-unknown", detail, ""},
		{"expired", detail, ""},
		{"list-expired", detail, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			at := time.UnixMilli(1000)
			c.Clock = func() time.Time { return at }
			raw := pngData(t, 64)
			c.Image = func(_ context.Context, code string) ([]byte, error) {
				if code == "second" && tc.name == "missing-second" {
					return nil, nil
				}
				return raw, nil
			}
			if tc.label != "" {
				c.ImageOCR = func(context.Context, []byte) (string, error) { return tc.label, nil }
			}
			calls := 0
			var originalID string
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				if calls == 1 {
					return ask("product", "请确认产品名称。"), nil
				}
				require.Empty(t, in.ThreadID)
				require.NotContains(t, in.Prompt, first)
				require.NotContains(t, in.Prompt, originalID)
				require.NotContains(t, in.Prompt, "previous_case")
				if tc.name == "new-image" || tc.name == "verified-new-image" {
					require.Len(t, in.Images, 1)
				} else {
					require.Empty(t, in.Images)
					require.NotContains(t, in.Prompt, "ocr_text")
				}
				return ask("time", "请说明发生时间。"), nil
			})
			s := open(t, c)
			m := message("first", "me", first, at.UnixMilli())
			if tc.name == "verified-text-only" {
				// Keep the first turn on the runtime clarification path.
				m.Text += "错误码 E201。"
			} else {
				m.Images = []ingress.Image{{Number: 1, Code: "first"}}
			}
			if tc.name == "multiple-images" || tc.name == "missing-second" {
				m.Images = append(m.Images, ingress.Image{Number: 2, Code: "second"})
			}
			originalID = receive(t, s, m).TurnID
			process(t, s)
			receipt := "sent"
			if tc.name == "unknown" {
				receipt = "unknown"
			}
			require.Contains(t, deliver(t, s, receipt).Text, "产品名称")
			if tc.name == "list-unknown" || tc.name == "list-expired" {
				at = at.Add(5 * time.Minute)
				receive(t, s, message("list", "me", "产品列表", at.UnixMilli()))
				process(t, s)
				if tc.name == "list-unknown" {
					receipt = "unknown"
				}
				require.Contains(t, deliver(t, s, receipt).Text, "NSAG · ")
			}
			at = at.Add(time.Minute)
			if tc.name == "expired" || tc.name == "list-expired" {
				at = time.UnixMilli(1000).Add(11 * time.Minute)
			}
			reply := message("answer", "me", tc.answer, at.UnixMilli())
			switch tc.name {
			case "quoted":
				reply.Quoted = true
			case "wrong-quote":
				reply.Quoted, reply.ReplyToBot, reply.QuotedID = true, true, "out-other"
			case "other-sender":
				reply.Quoted, reply.QuotedID = true, "out-first"
			case "verified-conflict", "verified-new-image", "verified-text-only":
				reply.Quoted, reply.ReplyToBot, reply.QuotedID = true, true, "out-first"
				if tc.name == "verified-new-image" {
					reply.Images = []ingress.Image{{Number: 1, Code: "new"}}
				}
			case "other-user":
				reply.UserID = "other"
			case "new-image":
				reply.Images = []ingress.Image{{Number: 1, Code: "new"}}
			}
			receive(t, s, reply)
			process(t, s)
			require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			require.Equal(t, 2, calls)
		})
	}
}
