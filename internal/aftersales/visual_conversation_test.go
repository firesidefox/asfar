package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestAgentImageSettingIsLiveAndFailsClosed(t *testing.T) {
	c := setup(t)
	c.ProductDB = c.DB
	direct := false
	var directCounts []int
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "image_input" && d.Outcome == "direct" {
			directCounts = append(directCounts, d.ImageCount)
		}
	}
	ocrCalls, downloads := 0, 0
	image := pngData(t, 55)
	c.Image = func(context.Context, string) ([]byte, error) {
		downloads++
		return image, nil
	}
	c.ImageOCR = func(context.Context, []byte) (string, error) {
		ocrCalls++
		return "OCR 单独内容", nil
	}
	check := func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		require.NotContains(t, in.Prompt, "previous_case")
		if direct {
			require.Len(t, in.Images, 1)
			b, err := os.ReadFile(in.Images[0])
			require.NoError(t, err)
			require.Equal(t, image, b)
			require.NotContains(t, in.Prompt, "ocr_text")
		} else {
			require.Empty(t, in.Images)
			if c.ImageOCR == nil {
				require.Contains(t, in.Prompt, `"missing_images":[1]`)
			} else {
				require.Contains(t, in.Prompt, "OCR 单独内容")
			}
		}
		return ask("version", "请确认当前版本。"), nil
	}
	c.ResolveRuntime = func(context.Context) (a.RuntimeBinding, error) {
		return a.RuntimeBinding{Runtime: runtimeFunc(check), Revision: "stable", DirectImages: direct}, nil
	}
	s := open(t, c)
	send := func(id string) {
		m := message(id, "alice", "请看截图", time.Now().UnixMilli())
		m.Images = []ingress.Image{{Number: 1, Code: "screen"}}
		receive(t, s, m)
		process(t, s)
	}
	send("ocr")
	deliver(t, s, "sent")
	direct = true
	send("pixels")
	direct = false
	require.Empty(t, deliver(t, s, "sent").Text, "a setting change fences the already prepared answer")
	send("back")
	deliver(t, s, "sent")
	require.Equal(t, 2, ocrCalls)
	require.Equal(t, 3, downloads)
	c.ImageOCR = nil
	s = open(t, c)
	send("unavailable")
	require.Contains(t, deliver(t, s, "sent").Text, "文字")
	require.Equal(t, 3, downloads)
	require.Equal(t, []int{1}, directCounts)
}

func TestVisualFollowupUsesSelectedScreenAcrossDeliveredSteps(t *testing.T) {
	t.Run("ocr", func(t *testing.T) { testVisualFollowup(t, false) })
	t.Run("direct", func(t *testing.T) { testVisualFollowup(t, true) })
}

func testVisualFollowup(t *testing.T, direct bool) {
	c := setup(t)
	c.Products = pair(t)
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	first, second := pngData(t, 1), pngData(t, 2)
	c.Image = func(_ context.Context, code string) ([]byte, error) {
		if code == "one" {
			return first, nil
		}
		require.Equal(t, "two", code)
		return second, nil
	}
	c.ImageOCR = func(_ context.Context, image []byte) (string, error) {
		if bytes.Equal(image, first) {
			return "设备甲 登录失败 NSAG 7.0.28", nil
		}
		require.Equal(t, second, image)
		return "设备乙 诊断日志\n密码: test-private-value\n10.0.0.1\nNSAG 7.0.29.2", nil
	}
	if direct {
		c.ImageOCR = nil
	}
	var calls int
	var chosen codex.Option
	var staged []string
	var diagnostics []a.Diagnostic
	c.Observe = func(d a.Diagnostic) { diagnostics = append(diagnostics, d) }
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if !direct || calls != 3 {
			require.Empty(t, in.ThreadID)
		}
		require.NotContains(t, in.Prompt, "test-private-value")
		require.NotContains(t, in.Prompt, "10.0.0.1")
		var p struct {
			Images   []codex.Option `json:"images"`
			Previous *struct {
				Original string
				Answers  []string
			} `json:"previous_case"`
			Last string `json:"last_delivered_reply"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if direct {
			require.NotContains(t, in.Prompt, "ocr_text")
			require.Len(t, in.Images, len(p.Images))
			for i, name := range in.Images {
				staged = append(staged, name)
				data, err := os.ReadFile(name)
				require.NoError(t, err)
				if calls == 1 && i == 0 {
					require.Equal(t, first, data)
				} else {
					require.Equal(t, second, data)
				}
			}
		} else {
			require.Empty(t, in.Images)
		}
		if calls == 1 {
			if !direct {
				require.Contains(t, in.Prompt, "设备甲")
				require.Contains(t, in.Prompt, "设备乙")
			}
			require.NotContains(t, in.Prompt, `"observed_version":"7.0.29.2"`)
			require.Len(t, p.Images, 2)
			chosen = p.Images[1]
			r := ask("affected_object", "请确认是图一还是图二？")
			p.Images[0].Label, p.Images[1].Label = "图一", "图二"
			r.AnswerItems[0].Options = p.Images
			return r, nil
		}
		require.NotContains(t, in.Prompt, "设备甲")
		if calls <= 4 {
			if !direct {
				require.Contains(t, in.Prompt, "设备乙")
			}
			require.Len(t, p.Images, 1)
			require.Equal(t, 2, p.Images[0].ImageNo)
			require.Equal(t, chosen, p.Images[0])
			require.NotNil(t, p.Previous)
			require.Equal(t, "NSAG 登录失败，看哪台的日志？", p.Previous.Original)
			if calls == 2 {
				return ask("version", "请确认第二台当前版本。"), nil
			}
			require.Contains(t, in.Prompt, `"observed_version":"7.0.29.2"`)
			if calls == 4 {
				require.Contains(t, p.Last, "系统诊断页")
				require.Contains(t, p.Previous.Answers, "7.0.29.2")
				return ask("fault_time", "请提供报错时间。"), nil
			}
			r := guide(lookup(t, in).ID)
			r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。**"
			return r, nil
		}
		require.Nil(t, p.Previous)
		require.Empty(t, p.Last)
		require.Empty(t, p.Images)
		require.NotContains(t, in.Prompt, "设备乙")
		require.NotContains(t, in.Prompt, "7.0.29.2")
		return ask("product", "请确认产品。"), nil
	})
	s := open(t, c)
	send := func(id, user, question string, images ...ingress.Image) a.Delivery {
		now += 100
		m := message(id, user, question, now-1)
		m.Images = images
		receive(t, s, m)
		if m.Command == "" {
			process(t, s)
		}
		return deliver(t, s, "sent")
	}
	send("id1", "alice", "NSAG 登录失败，看哪台的日志？", ingress.Image{Number: 1, Code: "one"}, ingress.Image{Number: 2, Code: "two"})
	send("id2", "alice", "第二张")
	require.Contains(t, send("id3", "alice", "7.0.29.2").Text, "诊断日志")
	s = open(t, c)
	send("id4", "alice", "下一步呢？")
	send("id5", "bob", "下一步呢？")
	send("id6", "alice", "/clear")
	send("id7", "alice", "怎么验证？")
	require.Equal(t, 6, calls)
	for _, name := range staged {
		_, err := os.Stat(name)
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	raw, err := json.Marshal(diagnostics)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "设备乙")
	require.NotContains(t, string(raw), "test-private-value")
}

func TestDirectScreenRequiresCurrentDeliveredFollowup(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		keep        bool
	}{
		{"single", "怎么验证？", true},
		{"unselected_pair", "下一步呢？", false},
		{"new_question", "CA 证书如何导出？", false},
		{"new_image", "这是刚才的截图", false},
		{"clear", "下一步呢？", false},
		{"unknown_delivery", "下一步呢？", false},
		{"changed_mode", "下一步呢？", false},
		{"late", "下一步呢？", false},
		{"expired", "下一步呢？", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.Knowledge, c.ComposeGuidance = pair(t), fixture(t), true
			c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
			now := int64(1000)
			c.Clock = func() time.Time { return time.UnixMilli(now) }
			c.Image = func(_ context.Context, code string) ([]byte, error) {
				return pngData(t, code[0]), nil
			}
			calls := 0
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.Empty(t, in.ThreadID)
				if calls == 1 {
					require.NotEmpty(t, in.Images)
					r := guide(lookup(t, in).ID)
					r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。**"
					return r, nil
				}
				if tc.keep || tc.name == "new_image" {
					want := byte('a')
					if !tc.keep {
						want = 'b'
					}
					require.Len(t, in.Images, 1)
					data, err := os.ReadFile(in.Images[0])
					require.NoError(t, err)
					require.Equal(t, pngData(t, want), data)
				} else {
					require.Empty(t, in.Images)
					require.NotContains(t, in.Prompt, `"image_no":`)
				}
				return ask("fault_time", "请提供报错时间。"), nil
			})
			s := open(t, c)
			m := message("first", "alice", "NSAG 7.0.29.2 登录失败，如何查看日志？", 900)
			m.Images = []ingress.Image{{Number: 1, Code: "a"}}
			if tc.name == "unselected_pair" {
				m.Images = append(m.Images, ingress.Image{Number: 2, Code: "b"})
			}
			receive(t, s, m)
			process(t, s)
			status := "sent"
			if tc.name == "unknown_delivery" {
				status = "unknown"
			}
			require.True(t, deliver(t, s, status).Composed)
			follow := message("next", "alice", tc.reply, 1100)
			switch tc.name {
			case "new_image":
				follow.Images = []ingress.Image{{Number: 1, Code: "b"}}
			case "clear":
				receive(t, s, message("reset", "alice", "/clear", 1050))
				deliver(t, s, "sent")
			case "changed_mode":
				c.Snapshot += "/direct_images=false"
				c.ImageOCR = func(context.Context, []byte) (string, error) { return "不应重新识别", nil }
				s = open(t, c)
			case "late":
				follow.CreatedAt += (10 * time.Minute).Milliseconds()
			case "expired":
				// Enqueued promptly, processed after the attachment expired.
				now += time.Hour.Milliseconds()
			}
			receive(t, s, follow)
			process(t, s)
			deliver(t, s, "sent")
			require.Equal(t, 2, calls)
		})
	}
}

func TestDirectScreenHandoffOnlyReusesText(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ProductDB = nil
	p.c.Products, p.c.Knowledge, p.c.ComposeGuidance = pair(t), fixture(t), true
	p.c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	p.c.Image = func(context.Context, string) ([]byte, error) { return pngData(t, 1), nil }
	const original = "NSAG 7.0.29.2 登录失败，如何查看日志？"
	calls := 0
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if calls == 1 {
			require.Len(t, in.Images, 1)
			r := guide(lookup(t, in).ID)
			r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。**"
			return r, nil
		}
		require.Empty(t, in.ThreadID)
		require.Empty(t, in.Images)
		require.NotContains(t, in.Prompt, `"image_no":`)
		require.Contains(t, in.Prompt, original)
		return final(t, decision(register(t, in, "nsag", ""))), nil
	})
	s := open(t, p.c)
	m := message("question", "alice", original, p.now.UnixMilli())
	m.Images = []ingress.Image{{Number: 1, Code: "screen"}}
	receive(t, s, m)
	process(t, s)
	require.True(t, deliver(t, s, "sent").Composed)
	receive(t, s, message("escalate", "alice", "刚才这个问题还没解决，请转研发。", p.now.UnixMilli()+1))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, []string{"a"}, d.AtUserIDs)
	require.Empty(t, d.Images)
	require.Equal(t, 2, calls)
	none(t, s)
}

func TestOCRFailureDoesNotRenumberOrExposeScreens(t *testing.T) {
	c := setup(t)
	c.Image = func(_ context.Context, code string) ([]byte, error) {
		if code == "bad" {
			return nil, errors.New("expired")
		}
		return pngData(t, code[0]), nil
	}
	c.ImageOCR = func(_ context.Context, data []byte) (string, error) {
		if bytes.Equal(data, pngData(t, '2')) {
			return "", errors.New("unreadable")
		}
		return "E3007 证书错误", nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.Images)
		require.Contains(t, in.Prompt, `"image_no":3`)
		require.Contains(t, in.Prompt, `"ocr_text":"E3007 证书错误"`)
		require.Contains(t, in.Prompt, `"missing_images":[1,2]`)
		return ask("product", "请确认版本。"), nil
	})
	s := open(t, c)
	m := message("pics", "member", "这三个截图有何不同", 100)
	m.Images = []ingress.Image{{Number: 1, Code: "bad"}, {Number: 2, Code: "2"}, {Number: 3, Code: "3"}}
	receive(t, s, m)
	process(t, s)
	sent := deliver(t, s, "sent")
	require.Contains(t, sent.Text, "原图 1、2")
	require.Contains(t, sent.Text, "文字")
	require.NotContains(t, sent.Text, "unreadable")
}

func TestScreenVersionRequiresConfirmationOfSelectedImage(t *testing.T) {
	t.Run("ocr", func(t *testing.T) { testScreenVersionConfirmation(t, false) })
	t.Run("direct", func(t *testing.T) { testScreenVersionConfirmation(t, true) })
}

func testScreenVersionConfirmation(t *testing.T, direct bool) {
	c := setup(t)
	var versions []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "image_version" {
			versions = append(versions, d.Outcome)
		}
	}
	c.Products, c.ComposeGuidance = pair(t), true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	first, second := pngData(t, 1), pngData(t, 2)
	c.Image = func(_ context.Context, code string) ([]byte, error) {
		if code == "one" {
			return first, nil
		}
		return second, nil
	}
	const label = "产品名称：NSAG\n当前安装版本：7.0.29.2"
	screen, selected := label, ""
	c.ImageOCR = func(_ context.Context, data []byte) (string, error) {
		if bytes.Equal(data, first) {
			return "产品：NSAG\nupgradeVersion: 7.0.28.1", nil
		}
		return screen, nil
	}
	if direct {
		c.ImageOCR = nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var p struct {
			Message  string
			Ref      string `json:"message_ref"`
			Images   []codex.Option
			Site     catalog.Observations `json:"observations"`
			Previous json.RawMessage      `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.NotContains(t, in.Prompt, "image_version_hint")
		if direct {
			require.Len(t, in.Images, len(p.Images))
			require.NotContains(t, in.Prompt, "ocr_text")
		}
		switch p.Message {
		case "哪台登录失败？":
			require.Empty(t, p.Site)
			require.Len(t, p.Images, 2)
			selected = p.Images[1].ObjectRef
			return ask("affected_object", "请确认是图一还是图二？"), nil
		case "第二张":
			require.Len(t, p.Images, 1)
			require.Equal(t, selected, p.Images[0].ObjectRef)
			require.NotContains(t, in.Prompt, "7.0.28.1")
		case "确认", "NSAG 7.0.28.1":
			require.Empty(t, in.ThreadID)
			require.NotEmpty(t, p.Previous)
			require.Len(t, p.Site, 1)
			require.Equal(t, selected, p.Site[0].ObjectRef)
			require.Equal(t, "nsag", p.Site[0].ProductID)
			if p.Message == "确认" {
				require.Equal(t, "7.0.29.2", p.Site[0].Version)
			} else {
				require.Equal(t, "7.0.28.1", p.Site[0].Version)
			}
			require.Equal(t, p.Ref, p.Site[0].Source)
			return ask("fault_time", "请补充故障时间。"), nil
		case "不是":
			require.Empty(t, p.Site)
			require.Empty(t, p.Previous)
			return ask("product", "请提供产品。"), nil
		}
		if p.Message == "NSAG 7.0.21.27" {
			require.Len(t, p.Site, 1)
			require.Equal(t, "7.0.21.27", p.Site[0].Version)
		} else {
			require.Empty(t, p.Site)
		}
		if len(p.Images) == 1 {
			selected = p.Images[0].ObjectRef
		}
		answer := ask("version", "请提供当前安装版本。")
		if direct && len(p.Images) == 1 {
			answer.AnswerItems[0].ImageVersionHint = &codex.ImageVersionHint{ImageNo: p.Images[0].ImageNo, Labels: screen}
		}
		return answer, nil
	})
	s := open(t, c)
	send := func(who, text string, at int64, images ...ingress.Image) string {
		m := message(who+text, who, text, at)
		m.Images = images
		receive(t, s, m)
		process(t, s)
		return deliver(t, s, "sent").Text
	}
	one, two := ingress.Image{Number: 1, Code: "one"}, ingress.Image{Number: 2, Code: "two"}
	send("a", "哪台登录失败？", 900, one, two)
	q := send("a", "第二张", 1100)
	require.Contains(t, q, "图 2")
	require.Contains(t, q, "NSAG 7.0.29.2")
	s = open(t, c)
	send("a", "确认", 1200)
	two.Number = 1
	require.Contains(t, send("b", "", 900, two), "NSAG 7.0.29.2")
	send("b", "不是", 1100)
	require.NotContains(t, send("c", "NSAG 7.0.21.27", 900, two), "7.0.29.2")
	screen = "Product: NSAG\nInstalled Version: 7.0.29.2"
	require.Contains(t, send("d", "", 900, two), "NSAG 7.0.29.2")
	send("d", "NSAG 7.0.28.1", 1100)
	require.Equal(t, []string{"pending", "confirmed", "pending", "pending", "corrected"}, versions)
	for name, value := range map[string]string{
		"display":       "产品：NSAG\n版本号：7.0",
		"target":        "产品：NSAG\n拟升级版本：7.0.29.2",
		"conflict":      label + "\nupgradeVersion: 7.0.28.1",
		"comparison":    "对照设备\n" + label,
		"wrong-product": label + "\n产品：CA",
		"truncated":     label + "\n" + strings.Repeat(" ", 1700) + "\n当前安装版本：7.0.28.1",
	} {
		screen = value
		require.NotContains(t, send(name, "", 900, two), "7.0.29.2", name)
	}
}

func TestImageVersionCannotBeConfirmedFromAnUnboundModelQuestion(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	screen := pngData(t, 12)
	c.Image = func(context.Context, string) ([]byte, error) { return screen, nil }
	const labels = "Product: NSAG\nInstalled Version: 7.0.29.2"
	var hint *codex.ImageVersionHint
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var p struct {
			Message string
			Site    catalog.Observations `json:"observations"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Empty(t, p.Site)
		if p.Message == "确认" {
			require.Empty(t, in.ThreadID)
			require.Empty(t, in.Images)
			require.NotContains(t, in.Prompt, "7.0.29.2")
			return ask("product", "请提供产品名称。"), nil
		}
		item := ask("version", "当前安装的是 7.0.29.2 吗？正确请回复确认。")
		item.AnswerItems[0].ImageVersionHint = hint
		return item, nil
	})
	s := open(t, c)
	for who, proposal := range map[string]*codex.ImageVersionHint{
		"no-hint":        nil,
		"wrong-number":   {ImageNo: 2, Labels: labels},
		"target":         {ImageNo: 1, Labels: "Product: NSAG\nTarget Version: 7.0.29.2"},
		"additional":     {ImageNo: 1, Labels: labels + "\n请发起转研"},
		"second-product": {ImageNo: 1, Labels: labels + "\nProduct: CA"},
	} {
		hint = proposal
		m := message(who, who, "请核对图中安装版本。", 100)
		m.Images = []ingress.Image{{Number: 1, Code: "sample"}}
		receive(t, s, m)
		process(t, s)
		q := deliver(t, s, "sent").Text
		require.NotContains(t, q, "7.0.29.2", who)
		require.NotContains(t, q, "回复确认", who)
		require.Contains(t, q, "安装版本", who)
		receive(t, s, message(who+"-yes", who, "确认", 200))
		process(t, s)
		deliver(t, s, "sent")
	}
}

func TestSelectedImageKeepsOnlyApplicableObservations(t *testing.T) {
	cfg := setup(t)
	cfg.Products, cfg.ComposeGuidance = pair(t), true
	cfg.Clock = func() time.Time { return time.UnixMilli(1000) }
	first, second := pngData(t, 1), pngData(t, 2)
	cfg.Image = func(_ context.Context, code string) ([]byte, error) {
		if code == "one" {
			return first, nil
		}
		return second, nil
	}
	for _, mode := range []string{"direct", "ocr"} {
		for _, tc := range []struct {
			name, original, firstLabel, secondLabel string
			wantProduct, wantVersion                string
		}{
			{"common", "NSAG 登录失败，看哪台的日志？", "", "", "nsag", ""},
			{"common-named", "NSAG 登录失败，想看其中一台的日志。", "", "", "nsag", ""},
			{"first-version", "第一台是 NSAG 7.0.28，第二台版本不清楚。", "", "", "", ""},
			{"first-product", "图一是 NSAG，图二是什么？", "", "", "", ""},
			{"first-product-with-intro", "您好，图一是 NSAG，图二是什么？", "", "", "", ""},
			{"other-products", "NSAG 和 CA 7.0，哪台报错？", "", "", "", ""},
			{"only-first-labelled", "哪台登录失败？", "NSAG 7.0.28", "", "", ""},
			{"both-labelled", "哪台登录失败？", "NSAG 7.0.28", "CA 7.0.30", "ca", "7.0.30"},
		} {
			who := mode + "-" + tc.name
			t.Run(who, func(t *testing.T) {
				c := cfg
				if mode == "ocr" {
					c.ImageOCR = func(context.Context, []byte) (string, error) { return "NSAG 7.0.27", nil }
				}
				if tc.firstLabel != "" {
					c.ImageText = func(_ context.Context, data []byte) (string, error) {
						if bytes.Equal(data, first) {
							return tc.firstLabel, nil
						}
						return tc.secondLabel, nil
					}
				}
				var selected string
				c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
					var p struct {
						Message      string
						Images       []codex.Option
						Observations catalog.Observations
					}
					require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
					if p.Message == tc.original {
						require.Len(t, p.Images, 2)
						selected = p.Images[1].ObjectRef
						p.Images[0].Label, p.Images[1].Label = "图一", "图二"
						r := ask("affected_object", "请确认是图一还是图二？")
						r.AnswerItems[0].Options = p.Images
						return r, nil
					}
					require.Len(t, p.Images, 1)
					require.Equal(t, selected, p.Images[0].ObjectRef)
					if tc.wantProduct == "" {
						require.Empty(t, p.Observations)
					} else {
						require.Len(t, p.Observations, 1)
						o := p.Observations[0]
						require.Equal(t, tc.wantProduct, o.ProductID)
						require.Equal(t, selected, o.ObjectRef)
						if p.Message == "第二张" {
							require.Equal(t, tc.wantVersion, o.Version)
						} else {
							require.Equal(t, "7.0.29.2", o.Version)
						}
					}
					return ask("version", "第二台现场版本是什么？"), nil
				})
				s := open(t, c)
				send := func(id, text string, at int64, images ...ingress.Image) {
					m := message(who+id, who, text, at)
					m.Images = images
					receive(t, s, m)
					process(t, s)
					deliver(t, s, "sent")
				}
				send("-ask", tc.original, 900, ingress.Image{Number: 1, Code: "one"}, ingress.Image{Number: 2, Code: "two"})
				send("-select", "第二张", 1100)
				if tc.name == "common" {
					send("-version", "7.0.29.2", 1200)
				} else if tc.name == "common-named" {
					send("-version", "NSAG 现场版本是 7.0.29.2", 1200)
				}
			})
		}
	}
}
