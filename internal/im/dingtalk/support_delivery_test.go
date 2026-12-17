package dingtalk

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	secutils "github.com/Tencent/WeKnora/internal/utils"
)

func testSupportDelivery(t *testing.T, transport sessionReplyTransport) SupportDelivery {
	t.Helper()
	secutils.SetSSRFWhitelistFromRaw("oapi.dingtalk.com")
	t.Cleanup(secutils.ResetSSRFWhitelistForTest)
	saved := httpClient
	httpClient = &http.Client{Transport: transport}
	t.Cleanup(func() { httpClient = saved })
	return SupportDelivery{
		Webhook:       "https://oapi.dingtalk.com/robot/sendBySession?session=test-secret",
		WebhookExpiry: time.Now().Add(time.Minute).UnixMilli(),
		Text:          "请核实策略。", MaxBytes: 4096, MaxMentions: 3,
	}
}

func TestSupportDeliverySendsWholeRosterOnce(t *testing.T) {
	var payloads []string
	d := testSupportDelivery(t, func(r *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodPost, r.Method)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		payloads = append(payloads, string(body))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"msgId":"sent-1"}`))}, nil
	})
	d.AtUserIDs = []string{"d1", "d2", "d1", "d3"}
	got, err := SendSupportReply(t.Context(), d)
	require.NoError(t, err)
	require.Equal(t, "sent", got.Status)
	require.Equal(t, "sent-1", got.MessageID)
	require.Equal(t, 200, got.HTTPStatus)
	require.EqualValues(t, 0, *got.BusinessCode)
	require.Len(t, payloads, 1)
	require.JSONEq(t, `{
		"msgtype":"markdown",
		"markdown":{"title":"售后支持","text":"@d1 @d2 @d3\n\n请核实策略。"},
		"at":{"atUserIds":["d1","d2","d3"],"isAtAll":false}
	}`, payloads[0])
	d.MaxBytes = len(payloads[0]) - 1
	got, err = SendSupportReply(t.Context(), d)
	require.Error(t, err)
	require.Equal(t, "failed", got.Status)
	require.Len(t, payloads, 1)

	d.AtUserIDs = nil
	d.Text = "普通回复 @某人"
	got, err = SendSupportReply(t.Context(), d)
	require.NoError(t, err)
	require.Equal(t, "sent", got.Status)
	require.Len(t, payloads, 2)
	require.NotContains(t, payloads[1], `"at"`)
}

func TestSupportDeliveryPreflightBeforeHTTP(t *testing.T) {
	d := testSupportDelivery(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("preflight must not send a request")
		return nil, nil
	})
	d.AtUserIDs = []string{"u1", "u2"}
	require.NoError(t, d.ValidatePayload())
	d.MaxMentions = 1
	require.Error(t, d.ValidatePayload())
	d.MaxMentions = 2
	d.MaxBytes = len(d.Text) + 1
	require.Error(t, d.ValidatePayload())
	d.MaxBytes = 4096
	d.AtUserIDs = []string{"ALL"}
	require.Error(t, d.ValidatePayload())
	d.AtUserIDs = nil
	d.Webhook = "https://example.org/robot/sendBySession?session=secret"
	_, err := SendSupportReply(t.Context(), d)
	require.ErrorIs(t, err, ErrSupportWebhook)
}

func TestSupportDeliveryRejectsBeforeHTTP(t *testing.T) {
	d := testSupportDelivery(t, func(_ *http.Request) (*http.Response, error) {
		t.Fatal("invalid delivery reached HTTP transport")
		return nil, nil
	})
	for name, edit := range map[string]func(*SupportDelivery){
		"unknown host":   func(d *SupportDelivery) { d.Webhook = "https://example.com/robot/sendBySession?session=test-secret" },
		"unknown path":   func(d *SupportDelivery) { d.Webhook = "https://oapi.dingtalk.com/other?session=test-secret" },
		"no credential":  func(d *SupportDelivery) { d.Webhook = "https://oapi.dingtalk.com/robot/sendBySession" },
		"expired":        func(d *SupportDelivery) { d.WebhookExpiry = time.Now().Add(-time.Second).UnixMilli() },
		"invalid person": func(d *SupportDelivery) { d.AtUserIDs = []string{"d1", ""} },
		"too many":       func(d *SupportDelivery) { d.AtUserIDs = []string{"d1", "d2", "d3", "d4"} },
		"empty":          func(d *SupportDelivery) { d.Text = " " },
		"unconfigured":   func(d *SupportDelivery) { d.MaxBytes = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := d
			edit(&candidate)
			got, err := SendSupportReply(t.Context(), candidate)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "test-secret")
			require.Equal(t, "failed", got.Status)
		})
	}
}

func TestSupportDeliveryUncertainReceiptNeverRetries(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"business rejection", 200, `{"errcode":10010,"errmsg":"test-secret"}`, "failed"},
		{"invalid body", 200, "test-secret", "unknown"},
		{"trailing bytes", 200, `{"errcode":0}x`, "unknown"},
		{"missing code", 200, `{"msgId":"m"}`, "unknown"},
		{"null code", 200, `{"errcode":null}`, "unknown"},
		{"contradiction", 503, `{"errcode":0}`, "unknown"},
		{"redirect", 307, "", "unknown"},
		{"timeout", 0, "", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			d := testSupportDelivery(t, func(r *http.Request) (*http.Response, error) {
				count++
				require.Equal(t, 1, count)
				if tc.status == 0 {
					return nil, errors.Join(context.DeadlineExceeded, errors.New("test-secret"))
				}
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {"https://example.com/"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			got, err := SendSupportReply(t.Context(), d)
			require.Error(t, err)
			require.Equal(t, tc.want, got.Status)
			require.Equal(t, tc.status, got.HTTPStatus)
			require.NotContains(t, err.Error(), "test-secret")
			require.Equal(t, 1, count)
		})
	}
}
