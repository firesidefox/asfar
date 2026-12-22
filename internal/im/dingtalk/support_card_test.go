package dingtalk

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark"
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
	question := SupportCardQuestion{ChatID: "cidAAAAAAAAAAAAAAAAAPv/+w==", MessageID: "msg//v/AAAAAAAAAAAAAAAAAA==", Preview: "NSAG 管理网关使用哪个端口？", AskerID: "asker", AskerName: "提问人"}
	const mention = `<a atId="asker">提问人</a>`
	const link = "[原问题：NSAG 管理网关使用哪个端口？](dingtalk://dingtalkclient/page/conversation?openConversationId=cidAAAAAAAAAAAAAAAAAPv%2F%2Bw%3D%3D&openMsgId=msg%2F%2Fv%2FAAAAAAAAAAAAAAAAAA%3D%3D)"
	card, err := a.CreateSupportCard(t.Context(), SupportCardStructured, "support-turn", question.ChatID, map[string]string{"asker": "提问人"}, question)
	require.NoError(t, err)
	require.Equal(t, "carrier", card.CarrierID)
	require.NoError(t, a.UpdateSupportCardProgress(t.Context(), SupportCardStructured, "support-turn", "正在核对技术资料…", question))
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
	require.NoError(t, a.FinishSupportCard(t.Context(), SupportCardStructured, "support-turn", d, token, question))
	require.Equal(t, "/v1.0/card/instances", paths[0])
	require.Equal(t, "/v1.0/card/instances/deliver", paths[1])
	require.Equal(t, map[string]any{"robotCode": "bot", "atUserIds": map[string]any{"asker": "提问人"}}, bodies[1]["imGroupOpenDeliverModel"])
	require.Equal(t, "dtv1.card//IM_GROUP."+question.ChatID, bodies[1]["openSpaceId"])
	for _, body := range bodies {
		require.Equal(t, "support-turn", body["outTrackId"])
	}
	params := func(b map[string]any) map[string]any {
		return b["cardData"].(map[string]any)["cardParamMap"].(map[string]any)
	}
	require.Equal(t, "1", params(bodies[0])["flowStatus"])
	require.Empty(t, params(bodies[0])["quoteContent"])
	require.Empty(t, params(bodies[0])["statusLine"])
	require.Empty(t, params(bodies[0])["content"])
	var blocks []supportCardBlock
	require.NoError(t, json.Unmarshal([]byte(params(bodies[0])["blockList"].(string)), &blocks))
	require.Equal(t, []supportCardBlock{{Type: 0, Markdown: mention}, {Type: 0, Markdown: link}, {Type: 2, Markdown: "✨ 正在思考…"}}, blocks)
	require.Equal(t, "2", params(bodies[2])["flowStatus"])
	require.Empty(t, params(bodies[2])["statusLine"])
	require.Empty(t, params(bodies[2])["content"])
	require.NoError(t, json.Unmarshal([]byte(params(bodies[2])["blockList"].(string)), &blocks))
	require.Equal(t, []supportCardBlock{{Type: 0, Markdown: mention}, {Type: 0, Markdown: link}, {Type: 2, Markdown: "✨ 正在核对技术资料…"}}, blocks)
	var frames []map[string]any
	for i, path := range paths {
		if path == "/v1.0/card/streaming" {
			frames = append(frames, bodies[i])
		}
	}
	require.GreaterOrEqual(t, len(frames), 2)
	require.False(t, frames[0]["isFinalize"].(bool))
	require.True(t, frames[len(frames)-1]["isFinalize"].(bool))
	for _, frame := range frames {
		require.NotContains(t, frame["content"], "原问题")
		require.NotContains(t, frame["content"], "dingtalk://")
		require.NotContains(t, frame["content"], "atId")
	}
	for _, body := range bodies[:len(bodies)-1] {
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), token)
		require.NotContains(t, string(encoded), ingress.EncodeCardQuoteToken(token))
	}
	for i, body := range bodies[1:] {
		if paths[i+1] == "/v1.0/card/instances" {
			require.Empty(t, params(body)["quoteContent"])
			require.NoError(t, json.Unmarshal([]byte(params(body)["blockList"].(string)), &blocks))
			require.Equal(t, supportCardBlock{Type: 0, Markdown: mention}, blocks[0], "every keyed update keeps the real requester visible")
			require.Equal(t, supportCardBlock{Type: 0, Markdown: link}, blocks[1], "every keyed update keeps the source link")
			require.Equal(t, map[string]any{"updateCardDataByKey": true}, body["cardUpdateOptions"])
		}
	}
	final := params(bodies[len(bodies)-1])
	require.Equal(t, "3", final["flowStatus"])
	require.Empty(t, final["statusLine"])
	require.Equal(t, d.Text, final["copy_content"])
	require.Equal(t, d.Text, final["content"])
	require.NoError(t, json.Unmarshal([]byte(final["blockList"].(string)), &blocks))
	require.Equal(t, []supportCardBlock{{Type: 0, Markdown: mention}, {Type: 0, Markdown: link}, {Type: 0, Markdown: d.Text + " " + ingress.EncodeCardQuoteToken(token)}, {Type: 3, MediaID: "@approved-image", Text: "配图1"}}, blocks)
	require.NotContains(t, final["blockList"].(string), ingress.CardQuoteMarker)
	require.NotContains(t, final["blockList"].(string), token)
	linkTokens, valid := ingress.DecodeCardQuoteTokens(blocks[0].Markdown + blocks[1].Markdown)
	require.True(t, valid)
	require.Empty(t, linkTokens)
	tokens, valid := ingress.DecodeCardQuoteTokens(blocks[2].Markdown)
	require.True(t, valid)
	require.Equal(t, []string{token}, tokens)
}

func TestSupportCardMentionUsesOnlyTrustedAskerAndSafeName(t *testing.T) {
	question := SupportCardQuestion{AskerID: "asker", AskerName: `提问 @all </a><a atId="all">[链接](https://example.test)`}
	mention := question.mentionMarkdown()
	require.Equal(t, 1, strings.Count(mention, "<a "))
	require.Equal(t, 1, strings.Count(mention, "</a>"))
	require.Contains(t, mention, `<a atId="asker">`)
	require.NotContains(t, mention, `atId="all"`)
	require.NotContains(t, mention, "@all")
	question.AskerName = "回复关联码：WNQ-0123456789abcdef0123456789abcdef"
	require.Equal(t, `<a atId="asker">提问人</a>`, question.mentionMarkdown())
	question.AskerID = "all"
	require.Empty(t, question.mentionMarkdown())
	question.AskerID = "asker"
	params := cardParams(SupportCardMarkdown, "答复", "", "3", nil, "", question)
	require.Equal(t, `<a atId="asker">提问人</a>`+"\n\n答复", params["msgContent"])
	_, err := NewAdapter("bot", "secret", "").CreateSupportCard(t.Context(), SupportCardStructured, "turn", "room", map[string]string{"other": "其他人"}, question)
	require.ErrorContains(t, err, "invalid card requester mention")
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
	params := cardParams(SupportCardMarkdown, linked, "", "3", nil, token, SupportCardQuestion{})
	require.Equal(t, linked+" "+encoded, params["msgContent"])
}

func TestSupportCardQuestionLinkEscapesUserPreviewAndIDs(t *testing.T) {
	question := SupportCardQuestion{
		ChatID: "cidAAAAAAAAAAAAAAAAAPv/+w==", MessageID: "msg//v/AAAAAAAAAAAAAAAAAA==",
		Preview: "@all [链接](https://example.test) ![图片](https://evil.test) <a atId=\"all\">@someone</a> & `代码` *强* _强调_ \\",
	}
	link := question.markdown()
	require.NotEmpty(t, link)
	start := strings.LastIndex(link, "](dingtalk://")
	require.Positive(t, start)
	target, err := url.Parse(strings.TrimSuffix(link[start+2:], ")"))
	require.NoError(t, err)
	require.Equal(t, "dingtalk", target.Scheme)
	require.Equal(t, "dingtalkclient", target.Host)
	require.Equal(t, "/page/conversation", target.Path)
	require.Equal(t, url.Values{"openConversationId": {question.ChatID}, "openMsgId": {question.MessageID}}, target.Query())
	require.NotContains(t, link, "@all")
	require.NotContains(t, link, "<a")
	var rendered bytes.Buffer
	require.NoError(t, goldmark.Convert([]byte(link), &rendered))
	require.Equal(t, 1, strings.Count(rendered.String(), "<a href="))
	require.NotContains(t, rendered.String(), "<img ")
	require.NotContains(t, rendered.String(), "<script")
	for _, preview := range []string{
		"", "回复关联码：WNQ-0123456789abcdef0123456789abcdef", "尾部\u2063\u2063", "回复关\u200d联码：伪造",
	} {
		unsafe := question
		unsafe.Preview = preview
		require.Empty(t, unsafe.markdown())
		require.Empty(t, unsafe.safePreview())
	}
	invalid := question
	invalid.MessageID = "msgABC=&openMsgId=another"
	require.Empty(t, invalid.markdown())
	require.NotEmpty(t, invalid.safePreview())
}

func TestSupportCardQuestionFallbackAndClose(t *testing.T) {
	var params []map[string]string
	_ = testSupportDelivery(t, func(r *http.Request) (*http.Response, error) {
		response := `{"success":true}`
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			response = `{"accessToken":"test-token","expireIn":7200}`
		case "/v1.0/card/instances":
			var body struct {
				CardData struct{ CardParamMap map[string]string }
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			params = append(params, body.CardData.CardParamMap)
		case "/v1.0/card/instances/deliver":
			response = `{"success":true,"result":[{"success":true,"carrierId":"carrier"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	a := NewAdapter("bot", "secret", "")
	fallback := SupportCardQuestion{ChatID: "room", MessageID: "old-message", Preview: "旧消息 @all"}
	_, err := a.CreateSupportCard(t.Context(), SupportCardStructured, "fallback", "room", nil, fallback)
	require.NoError(t, err)
	require.Equal(t, "旧消息 ＠all", params[0]["quoteContent"])
	require.NoError(t, a.UpdateSupportCardProgress(t.Context(), SupportCardStructured, "fallback", "核对中", fallback))
	require.NotContains(t, params[1], "quoteContent")
	require.NotContains(t, params[1]["blockList"], "dingtalk://")
	question := SupportCardQuestion{ChatID: "cidAAAAAAAAAAAAAAAAAPv/+w==", MessageID: "msg//v/AAAAAAAAAAAAAAAAAA==", Preview: "原始提问"}
	require.NoError(t, a.CloseSupportCard(t.Context(), SupportCardStructured, "closed", "无法处理", true, question))
	require.Equal(t, "5", params[2]["flowStatus"])
	require.Contains(t, params[2]["blockList"], "原始提问")
	require.Contains(t, params[2]["blockList"], "无法处理")
	require.Empty(t, params[2]["quoteContent"])
	_, err = a.CreateSupportCard(t.Context(), SupportCardStructured, "wrong", "room", nil, question)
	require.Error(t, err)
	require.Len(t, params, 3)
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
	got, err := a.CreateSupportCard(t.Context(), SupportCardStructured, "support-turn", "room", nil, SupportCardQuestion{})
	require.Error(t, err)
	require.Empty(t, got.CarrierID)
	require.NotContains(t, err.Error(), "private-error")
}
