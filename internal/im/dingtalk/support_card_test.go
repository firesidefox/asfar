package dingtalk

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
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
	const question = "NSAG 管理网关使用哪个端口？"
	card, err := a.CreateSupportCard(t.Context(), SupportCardStructured, "support-turn", "room", map[string]string{"asker": "提问人"}, question)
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
	reserved.Text = d.Text + ingress.EncodeCardQuoteToken(token)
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
	require.Equal(t, question, params(bodies[0])["quoteContent"])
	require.Empty(t, params(bodies[0])["statusLine"])
	require.Empty(t, params(bodies[0])["content"])
	require.JSONEq(t, `[{"type":2,"markdown":"✨ 正在思考…"}]`, params(bodies[0])["blockList"].(string))
	require.Equal(t, "2", params(bodies[2])["flowStatus"])
	require.Empty(t, params(bodies[2])["statusLine"])
	require.Empty(t, params(bodies[2])["content"])
	require.JSONEq(t, `[{"type":2,"markdown":"✨ 正在核对技术资料…"}]`, params(bodies[2])["blockList"].(string))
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
		require.NotContains(t, string(encoded), ingress.EncodeCardQuoteToken(token))
	}
	for i, body := range bodies[1:] {
		if paths[i+1] == "/v1.0/card/instances" {
			require.NotContains(t, params(body), "quoteContent", "merge updates retain the original question")
			require.Equal(t, map[string]any{"updateCardDataByKey": true}, body["cardUpdateOptions"])
		}
	}
	final := params(bodies[len(bodies)-1])
	require.Equal(t, "3", final["flowStatus"])
	require.Empty(t, final["statusLine"])
	require.Equal(t, d.Text, final["copy_content"])
	require.Equal(t, d.Text, final["content"])
	var blocks []supportCardBlock
	require.NoError(t, json.Unmarshal([]byte(final["blockList"].(string)), &blocks))
	require.Equal(t, []supportCardBlock{{Type: 0, Markdown: d.Text + " " + ingress.EncodeCardQuoteToken(token)}, {Type: 3, MediaID: "@approved-image", Text: "配图1"}}, blocks)
	require.NotContains(t, final["blockList"].(string), ingress.CardQuoteMarker)
	require.NotContains(t, final["blockList"].(string), token)
	tokens, valid := ingress.DecodeCardQuoteTokens(blocks[0].Markdown)
	require.True(t, valid)
	require.Equal(t, []string{token}, tokens)
}

func TestSupportCardHiddenReferenceKeepsMarkdownFenceAndLinks(t *testing.T) {
	const token = "WNQ-0123456789abcdef0123456789abcdef"
	encoded := ingress.EncodeCardQuoteToken(token)
	const fenced = "以下命令用于核查：\n```sh\nls\n```"
	require.Equal(t, fenced+"\n\n"+encoded, supportCardMarkdown(fenced, token))
	const linked = "[查看资料](https://example.test/guide)"
	require.Equal(t, linked+" "+encoded, supportCardMarkdown(linked, token))
	const table = "| 端口 | 用途 |\n| --- | --- |\n| 60443 | 管理入口 |"
	require.Equal(t, table+"\n\n"+encoded, supportCardMarkdown(table, token))
	const heading = "## 参考资料 ##"
	require.Equal(t, heading+"\n\n"+encoded, supportCardMarkdown(heading, token))
	params := cardParams(SupportCardMarkdown, linked, "", "3", nil, token)
	require.Equal(t, linked+" "+encoded, params["msgContent"])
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
	got, err := a.CreateSupportCard(t.Context(), SupportCardStructured, "support-turn", "room", nil, "")
	require.Error(t, err)
	require.Empty(t, got.CarrierID)
	require.NotContains(t, err.Error(), "private-error")
}
