package aftersales

import (
	"bytes"
	"image"
	"image/jpeg"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestUserJPEGRemainsAvailableWhenPNGExceedsLimit(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1800, 1800))
	rng := rand.New(rand.NewSource(1))
	_, err := rng.Read(img.Pix)
	require.NoError(t, err)
	for offset := 3; offset < len(img.Pix); offset += 4 {
		img.Pix[offset] = 255
	}
	var raw bytes.Buffer
	require.NoError(t, jpeg.Encode(&raw, img, &jpeg.Options{Quality: 75}))
	require.Less(t, raw.Len(), 5<<20)
	require.Empty(t, cleanImage(raw.Bytes()))
	data := cleanInputImage(raw.Bytes())
	require.NotEmpty(t, data)
	require.LessOrEqual(t, len(data), 5<<20)
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	require.NoError(t, err)
	require.Equal(t, "jpeg", format)
	require.Equal(t, img.Bounds().Dx(), cfg.Width)
	require.Equal(t, img.Bounds().Dy(), cfg.Height)
	var in codex.Input
	cleanup, err := stageImages([]picture{{imageRef: imageRef{Number: 1}, Data: data}}, &in)
	require.NoError(t, err)
	defer cleanup()
	require.Len(t, in.Images, 1)
	require.Equal(t, ".jpg", filepath.Ext(in.Images[0]))
	staged, err := os.ReadFile(in.Images[0])
	require.NoError(t, err)
	require.Equal(t, data, staged)
}

func TestFieldPicturesRetainIndependentAttachmentsWithSameNumber(t *testing.T) {
	current := picture{imageRef: imageRef{MessageRef: "new", ObjectRef: "new-image", Number: 1}, Data: []byte("new"), Expires: 30}
	previous := picture{imageRef: imageRef{MessageRef: "old", ObjectRef: "old-image", Number: 1}, Data: []byte("old"), Expires: 30}
	expired := picture{imageRef: imageRef{MessageRef: "expired", Number: 1}, Data: []byte("expired"), Expires: 5}
	pics := mergeFieldPictures([]picture{current}, []picture{current, previous, expired}, 10)
	require.Equal(t, []picture{current, previous}, pics)
	var in codex.Input
	cleanup, err := stageImages(pics, &in)
	require.NoError(t, err)
	defer cleanup()
	require.Len(t, in.Images, 2)
	require.NotEqual(t, in.Images[0], in.Images[1])
	for i, filename := range in.Images {
		data, err := os.ReadFile(filename)
		require.NoError(t, err)
		require.Equal(t, pics[i].Data, data)
	}
}
