package dingtalk

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSupportCardUsesOneInstanceAndRealMentions(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	_ = testSupportDelivery(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1.0/oauth2/accessToken" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"accessToken":"test-token","expireIn":7200}`))}, nil
		}
		paths = append(paths, r.URL.Path)
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		bodies = append(bodies, body)
		response := `{"success":true}`
		if r.URL.Path == "/v1.0/card/instances/deliver" {
			response = `{"success":true,"result":[{"success":true,"carrierId":"carrier"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	a := NewAdapter("bot", "secret", "")
	card, err := a.CreateSupportCard(t.Context(), SupportCardStructured, "support-turn", "room", map[string]string{"asker": "提问人"})
	require.NoError(t, err)
	require.Equal(t, "carrier", card.CarrierID)
	require.NoError(t, a.UpdateSupportCardProgress(t.Context(), SupportCardStructured, "support-turn", "正在核对技术资料…"))
	d := SupportDelivery{Text: "已核实的答复", AtUserIDs: []string{"asker"}, MediaIDs: []string{"@approved-image"}, MaxBytes: 4096, MaxMentions: 2}
	require.True(t, d.CardSuitable(SupportCardStructured, []string{"asker"}))
	require.False(t, d.CardSuitable(SupportCardMarkdown, []string{"asker"}))
	require.False(t, d.CardSuitable(SupportCardStructured, []string{"other"}))
	const token = "WNQ-0123456789abcdef0123456789abcdef"
	reserved := d
	reserved.Text += "\n回复关联码：" + token
	require.False(t, reserved.CardSuitable(SupportCardStructured, []string{"asker"}))
	require.NoError(t, a.FinishSupportCard(t.Context(), SupportCardStructured, "support-turn", d, token))
	require.Equal(t, "/v1.0/card/instances", paths[0])
	require.Equal(t, "/v1.0/card/instances/deliver", paths[1])
	require.Equal(t, map[string]any{"robotCode": "bot", "atUserIds": map[string]any{"asker": "提问人"}}, bodies[1]["imGroupOpenDeliverModel"])
	require.Equal(t, "dtv1.card//IM_GROUP.room", bodies[1]["openSpaceId"])
	for _, body := range bodies {
		require.Equal(t, "support-turn", body["outTrackId"])
	}
	params := func(b map[string]any) map[string]any {
		return b["cardData"].(map[string]any)["cardParamMap"].(map[string]any)
	}
	require.Equal(t, "1", params(bodies[0])["flowStatus"])
	require.Equal(t, "2", params(bodies[2])["flowStatus"])
	require.Equal(t, "正在核对技术资料…", params(bodies[2])["statusLine"])
	var frames []map[string]any
	for i, path := range paths {
		if path == "/v1.0/card/streaming" {
			frames = append(frames, bodies[i])
		}
	}
	require.GreaterOrEqual(t, len(frames), 2)
	require.False(t, frames[0]["isFinalize"].(bool))
	require.True(t, frames[len(frames)-1]["isFinalize"].(bool))
	for _, body := range bodies[:len(bodies)-1] {
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), token)
	}
	final := params(bodies[len(bodies)-1])
	require.Equal(t, "3", final["flowStatus"])
	require.Equal(t, d.Text, final["copy_content"])
	require.JSONEq(t, `[{"type":0,"markdown":"已核实的答复"},{"type":3,"mediaId":"@approved-image","text":"配图1"},{"type":0,"markdown":"回复关联码：WNQ-0123456789abcdef0123456789abcdef"}]`, final["blockList"].(string))
}

func TestSupportCardDoesNotAcceptFailedDelivery(t *testing.T) {
	_ = testSupportDelivery(t, func(r *http.Request) (*http.Response, error) {
		response := `{"success":true}`
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			response = `{"accessToken":"test-token","expireIn":7200}`
		case "/v1.0/card/instances/deliver":
			response = `{"success":true,"result":[{"success":false,"errorMsg":"private-error"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	a := NewAdapter("bot", "secret", "")
	got, err := a.CreateSupportCard(t.Context(), SupportCardStructured, "support-turn", "room", nil)
	require.Error(t, err)
	require.Empty(t, got.CarrierID)
	require.NotContains(t, err.Error(), "private-error")
}
