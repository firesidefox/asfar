package aftersales_test

import (
	"bytes"
	"encoding/json"
	"image/png"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDemoRouterImageInput(t *testing.T) {
	const prompt = `{"message_ref":"turn-a","images":[{"message_ref":"turn-a","object_ref":"device","image_no":1}]}`
	raw := pngData(t, 11)
	// Two valid encodings of the same pixels should score independently.
	img, err := png.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	require.NoError(t, encoder.Encode(&buf, img))
	original := buf.Bytes()
	for _, tc := range []struct {
		name, prompt, turnID, link string
	}{
		{"current", prompt, "turn-a", "matched"},
		{"stale_prompt", prompt, "turn-b", "mismatch"},
		{"stale_photo", strings.Replace(prompt, `"turn-a"`, `"turn-b"`, 1), "turn-b", "mismatch"},
		{"wrong_order", strings.Replace(prompt, ":1", ":2", 1), "turn-a", "mismatch"},
		{"reported_missing", strings.Replace(prompt, `"images":`, `"missing_images":[1],"images":`, 1), "turn-a", "mismatch"},
		{"no_object", strings.Replace(prompt, "device", "", 1), "turn-a", "missing"},
		{"no_metadata", "{}", "turn-a", "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := inspectDemoImage(original, raw, tc.prompt, tc.turnID)
			require.Equal(t, tc.link, got.MessageLink)
			require.True(t, got.PixelsMatch)
			require.False(t, got.SameBytes)
			require.NotEmpty(t, got.OriginalSHA256)
			require.NotEmpty(t, got.ModelSHA256)
			require.NotEqual(t, got.OriginalSHA256, got.ModelSHA256)
			report, err := json.Marshal(got)
			require.NoError(t, err)
			require.NotContains(t, string(report), "turn-a")
			require.NotContains(t, string(report), "device")
			row := demoRow{demoTrace: demoTrace{Images: []string{"pic"}, ImageInput: got, body: "答复"}}
			row.check(demoTurn{demoStimulus: demoStimulus{Image: "pic"}})
			require.Contains(t, row.Unverified, "visual_reasoning")
			require.Equal(t, tc.link == "missing", slices.Contains(row.Unverified, "image_input_metadata"))
			require.Equal(t, tc.link == "mismatch", slices.Contains(row.Mismatches, "image_input_message"))
			if tc.link == "matched" {
				require.Empty(t, row.Mismatches)
			}
		})
	}
	require.True(t, inspectDemoImage(raw, raw, prompt, "turn-a").SameBytes)
	require.False(t, inspectDemoImage(raw, pngData(t, 12), prompt, "turn-a").PixelsMatch)
	require.False(t, inspectDemoImage(raw, nil, prompt, "turn-a").PixelsMatch)
}
