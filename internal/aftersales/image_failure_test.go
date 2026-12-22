package aftersales_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestImageFailureKeepsOriginalNumbersOnRuntimeError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ocr     bool
		failure error
		want    string
	}{
		{"direct", false, codex.ErrProviderUsageLimit, "模型服务用量已达上限"},
		{"ocr", true, context.DeadlineExceeded, "本轮排查超时，尚未收到完整结果。请稍后重试。"},
		{"invalid", false, codex.ErrResult, "本轮未能完成排查"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products = pair(t)
			c.ComposeGuidance = true
			c.Image = func(_ context.Context, code string) ([]byte, error) {
				require.NotEqual(t, "five", code)
				if code == "bad" && !tc.ocr {
					return nil, errors.New("private-download-error")
				}
				return pngData(t, code[0]), nil
			}
			if tc.ocr {
				c.ImageOCR = func(_ context.Context, data []byte) (string, error) {
					if string(data) == string(pngData(t, 'b')) {
						return "", errors.New("private-ocr-error")
					}
					return "登录失败", nil
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.Contains(t, in.Prompt, `"missing_images":[2,4,5]`)
				if tc.ocr {
					require.Empty(t, in.Images)
				} else {
					require.Len(t, in.Images, 2)
				}
				return codex.Result{}, tc.failure
			})
			s := open(t, c)
			m := message("m", "alice", "NSAG 7.0.29.2 登录时报错，帮忙看看这些截图。", 100)
			m.Images = []ingress.Image{{Number: 1, Code: "one"}, {Number: 2}, {Number: 3, Code: "three"}, {Number: 4, Code: "bad"}, {Number: 5, Code: "five"}}
			receive(t, s, m)
			worked, err := s.Process(t.Context())
			require.True(t, worked)
			require.ErrorIs(t, err, tc.failure)
			sent := deliver(t, s, "sent")
			require.Contains(t, sent.Text, tc.want)
			require.Equal(t, 1, strings.Count(sent.Text, "原图 2、4、5"), sent.Text)
			require.Contains(t, sent.Text, "前 4 张")
			require.NotContains(t, sent.Text, "private")
			require.Empty(t, sent.AtUserIDs)
			none(t, s)
		})
	}
}

func TestImageFailureNoContentRequestsReplacementLocally(t *testing.T) {
	for _, text := range []string{"", "请看截图"} {
		t.Run("empty-"+text, func(t *testing.T) {
			c := setup(t)
			c.ComposeGuidance = true
			c.Image = func(context.Context, string) ([]byte, error) { return nil, errors.New("private-failure") }
			calls := 0
			c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
				calls++
				return codex.Result{}, codex.ErrProviderUsageLimit
			})
			s := open(t, c)
			m := message("m", "alice", text, 100)
			m.Images = []ingress.Image{{Number: 1, Code: "expired"}, {Number: 2}}
			receive(t, s, m)
			process(t, s)
			require.Zero(t, calls)
			sent := deliver(t, s, "sent")
			require.Contains(t, sent.Text, "原图 1、2")
			require.Contains(t, sent.Text, "补发")
			require.NotContains(t, sent.Text, "private")
			require.NotContains(t, sent.Text, "模型")
			none(t, s)
		})
	}
}
