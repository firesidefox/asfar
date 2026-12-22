package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The first two turns are the demo's continue-image. The third is a
// separate V1.7 confirmation, never added to the demo's score.
func TestImageOwnerConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name, original, product, version, reply string
		ocr, quote, independent                 bool
	}{
		{"demo", "AISG 7.0.6，访问应用时返回 502。", "aisg", "7.0.6", "是刚才那台设备同一个问题的截图", false, false, false},
		{"nsag", "NSAG 7.0.29.2，访问应用时返回 502。", "nsag", "7.0.29.2", "同一台设备", false, true, false},
		{"ocr", "NSAG 7.0.29.2，访问应用时返回 502。", "nsag", "7.0.29.2", "是刚才那台设备。", true, false, false},
		{"new", "AISG 7.0.6，访问应用时返回 502。", "nsag", "7.0.29.2", "新问题，NSAG 7.0.29.2 登录超时", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			c.ArchiveKey = bytes.Repeat([]byte{4}, 32)
			now := time.UnixMilli(1000)
			c.Clock = func() time.Time { return now }
			raw := pngData(t, 64)
			var calls, downloads, reads int
			c.Image = func(context.Context, string) ([]byte, error) { downloads++; return raw, nil }
			if tc.ocr {
				c.ImageOCR = func(context.Context, []byte) (string, error) { reads++; return "浏览器报错", nil }
			}
			var originalID, imageID, object string
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.Empty(t, in.ThreadID)
				var p struct {
					Site     catalog.Observations       `json:"observations"`
					Previous *struct{ Original string } `json:"previous_case"`
					Images   []struct {
						Number int    `json:"image_no"`
						Ref    string `json:"message_ref"`
						Object string `json:"object_ref"`
						OCR    string `json:"ocr_text"`
					} `json:"images"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				if calls == 1 {
					require.Empty(t, p.Images)
					return ask("screenshot", "请补发刚才 502 的截图。"), nil
				}
				require.Len(t, p.Images, 1)
				pic := p.Images[0]
				require.Equal(t, imageID, pic.Ref)
				require.Equal(t, 1, pic.Number)
				if tc.ocr {
					require.Empty(t, in.Images)
					require.Equal(t, "浏览器报错", pic.OCR)
				} else {
					require.Len(t, in.Images, 1)
					got, err := os.ReadFile(in.Images[0])
					require.NoError(t, err)
					require.Equal(t, raw, got)
				}
				if calls == 2 {
					require.Nil(t, p.Previous)
					require.Empty(t, p.Site)
					require.NotContains(t, in.Prompt, "访问应用时返回 502")
					object = pic.Object
					require.NotEmpty(t, object)
					return ask("product", "请确认产品名称或型号。"), nil
				}
				require.Equal(t, object, pic.Object)
				require.Len(t, p.Site, 1)
				o := p.Site[0]
				require.Equal(t, tc.product, o.ProductID)
				require.Equal(t, tc.version, o.Version)
				require.Equal(t, object, o.ObjectRef)
				if tc.independent {
					require.Nil(t, p.Previous)
					require.NotContains(t, in.Prompt, tc.original)
				} else {
					require.NotNil(t, p.Previous)
					require.Equal(t, tc.original, p.Previous.Original)
					require.Equal(t, originalID, o.Source)
				}
				got := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": o.ProductID, "query": "隔离测试标记", "version": o.Version, "object_ref": pic.Object})
				var result retrieval.Result
				require.NoError(t, json.Unmarshal([]byte(got), &result))
				require.Len(t, result.Evidence, 1)
				require.Equal(t, "隔离测试标记 "+tc.product, result.Evidence[0].Excerpt)
				return ask("time", "请提供发生时间。"), nil
			})
			s := open(t, c)
			originalID = receive(t, s, message("problem", "alice", tc.original, now.UnixMilli())).TurnID
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "502")
			now = now.Add(time.Second)
			m := message("screen", "alice", "", now.UnixMilli())
			m.Images = []ingress.Image{{Number: 1, Code: "only-download"}}
			imageID = receive(t, s, m).TurnID
			process(t, s)
			d := deliver(t, s, "sent")
			require.Contains(t, d.Text, "同一台设备")
			require.NotContains(t, d.Text, "502")
			require.Empty(t, d.AtUserIDs)
			ticket := func(id string) string {
				var v string
				require.NoError(t, c.DB.Table("support_turns").Where("id=?", id).Pluck("ticket_id", &v).Error)
				return v
			}
			require.Equal(t, imageID, ticket(imageID))
			now = now.Add(time.Second)
			s = open(t, c)
			r := message("confirm", "alice", tc.reply, now.UnixMilli())
			if tc.quote {
				r.Quoted, r.ReplyToBot, r.QuotedID = true, true, "out-screen"
			}
			replyID := receive(t, s, r).TurnID
			process(t, s)
			d = deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.Equal(t, 3, calls)
			require.Equal(t, 1, downloads)
			require.Equal(t, tc.ocr, reads == 1)
			want := originalID
			if tc.independent {
				want = imageID
			}
			require.Equal(t, want, ticket(imageID))
			require.Equal(t, want, ticket(replyID))
			require.Equal(t, originalID, ticket(originalID))
			router := gin.New()
			a.RegisterTickets(router.Group("/support"), c.DB, c.ArchiveKey)
			get := func(path string) []byte {
				req := httptest.NewRequest("GET", "/support/tickets/"+want+path+"?channel_id=channel", nil)
				req = req.WithContext(context.WithValue(t.Context(), types.TenantIDContextKey, uint64(1)))
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)
				require.Equal(t, 200, w.Code)
				return w.Body.Bytes()
			}
			detail := string(get(""))
			require.Equal(t, !tc.independent, strings.Contains(detail, tc.original))
			require.Equal(t, 1, strings.Count(detail, `"images":[1]`))
			require.Equal(t, raw, get("/turns/"+imageID+"/images/1"))
			none(t, s)
		})
	}
}

// An explicit caption can identify the screen at upload time. A plain
// attachment, a different question, or conflicting screen labels cannot.
func TestImageOwnerCaption(t *testing.T) {
	const report = "NSAG 7.0.29.2，访问应用时返回 502。"
	const caption = "同一台设备，补发截图。"
	for _, tc := range []struct {
		name, text, ocr string
		linked          bool
	}{
		{"direct", caption, "", true},
		{"ocr", "这是刚才那台设备的截图。", "浏览器报错 502", true},
		{"verified-quote", "同一台设备", "", true},
		{"same-issue", "同一台设备，同一个问题的截图", "", true},
		{"bare", "", "", false},
		{"different-question", "同一台设备，另一个问题。", "", false},
		{"wrong-product", caption, "AISG 7.0.6", false},
		{"dedicated-nsag", caption, "AISG 7.0.6", false},
		{"wrong-version", caption, "NSAG 7.0.28.1", false},
		{"two-screens", caption, "", false},
		{"two-devices", caption, "", false},
		{"not-requested", caption, "", false},
		{"already-supplied", caption, "", false},
		{"negated-field", caption, "", false},
		{"wrong-quote", caption, "", false},
		{"other-user", caption, "", false},
		{"unknown-delivery", caption, "", false},
		{"expired", caption, "", false},
		{"no-request", caption, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			if tc.name == "dedicated-nsag" {
				c.Products = c.Products[:1]
				c.Groups = map[string][]string{"room": {"nsag"}}
			}
			now := time.UnixMilli(1000)
			c.Clock = func() time.Time { return now }
			c.Image = func(context.Context, string) ([]byte, error) { return pngData(t, 64), nil }
			if tc.ocr != "" {
				c.ImageOCR = func(context.Context, []byte) (string, error) { return tc.ocr, nil }
			}
			var original, current string
			calls := 0
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.Empty(t, in.ThreadID)
				if calls == 1 {
					switch tc.name {
					case "no-request":
						return ask("time", "请提供发生时间。"), nil
					case "not-requested":
						return ask("purpose", "无需补发截图，请说明访问入口。"), nil
					case "already-supplied":
						return ask("time", "已提供的截图不清楚，报错发生在什么时间？"), nil
					case "negated-field":
						return ask("screenshot", "无需补发截图，请描述报错。"), nil
					}
					return ask("screenshot", "请补发刚才 502 的截图。"), nil
				}
				var p struct {
					Previous *struct{ Original string } `json:"previous_case"`
					Site     catalog.Observations       `json:"observations"`
					Images   []codex.Option             `json:"images"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				if !tc.linked {
					require.Nil(t, p.Previous)
					require.NotContains(t, in.Prompt, original)
					require.NotContains(t, in.Prompt, report)
					return ask("product", "请说明产品。"), nil
				}
				require.NotNil(t, p.Previous)
				require.Equal(t, report, p.Previous.Original)
				require.Len(t, p.Images, 1)
				require.Equal(t, current, p.Images[0].MessageRef)
				require.Equal(t, tc.ocr == "", len(in.Images) == 1)
				require.Len(t, p.Site, 1)
				o := p.Site[0]
				require.Equal(t, original, o.Source)
				require.Equal(t, p.Images[0].ObjectRef, o.ObjectRef)
				require.Equal(t, "7.0.29.2", o.Version)
				require.Equal(t, "nsag", o.ProductID)
				query := map[string]any{"product_id": "nsag", "query": "隔离测试标记", "object_ref": o.ObjectRef}
				require.Contains(t, toolResult(t, in, "search_product_knowledge", query), "隔离测试标记 nsag")
				return ask("time", "请说明发生时间。"), nil
			})
			s := open(t, c)
			first := message("report", "alice", report, now.UnixMilli())
			if tc.name == "two-devices" {
				first.Text = "两台 " + report
			}
			original = receive(t, s, first).TurnID
			process(t, s)
			status := "sent"
			if tc.name == "unknown-delivery" {
				status = "unknown"
			}
			deliver(t, s, status)
			now = now.Add(time.Minute)
			m := message("upload", "alice", tc.text, now.UnixMilli())
			m.Images = []ingress.Image{{Number: 1, Code: "one"}}
			switch tc.name {
			case "direct":
				s = open(t, c)
			case "verified-quote", "wrong-quote":
				m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "out-report"
				if tc.name == "wrong-quote" {
					m.QuotedID = "out-other"
				}
			case "two-screens":
				m.Images = append(m.Images, ingress.Image{Number: 2, Code: "two"})
			case "other-user":
				m.UserID = "bob"
			}
			current = receive(t, s, m).TurnID
			if tc.name == "expired" {
				now = now.Add(11 * time.Minute)
			}
			process(t, s)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.Equal(t, 2, calls)
			if tc.linked {
				require.Contains(t, d.Text, "发生时间")
			}
			var ticket string
			require.NoError(t, c.DB.Table("support_turns").Where("id=?", current).Pluck("ticket_id", &ticket).Error)
			require.Equal(t, tc.linked, ticket == original)
			none(t, s)
		})
	}
}

// A verified answer can end in a request for a screenshot. Only an
// explicit device confirmation can bind that new image to the old version.
func TestImageOwnerAfterGuidance(t *testing.T) {
	const report = "NSAG 7.0.29.2 登录失败，诊断日志在哪？"
	const request = "如果仍有报错，请补发当前页面的脱敏截图。"
	for _, tc := range []struct {
		name, suffix, caption, ocr string
		confirm, linked            bool
	}{
		{"bare", request, "", "", true, true},
		{"bare-ocr", request, "", "页面报错", true, true},
		{"caption", request, "同一台设备，补发截图。", "", false, true},
		{"caption-ocr", "请回传报错截图。", "同一台设备", "页面报错", false, true},
		{"other-release", request, "", "NSAG 7.0.28.1", false, false},
		{"no-request", "无需补发截图。", "补发截图", "", false, false},
		{"negated-followup", "不用发图，无需补发截图。", "按刚才要求补充截图", "", false, false},
		{"negative-other-clause", "无需改配置，请上传脱敏截图。", "同一台设备", "", false, true},
		{"separate", "请分别提供登录页和报错页的截图。", "同一台设备", "", false, true},
		{"negative-action", "先别发截图。", "同一台设备", "", false, false},
		{"negated-bare", "请勿上传截图。", "", "", false, false},
		{"statement", "已提供的截图还不能确认原因。", "", "", false, false},
		{"new-topic", request, "新问题，报错了。", "", false, false},
		{"unknown-delivery", request, "同一台设备", "", false, false},
		{"other-user", request, "同一台设备", "", false, false},
		{"wrong-quote", request, "同一台设备", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance, c.Knowledge = pair(t), true, fixture(t)
			c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
			now := time.UnixMilli(1000)
			c.Clock = func() time.Time { return now }
			c.Image = func(context.Context, string) ([]byte, error) { return pngData(t, 8), nil }
			if tc.ocr != "" {
				c.ImageOCR = func(context.Context, []byte) (string, error) { return tc.ocr, nil }
			}
			var calls int
			var first, upload string
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.Empty(t, in.ThreadID)
				require.False(t, in.Repair)
				if calls == 1 {
					r := guide(lookup(t, in).ID)
					r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。**\n\n" + tc.suffix
					return r, nil
				}
				var p struct {
					Images []codex.Option       `json:"images"`
					Site   catalog.Observations `json:"observations"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Len(t, p.Images, 1)
				require.Equal(t, upload, p.Images[0].MessageRef)
				require.Equal(t, tc.ocr == "", len(in.Images) == 1)
				if !tc.linked || (tc.confirm && calls == 2) {
					require.NotContains(t, in.Prompt, report)
					require.NotContains(t, in.Prompt, first)
					require.NotContains(t, in.Prompt, "7.0.29.2")
					return ask("affected_object", "请说明这张截图对应的设备。"), nil
				}
				require.Contains(t, in.Prompt, report)
				require.Len(t, p.Site, 1)
				require.Equal(t, "7.0.29.2", p.Site[0].Version)
				require.Equal(t, first, p.Site[0].Source)
				require.Equal(t, p.Images[0].ObjectRef, p.Site[0].ObjectRef)
				return ask("time", "请提供发生时间。"), nil
			})
			s := open(t, c)
			first = receive(t, s, message("report", "alice", report, now.UnixMilli())).TurnID
			process(t, s)
			status := "sent"
			if tc.name == "unknown-delivery" {
				status = "unknown"
			}
			d := deliver(t, s, status)
			require.True(t, d.Composed)
			require.Contains(t, d.Text, tc.suffix)
			now = now.Add(time.Second)
			m := message("upload", "alice", tc.caption, now.UnixMilli())
			m.Images = []ingress.Image{{Number: 1, Code: "screen"}}
			if tc.name == "other-user" {
				m.UserID = "bob"
			}
			if tc.name == "wrong-quote" {
				m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "other"
			}
			upload = receive(t, s, m).TurnID
			process(t, s)
			d = deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.Equal(t, tc.confirm, strings.Contains(d.Text, "同一台设备"), d.Text)
			if tc.confirm {
				now = now.Add(time.Second)
				receive(t, s, message("confirm", "alice", "同一台设备", now.UnixMilli()))
				process(t, s)
				d = deliver(t, s, "sent")
				require.Equal(t, 3, calls)
			}
			require.Equal(t, tc.linked, strings.Contains(d.Text, "发生时间"), d.Text)
		})
	}
}

func TestImageOwnerDuringProviderLimit(t *testing.T) {
	c := demoFixture(t, "", nil)
	now := time.UnixMilli(1000)
	c.Clock = func() time.Time { return now }
	c.Image = func(context.Context, string) ([]byte, error) { return pngData(t, 8), nil }
	const report = "NSAG 7.0.29.2，登录报错。"
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.Empty(t, in.ThreadID)
		if calls == 1 {
			return ask("screenshot", "请补充报错截图。"), nil
		}
		if calls == 4 {
			require.Empty(t, in.Images)
			require.NotContains(t, in.Prompt, report)
			return ask("product", "请说明产品。"), nil
		}
		require.Len(t, in.Images, 1)
		require.Equal(t, calls == 3, strings.Contains(in.Prompt, report))
		return codex.Result{}, codex.ErrProviderUsageLimit
	})
	s := open(t, c)
	var original string
	for i, txt := range []string{report, "", "同一台设备", "另一个问题"} {
		now = now.Add(time.Second)
		m := message(string(rune('a'+i)), "alice", txt, now.UnixMilli())
		if i == 1 {
			m.Images = []ingress.Image{{Number: 1, Code: "screen"}}
		}
		id := receive(t, s, m).TurnID
		if i == 0 {
			original = id
		}
		ok, err := s.Process(t.Context())
		require.True(t, ok)
		if i == 1 || i == 2 {
			require.ErrorIs(t, err, codex.ErrProviderUsageLimit)
		} else {
			require.NoError(t, err)
		}
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		if i == 1 || i == 2 {
			require.Contains(t, d.Text, "用量")
			require.Equal(t, i == 1, strings.Contains(d.Text, "同一台设备"))
		}
	}
	require.Equal(t, 4, calls)
	var count int64
	require.NoError(t, c.DB.Table("support_turns").Where("ticket_id=?", original).Count(&count).Error)
	require.Equal(t, int64(3), count)
}

// Use the read-only publication for a real, newly scoped Git lookup and
// original read. Only the model, incoming picture and delivery are fixtures.
func TestPublishedNSAGImageOwner(t *testing.T) {
	c := publishedPilot(t)(t)
	now := c.Clock()
	c.Clock = func() time.Time { return now }
	c.Image = func(context.Context, string) ([]byte, error) { return pngData(t, 5), nil }
	const report = "NSAG 7.0.29.2，反向代理后验证码无法显示，想核对 Host 设置。"
	const draft = "**先核对目标资源的设置。** 查看「后端 HTTP 参数 → HTTP 请求 → 自定义 Host 字段」的当前值。"
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.False(t, in.Repair)
		require.Empty(t, in.ThreadID)
		if calls == 1 {
			return ask("screenshot", "请补充当前页面的脱敏截图。"), nil
		}
		require.Len(t, in.Images, 1)
		if calls == 2 {
			require.NotContains(t, in.Prompt, report)
			require.NotContains(t, in.Prompt, `"observations"`)
			return ask("affected_object", "请说明这张图对应的设备。"), nil
		}
		require.Contains(t, in.Prompt, report)
		var p struct {
			Site catalog.Observations `json:"observations"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Len(t, p.Site, 1)
		o := p.Site[0]
		require.Equal(t, "7.0.29.2", o.Version)
		require.Equal(t, "nsag", o.ProductID)
		var result retrieval.Result
		query := map[string]any{"product_id": o.ProductID, "object_ref": o.ObjectRef, "query": "自定义 Host 字段"}
		require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_product_knowledge", query)), &result))
		require.Equal(t, o.Version, result.Version)
		for _, e := range result.Evidence {
			if !e.Readable {
				continue
			}
			var page struct {
				Passages []struct {
					ID   string `json:"evidence_id"`
					Text string
				}
			}
			args := map[string]any{"product_id": o.ProductID, "object_ref": o.ObjectRef, "document_id": e.DocumentID, "start": max(1, e.MatchStart)}
			require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "read_document", args)), &page))
			for _, part := range page.Passages {
				if strings.Contains(part.Text, "自定义 Host 字段") && strings.Contains(part.Text, "后端 HTTP 参数") {
					t.Logf("reopened scoped document product=%s version=%s title=%s", o.ProductID, o.Version, e.Title)
					r := guide(part.ID)
					r.AnswerItems[0].Text = draft
					return r, nil
				}
			}
		}
		t.Fatalf("no approved original for Host field among %d results", len(result.Evidence))
		return codex.Result{}, nil
	})
	s := open(t, c)
	for i, txt := range []string{report, "", "同一台设备"} {
		now = now.Add(time.Second)
		m := message(string(rune('a'+i)), "alice", txt, now.UnixMilli())
		if i == 1 {
			m.Images = []ingress.Image{{Number: 1, Code: "screen"}}
		}
		receive(t, s, m)
		process(t, s)
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		if i == 1 {
			require.Contains(t, d.Text, "同一台设备")
		}
		if i == 2 {
			require.True(t, d.Composed)
			require.Contains(t, d.Text, draft+"〔nsag · ")
		}
	}
	require.Equal(t, 3, calls)
	none(t, s)
}
