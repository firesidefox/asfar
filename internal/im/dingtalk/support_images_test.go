package dingtalk

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func supportPNG(t *testing.T, width int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, 1))))
	return buf.Bytes()
}

func supportImageResponse(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestSupportImagesOneOriginalGroupReply(t *testing.T) {
	images := [][]byte{supportPNG(t, 1), supportPNG(t, 2)}
	var calls []string
	var payload []byte
	d := testSupportDelivery(t, func(r *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "https", r.URL.Scheme)
		calls = append(calls, r.URL.Path)
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			require.Equal(t, "api.dingtalk.com", r.URL.Host)
			return supportImageResponse(200, `{"accessToken":"abc+&=","expireIn":7200}`)
		case "/media/upload":
			require.Equal(t, "oapi.dingtalk.com", r.URL.Host)
			require.Equal(t, "abc+&=", r.URL.Query().Get("access_token"))
			require.Equal(t, "image", r.URL.Query().Get("type"))
			mr, err := r.MultipartReader()
			require.NoError(t, err)
			part, err := mr.NextPart()
			require.NoError(t, err)
			require.Equal(t, "media", part.FormName())
			require.Equal(t, "image/png", part.Header.Get("Content-Type"))
			require.Equal(t, "image.png", part.FileName())
			raw, err := io.ReadAll(part)
			require.NoError(t, err)
			require.Equal(t, images[len(calls)-2], raw)
			_, err = mr.NextPart()
			require.ErrorIs(t, err, io.EOF)
			if len(calls) == 2 {
				return supportImageResponse(200, `{"errcode":0,"media_id":"@a_1"}`)
			}
			return supportImageResponse(200, `{"errcode":0,"media_id":"b-2"}`)
		case "/robot/sendBySession":
			require.Equal(t, "https://oapi.dingtalk.com/robot/sendBySession?session=test-secret", r.URL.String())
			var err error
			payload, err = io.ReadAll(r.Body)
			require.NoError(t, err)
			return supportImageResponse(200, `{"errcode":0,"msgId":"m1"}`)
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
			return nil, nil
		}
	})
	d.AtUserIDs = []string{"d1", "d1"}
	d.Text = "**操作**\n\n1. 检查配置。"
	require.NoError(t, d.ValidateWebhook())
	ids, err := NewAdapter("bot", "secret", "").UploadSupportImages(t.Context(), images)
	require.NoError(t, err)
	require.Equal(t, []string{"@a_1", "b-2"}, ids)
	require.Equal(t, []string{"/v1.0/oauth2/accessToken", "/media/upload", "/media/upload"}, calls)

	d.MediaIDs = ids
	require.NoError(t, d.ValidatePayload())
	expiry := d.WebhookExpiry
	d.WebhookExpiry = time.Now().Add(-time.Second).UnixMilli()
	require.ErrorIs(t, d.ValidateWebhook(), ErrSupportWebhook)
	_, err = SendSupportReply(t.Context(), d)
	require.ErrorIs(t, err, ErrSupportWebhook)
	d.WebhookExpiry = expiry
	r, err := SendSupportReply(t.Context(), d)
	require.NoError(t, err)
	require.Equal(t, "sent", r.Status)
	require.JSONEq(t, `{
		"msgtype":"markdown",
		"markdown":{"title":"售后支持","text":"@d1\n\n**操作**\n\n1. 检查配置。\n\n![配图1](@a_1)\n\n![配图2](b-2)"},
		"at":{"atUserIds":["d1"],"isAtAll":false}
	}`, string(payload))
	d.MaxBytes = len(payload)
	require.NoError(t, d.ValidatePayload())
	d.MaxBytes--
	require.Error(t, d.ValidatePayload())
	_, err = SendSupportReply(t.Context(), d)
	require.Error(t, err)
	require.Len(t, calls, 4)
}

func TestSupportImagesRejectBatchBeforeHTTP(t *testing.T) {
	d := testSupportDelivery(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid batch reached transport")
		return nil, nil
	})
	a := NewAdapter("bot", "secret", "")
	p := supportPNG(t, 1)
	for _, images := range [][][]byte{
		nil, {p, p, p, p, p}, {p, nil}, {p, []byte("image.jpg")}, {p, p[:len(p)-4]},
		{append(bytes.Clone(p), 'x')}, {supportPNG(t, 8193)}, {make([]byte, 5<<20+1)},
	} {
		ids, err := a.UploadSupportImages(t.Context(), images)
		require.ErrorIs(t, err, ErrSupportImageUpload)
		require.Nil(t, ids)
	}
	for _, ids := range [][]string{
		{"a", "b", "c", "d", "e"}, {"@a", ""}, {"@all"}, {"https://example.com"}, {"a)\n@d2"}, {"@a b"},
	} {
		d.MediaIDs = ids
		require.Error(t, d.ValidatePayload())
		_, err := SendSupportReply(t.Context(), d)
		require.ErrorIs(t, err, ErrSupportImageUpload)
	}
	d.Webhook = "https://oapi.dingtalk.com/robot/send?session=test-secret"
	require.ErrorIs(t, d.ValidateWebhook(), ErrSupportWebhook)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := a.UploadSupportImages(ctx, [][]byte{p})
	require.ErrorIs(t, err, ErrSupportImageUpload)
	_, err = NewAdapter("bot", "", "").UploadSupportImages(t.Context(), [][]byte{p})
	require.ErrorIs(t, err, ErrSupportImageUpload)
}

func TestSupportImagesTokenFailureStopsBeforeUpload(t *testing.T) {
	images := [][]byte{supportPNG(t, 1)}
	for _, status := range []int{200, 307, 403} {
		calls := 0
		testSupportDelivery(t, func(r *http.Request) (*http.Response, error) {
			calls++
			require.Equal(t, "/v1.0/oauth2/accessToken", r.URL.Path)
			resp, err := supportImageResponse(status, `{"errmsg":"sensitive"}`)
			resp.Header = http.Header{"Location": {"https://example.com/"}}
			return resp, err
		})
		ids, err := NewAdapter("bot", "secret", "").UploadSupportImages(t.Context(), images)
		require.Equal(t, ErrSupportImageUpload, err)
		require.Nil(t, ids)
		require.Equal(t, 1, calls)
	}
}

func TestSupportImagesReuseMediaWithoutMentionOrResend(t *testing.T) {
	var calls []string
	d := testSupportDelivery(t, func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.Path)
		if r.URL.Path == "/media/upload" {
			return supportImageResponse(200, `{"errcode":0,"media_id":"@image"}`)
		}
		require.Equal(t, "/robot/sendBySession", r.URL.Path)
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NotContains(t, string(raw), `"at"`)
		require.Contains(t, string(raw), `![配图1](@image)\n\n![配图2](@image)`)
		return nil, context.DeadlineExceeded
	})
	p := supportPNG(t, 1)
	a := NewAdapter("bot", "secret", "")
	a.token, a.tokenExpAt = "token", time.Now().Add(time.Hour)
	ids, err := a.UploadSupportImages(t.Context(), [][]byte{p, bytes.Clone(p)})
	require.NoError(t, err)
	d.MediaIDs = ids
	receipt, err := SendSupportReply(t.Context(), d)
	require.Error(t, err)
	require.Equal(t, "unknown", receipt.Status)
	require.Equal(t, []string{"/media/upload", "/robot/sendBySession"}, calls)
}

func TestSupportImagesFailedUploadNeverSendsOrRetries(t *testing.T) {
	images := [][]byte{supportPNG(t, 1), supportPNG(t, 2)}
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"timeout", 0, ""},
		{"redirect", 307, ""},
		{"server failure", 503, `{"errcode":0,"media_id":"@x"}`},
		{"rejected", 200, `{"errcode":1,"errmsg":"sensitive","media_id":"@x"}`},
		{"missing status", 200, `{"media_id":"@x"}`},
		{"missing id", 200, `{"errcode":0}`},
		{"trailing data", 200, `{"errcode":0,"media_id":"@x"}x`},
		{"invalid id", 200, `{"errcode":0,"media_id":"@x)\n@all"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			testSupportDelivery(t, func(r *http.Request) (*http.Response, error) {
				require.Equal(t, "/media/upload", r.URL.Path)
				count++
				if count == 1 {
					return supportImageResponse(200, `{"errcode":0,"media_id":"@a"}`)
				}
				if tc.status == 0 {
					return nil, errors.New("sensitive")
				}
				resp, err := supportImageResponse(tc.status, tc.body)
				resp.Header = http.Header{"Location": {"https://example.com/"}}
				return resp, err
			})
			a := NewAdapter("bot", "secret", "")
			a.token, a.tokenExpAt = "sensitive", time.Now().Add(time.Hour)
			ids, err := a.UploadSupportImages(t.Context(), images)
			require.Equal(t, ErrSupportImageUpload, err)
			require.Nil(t, ids)
			require.Equal(t, 2, count)
		})
	}
}
