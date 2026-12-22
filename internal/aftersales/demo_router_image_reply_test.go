package aftersales_test

import (
	"bytes"
	"encoding/json"
	"image/png"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/stretchr/testify/require"
)

func TestDemoRouterImageReply(t *testing.T) {
	m := message("source-message", "tester", "帮我画一下排查示意图。", 1)
	const turnID = "source-turn"
	clean := pngData(t, 11)
	picture, err := png.Decode(bytes.NewReader(clean))
	require.NoError(t, err)
	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	require.NoError(t, encoder.Encode(&buf, picture))
	original := buf.Bytes()
	sent := a.Delivery{TurnID: turnID, ChatID: m.ChatID, MessageID: m.ID, Images: [][]byte{clean}}
	image := inspectDemoImageReply(t, original, m, turnID, sent)
	report, err := json.Marshal(image)
	require.NoError(t, err)
	require.NotContains(t, string(report), turnID)
	require.NotContains(t, string(report), m.ID)
	require.NotContains(t, string(report), m.ChatID)
	require.Contains(t, string(report), `"pixels_match":true`)
	require.Contains(t, string(report), `"same_bytes":false`)
	require.Contains(t, string(report), `"same_request":true`)
	require.Contains(t, string(report), `"image_count":1`)
	require.NotEqual(t, image.OriginalSHA256, image.DeliveredSHA256)
	score := func(reply *demoImageReply) []string {
		routes := []string{"ssl-6"}
		row := demoRow{demoTrace: demoTrace{
			Targets: routes, Products: routes, Knowledge: routes, Delivered: routes,
			ImageReply: reply, body: "答复",
		}}
		row.check(demoTurn{demoStimulus: demoStimulus{Mode: "image-result"}, Routes: routes})
		return row.Mismatches
	}
	require.Equal(t, []string{"image_reply_encoding"}, score(image))
	// A failed pixel check cannot be explained away by the encoding change.
	image.PixelsMatch = false
	require.Equal(t, []string{"image_reply"}, score(image))

	for _, tc := range []struct {
		name    string
		change  func(*a.Delivery)
		request bool
		pixels  bool
	}{
		{"same_bytes", func(*a.Delivery) {}, true, true},
		{"old_turn", func(d *a.Delivery) { d.TurnID = "previous" }, false, true},
		{"other_message", func(d *a.Delivery) { d.MessageID = "other" }, false, true},
		{"other_chat", func(d *a.Delivery) { d.ChatID = "other" }, false, true},
		{"wrong_pixel", func(d *a.Delivery) { d.Images = [][]byte{pngData(t, 12)} }, true, false},
		{"truncated", func(d *a.Delivery) { d.Images = [][]byte{clean[:8]} }, true, false},
		{"missing", func(d *a.Delivery) { d.Images = nil }, true, false},
		{"extra", func(d *a.Delivery) { d.Images = [][]byte{clean, clean} }, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := sent
			tc.change(&got)
			reply := inspectDemoImageReply(t, clean, m, turnID, got)
			require.Equal(t, tc.request, reply.SameRequest)
			require.Equal(t, tc.pixels, reply.PixelsMatch)
			require.Equal(t, len(got.Images), reply.ImageCount)
			if tc.name == "same_bytes" {
				require.True(t, reply.SameBytes)
				require.Empty(t, score(reply))
			} else {
				require.Equal(t, []string{"image_reply"}, score(reply))
			}
		})
	}
}
