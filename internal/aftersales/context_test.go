package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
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
		{"quote", "sent", "今天上午十点", "out-q-quote", 1100, true},
		{"unknown", "unknown", "今天上午十点", "", 1100, false},
		{"rejected", "failed", "今天上午十点", "", 1100, false},
		{"old", "sent", "今天上午十点", "", 950, false},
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
