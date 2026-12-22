package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func pngData(t *testing.T, n uint8) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, 1, 1))
	im.Set(0, 0, color.RGBA{R: n, A: 255})
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, im))
	return b.Bytes()
}

func TestRecoverSecondDeviceAfterRestart(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	first, second := pngData(t, 1), pngData(t, 2)
	c.Image = func(_ context.Context, code string) ([]byte, error) {
		switch code {
		case "private-a":
			return first, nil
		case "private-b":
			return second, nil
		}
		t.Fatalf("unexpected download")
		return nil, nil
	}
	var oldFiles []string
	var options []codex.Option
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		require.NotContains(t, in.Prompt, "private-")
		require.NotContains(t, in.Prompt, "alice")
		require.Len(t, in.Images, 2)
		oldFiles = in.Images
		var p struct {
			Images []codex.Option `json:"images"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Len(t, p.Images, 2)
		options = p.Images
		options[0].Label = "第一台"
		options[1].Label = "第二台"
		require.NotEmpty(t, options[1].ObjectRef)
		require.Equal(t, 2, options[1].ImageNo)
		r := ask("affected_object", "哪台设备登录失败？第一台还是第二台？")
		r.AnswerItems[0].Options = options
		return r, nil
	})
	s := open(t, c)
	m := message("image", "alice", "登录失败", 900)
	m.Images = []ingress.Image{{Number: 1, Code: "private-a"}, {Number: 2, Code: "private-b"}}
	receive(t, s, m)
	process(t, s)
	for _, path := range oldFiles {
		_, err := os.Stat(path)
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	deliver(t, s, "sent")
	c.Image = nil
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		var p struct {
			Previous struct {
				Original string       `json:"original"`
				Selected codex.Option `json:"selected"`
			} `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Equal(t, "登录失败", p.Previous.Original)
		require.Equal(t, options[1], p.Previous.Selected)
		require.Len(t, in.Images, 1)
		data, err := os.ReadFile(in.Images[0])
		require.NoError(t, err)
		require.Equal(t, second, data)
		return ask("time", "故障时间？"), nil
	})
	s = open(t, c)
	receive(t, s, message("answer", "alice", "第二台", 1100))
	process(t, s)
}

func TestQuotedShortReplyRequiresCurrentReceipt(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var calls []codex.Input
	var quoteEvents []a.Diagnostic
	var replies []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "reply_context" {
			replies = append(replies, d.Outcome)
		}
		if d.Stage == "quote_context" {
			quoteEvents = append(quoteEvents, d)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls = append(calls, in)
		return ask("fault_time", "故障发生在什么时候？"), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, receipt, quoted, text, outcome string
	}{
		{"no-receipt", "", "bot-reply", "右上角显示的是 7.0。", "missing_receipt"},
		{"no-source", "bot-reply", "", "第二台", "missing_reference"},
		{"other", "bot-reply", "older", "按上述步骤排查后仍报错", "other_message"},
		{"sender", "bot-reply", "bot-reply", "今天上午十点", "unverified_sender"},
		{"transfer", "", "bot-reply", "请转研发", "missing_receipt"},
		{"transfer-product", "", "bot-reply", "NSAG 请通知研发。", "missing_receipt"},
		{"expired", "bot-reply", "bot-reply", "今天上午十点", "stale"},
		{"confirmed", "bot-reply", "bot-reply", "今天上午十点", "verified"},
		{"new-topic", "bot-reply", "bot-reply", "另一个问题，NSAG 代理发布后要怎么验证？", "verified"},
		{"independent", "", "bot-reply", "NSAG 管理端页面能否作为反向代理资源发布出去？", "missing_receipt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, quoteEvents, replies = nil, nil, nil
			receive(t, s, message("q-"+tc.name, tc.name, "NSAG 代理出现异常", 900))
			process(t, s)
			ok, err := s.Deliver(context.Background(), func(_ context.Context, d a.Delivery) a.Confirmation {
				return a.Confirmation{Status: "sent", MessageID: tc.receipt}
			})
			require.NoError(t, err)
			require.True(t, ok)
			require.Len(t, calls, 1)
			m := message("a-"+tc.name, tc.name, tc.text, 1100)
			if tc.name == "expired" {
				m.CreatedAt += (11 * time.Minute).Milliseconds()
			}
			m.Quoted, m.ReplyToBot, m.QuotedID = true, tc.name != "sender", tc.quoted
			m.QuotedText = "不可信引文"
			receive(t, s, m)
			process(t, s)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			switch tc.name {
			case "confirmed":
				require.Len(t, calls, 2)
				require.Contains(t, calls[1].Prompt, "previous_case")
				require.Equal(t, []string{"independent", "continued"}, replies)
			case "independent", "new-topic":
				require.Equal(t, []string{"independent", "independent"}, replies)
				require.Len(t, calls, 2)
				require.NotContains(t, calls[1].Prompt, "previous_case")
				require.NotContains(t, calls[1].Prompt, "不可信引文")
			default:
				require.Len(t, calls, 1)
				require.Contains(t, d.Text, "原问题和补充信息")
				require.Equal(t, []string{"independent"}, replies)
			}
			require.Len(t, quoteEvents, 1)
			require.Equal(t, a.Diagnostic{Turn: quoteEvents[0].Turn, Stage: "quote_context", Outcome: tc.outcome}, quoteEvents[0])
		})
	}
}

func TestPendingQuestionNeedsMatchingDelivery(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var got codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		got = in
		return ask("fault_time", "故障发生在什么时候？"), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		user, status, text, quoted string
		created                    int64
		match                      bool
	}{
		{"ok", "sent", "今天上午十点", "", 1100, true},
		{"punctuation", "sent", "今天上午十点左右。", "", 1100, true},
		{"question", "sent", "今天上午十点左右？", "", 1100, false},
		{"unrelated", "sent", "今天上午十点左右。另一个问题是证书。", "", 1100, false},
		{"quote", "sent", "今天上午十点", "out-q-quote", 1100, true},
		{"unknown", "unknown", "今天上午十点", "", 1100, false},
		{"rejected", "failed", "今天上午十点", "", 1100, false},
		{"old", "sent", "今天上午十点", "", 950, false},
		{"boundary", "sent", "今天上午十点", "", 1000 + (10 * time.Minute).Milliseconds(), true},
		{"expired", "sent", "今天上午十点", "", 1001 + (10 * time.Minute).Milliseconds(), false},
		{"ambiguous", "sent", "功能用不了", "", 1100, false},
		{"other", "sent", "今天上午十点", "out-q-ok", 1100, false},
	} {
		receive(t, s, message("q-"+tc.user, tc.user, "NSAG 登录失败", 900))
		process(t, s)
		deliver(t, s, tc.status)
		m := message("a-"+tc.user, tc.user, tc.text, tc.created)
		if tc.quoted != "" {
			m.Quoted = true
			m.ReplyToBot = true
			m.QuotedID = tc.quoted
			m.QuotedText = "敏感引文"
		}
		receive(t, s, m)
		process(t, s)
		require.NotContains(t, got.Prompt, "敏感引文")
		if tc.match {
			require.Contains(t, got.Prompt, "NSAG 登录失败", tc.user)
			require.Equal(t, "thread", got.ThreadID)
		} else {
			require.NotContains(t, got.Prompt, "NSAG 登录失败", tc.user)
			require.Empty(t, got.ThreadID)
		}
		deliver(t, s, "sent")
	}
}

func TestReportedStatusTimeMatchesOnlyThePendingFault(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Products = pair(t)
	c.ComposeGuidance = true
	var got codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		got = in
		return ask("time", "请说明出现时间。"), nil
	})
	s := open(t, c)
	for i, tc := range []struct {
		report, answer string
		want           bool
	}{
		{"访问应用时返回 502。", "刚才那个 502 只在下午出现。", true},
		{"登录后返回 403。", "刚才的 403 只在上午出现。", true},
		{"访问应用时返回 502。", "刚才那个 503 只在下午出现。", false},
		{"接口返回 502，另一个接口返回 403。", "刚才那个 502 只在下午出现。", false},
		{"端口 502 不通。", "刚才那个 502 只在下午出现。", false},
		{"工单 #1502。", "刚才那个 502 只在下午出现。", false},
		{"访问应用时返回 502。", "刚才那个 502 只在下午出现。另一个问题是 CA。", false},
		{"访问应用时返回 502。", "下午。", false},
	} {
		user := strconv.Itoa(i)
		receive(t, s, message("q-"+user, user, "NSAG 7.0.29.2，"+tc.report, 900))
		process(t, s)
		deliver(t, s, "sent")
		receive(t, s, message("a-"+user, user, tc.answer, 1100))
		process(t, s)
		require.Equal(t, tc.want, strings.Contains(got.Prompt, `"previous_case"`), tc.answer)
		require.Equal(t, tc.want, strings.Contains(got.Prompt, "7.0.29.2"), tc.answer)
		deliver(t, s, "sent")
	}
}

func TestMissingImagesKeepTheirSlots(t *testing.T) {
	c := setup(t)
	valid := pngData(t, 4)
	c.Image = func(_ context.Context, code string) ([]byte, error) {
		require.Contains(t, []string{"one", "three", "broken"}, code)
		if code == "broken" {
			return []byte("broken"), nil
		}
		return valid, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Len(t, in.Images, 2)
		require.Contains(t, in.Prompt, `"image_no":3`)
		require.Contains(t, in.Prompt, `"missing_images":[2,4,5]`)
		return ask("product", "哪个产品？"), nil
	})
	s := open(t, c)
	m := message("images", "anna", "有图", 1)
	m.QuotedImages = []ingress.Image{{Number: 1, Code: "quoted"}}
	m.Images = []ingress.Image{{Number: 1, Code: "one"}, {Number: 2}, {Number: 3, Code: "three"}, {Number: 4, Code: "broken"}, {Number: 5, Code: "extra"}}
	receive(t, s, m)
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "2、4、5")
}

func TestConsumedQuestionCannotBeFilledTwiceAfterLostReceipt(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		switch calls {
		case 1:
			return ask("fault_time", "什么时间出现？"), nil
		case 2:
			require.Contains(t, in.Prompt, "旧问题")
			return ask("version", "补充版本？"), nil
		default:
			require.Empty(t, in.ThreadID)
			require.NotContains(t, in.Prompt, "旧问题")
			require.NotContains(t, in.Prompt, "previous_case")
			return ask("product", "产品？"), nil
		}
	})
	s := open(t, c)
	for i, text := range []string{"旧问题", "今天上午十点", "昨天上午九点"} {
		receive(t, s, message(text, "user", text, int64(900+i*200)))
		process(t, s)
		if i == 1 {
			deliver(t, s, "unknown")
		} else {
			deliver(t, s, "sent")
		}
	}
}

func TestFeedbackAfterGuidanceRetainsOnlyUserContext(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Knowledge = fixture(t)
	var got codex.Input
	var evidence string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		got = in
		var p struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message == "今天上午十点" {
			evidence = lookup(t, in).ID
			return guide(evidence), nil
		}
		return ask("fault_time", "什么时候发生？"), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		user, text, quote string
		match             bool
	}{
		{"reply", "按上述步骤排查后仍报错", "out-time-reply", true},
		{"explicit", "按你刚才说的步骤处理后，仍然失败。", "", true},
		{"step", "刚才第 2 步做了，还是 502", "", true},
		{"unclear", "还是不行", "", false},
		{"other", "按上述步骤排查后仍报错", "out-time-reply", false},
		{"topic", "按上述步骤排查后仍报错，另外 CA 怎么升级？", "out-time-topic", false},
		{"reset", "按上述步骤排查后仍报错", "out-time-reset", false},
		{"lost", "按上述步骤排查后仍报错", "", false},
	} {
		t.Run(tc.user, func(t *testing.T) {
			receive(t, s, message("q-"+tc.user, tc.user, "NSAG 登录失败", 900))
			process(t, s)
			deliver(t, s, "sent")
			receive(t, s, message("time-"+tc.user, tc.user, "今天上午十点", 1100))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "系统诊断页")
			switch tc.user {
			case "reset":
				receive(t, s, message("reset", tc.user, "/new", 1150))
				deliver(t, s, "sent")
			case "lost":
				receive(t, s, message("lost-reply", tc.user, "其他问题", 1150))
				process(t, s)
				deliver(t, s, "unknown")
			}
			m := message("a-"+tc.user, tc.user, tc.text, 1200)
			if tc.quote != "" {
				m.Quoted, m.ReplyToBot, m.QuotedID, m.QuotedText = true, true, tc.quote, "不可信引文"
			}
			receive(t, s, m)
			process(t, s)
			deliver(t, s, "sent")
			require.Empty(t, got.ThreadID)
			require.NotContains(t, got.Prompt, evidence)
			require.NotContains(t, got.Prompt, "系统诊断页")
			require.NotContains(t, got.Prompt, "不可信引文")
			if tc.match {
				require.Contains(t, got.Prompt, "NSAG 登录失败")
				require.Contains(t, got.Prompt, "今天上午十点")
			} else {
				require.NotContains(t, got.Prompt, "previous_case")
			}
		})
	}
}

func TestRequestedScreenshotUsesFreshThreadAndCurrentImage(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Products = pair(t)
	c.Image = func(_ context.Context, code string) ([]byte, error) {
		if code == "old" {
			return pngData(t, 1), nil
		}
		return pngData(t, 2), nil
	}
	var got codex.Input
	var label, question string
	c.ImageText = func(context.Context, []byte) (string, error) { return label, nil }
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		got = in
		if label != "" {
			require.Len(t, in.Images, 1)
			data, err := os.ReadFile(in.Images[0])
			require.NoError(t, err)
			require.Equal(t, pngData(t, 2), data)
		}
		return ask("details", question), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		user, text, quote, product string
		match                      bool
	}{
		{"reply", "", "out-q-reply", "NSAG", true},
		{"linked", "按刚才要求补充截图", "", "NSAG", true},
		{"alone", "", "", "NSAG", false},
		{"vague", "看图", "", "NSAG", false},
		{"other", "按刚才要求补充截图", "out-q-reply", "NSAG", false},
		{"changed", "按刚才要求补充截图", "", "CA", false},
		{"topic", "问另一个问题", "out-q-topic", "NSAG", false},
		{"unrequested", "按刚才要求补充截图", "", "NSAG", false},
	} {
		t.Run(tc.user, func(t *testing.T) {
			label, question = "", "请补充脱敏报错截图。"
			if tc.user == "unrequested" {
				question = "故障发生时间？"
			}
			m := message("q-"+tc.user, tc.user, "NSAG 7.0.28 登录失败", 900)
			m.Images = []ingress.Image{{Number: 1, Code: "old"}}
			receive(t, s, m)
			process(t, s)
			require.Equal(t, question, deliver(t, s, "sent").Text)
			label = tc.product
			m = message("a-"+tc.user, tc.user, tc.text, 1100)
			m.Images = []ingress.Image{{Number: 1, Code: "current"}}
			if tc.quote != "" {
				m.Quoted, m.ReplyToBot, m.QuotedID = true, true, tc.quote
			}
			receive(t, s, m)
			process(t, s)
			deliver(t, s, "sent")
			require.Empty(t, got.ThreadID)
			if tc.match {
				require.Contains(t, got.Prompt, "NSAG 7.0.28 登录失败")
				require.Contains(t, got.Prompt, `"observed_version":"7.0.28"`)
			} else {
				require.NotContains(t, got.Prompt, "previous_case")
				require.NotContains(t, got.Prompt, "7.0.28")
			}
		})
	}
}

func TestRequestedScreenshotWithoutProductKeepsOnlyQuestion(t *testing.T) {
	cfg := setup(t)
	cfg.Clock = func() time.Time { return time.UnixMilli(1000) }
	cfg.Products = pair(t)
	cfg.Image = func(_ context.Context, code string) ([]byte, error) {
		if code == "missing" {
			return nil, os.ErrNotExist
		}
		return pngData(t, 1), nil
	}
	for _, tc := range []struct {
		name, code, label string
	}{
		{"no-ocr", "current", ""},
		{"empty-ocr", "current", ""},
		{"unidentified", "current", "连接超时"},
		{"download-failed", "missing", "NSAG"},
		{"partial-download", "missing", "NSAG 7.0.29"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := cfg
			if tc.name != "no-ocr" {
				c.ImageText = func(context.Context, []byte) (string, error) { return tc.label, nil }
			}
			var got codex.Input
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				got = in
				return ask("screenshot", "请补充脱敏报错截图。"), nil
			})
			s := open(t, c)
			receive(t, s, message("q-"+tc.name, tc.name, "NSAG 7.0.28 登录失败", 900))
			process(t, s)
			deliver(t, s, "sent")
			m := message("a-"+tc.name, tc.name, "按刚才要求补充截图", 1100)
			m.Images = []ingress.Image{{Number: 1, Code: tc.code}}
			if tc.name == "partial-download" {
				m.Images = append(m.Images, ingress.Image{Number: 2, Code: "current"})
			}
			receive(t, s, m)
			process(t, s)
			deliver(t, s, "sent")
			require.Empty(t, got.ThreadID)
			require.Contains(t, got.Prompt, `"original":"NSAG 7.0.28 登录失败"`)
			if tc.name == "partial-download" {
				require.Contains(t, got.Prompt, `"observed_version":"7.0.29"`)
				require.NotContains(t, got.Prompt, `"observed_version":"7.0.28"`)
			} else {
				require.NotContains(t, got.Prompt, `"observations"`)
			}
			if tc.code == "missing" {
				require.Contains(t, got.Prompt, `"missing_images":[1]`)
			} else {
				require.Len(t, got.Images, 1)
			}
		})
	}
}
