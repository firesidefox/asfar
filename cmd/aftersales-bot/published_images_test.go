package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func publicationImageFixture(t *testing.T) (string, map[string]string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 2, 2))))
	dir := t.TempDir()
	name := "tmp-20261219-approved-image.png"
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0600))
	return filepath.Join(dir, "tmp-20261219-approved-images.json"), map[string]string{
		"id": "step-1", "product_id": "nsag", "source_ref": "kb/chunk", "revision": "r1",
		"expires": "2099-01-01T00:00:00Z", "file": name, "sha256": fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())),
	}, buf.Bytes()
}

func writeImageManifest(t *testing.T, path string, entries ...map[string]string) {
	t.Helper()
	data, err := json.Marshal(entries)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0600))
}

func TestPublishedImagesAreOptionalAndCheckedOffline(t *testing.T) {
	db, _ := databaseFixture(t)
	state := cli(t, db, "provision", "", true)
	file, entry, data := publicationImageFixture(t)
	writeImageManifest(t, file, entry)
	cli(t, db, "check", state.ChannelID, false, "-published-images", filepath.Base(file))
	cli(t, db, "check", state.ChannelID, true, "-published-images", file)

	cfg, closeSources, err := (options{images: true}).supplements()
	require.NoError(t, err)
	closeSources()
	require.Empty(t, cfg.ReplyImages)
	require.Equal(t, "p2", cfg.Snapshot)

	o := options{publishedImages: file}
	cfg, closeSources, err = o.supplements()
	require.NoError(t, err)
	closeSources()
	require.Len(t, cfg.ReplyImages, 1)
	im := cfg.ReplyImages[0]
	require.Equal(t, entry["id"], im.ID)
	require.Equal(t, entry["product_id"], im.ProductID)
	require.Equal(t, entry["source_ref"], im.SourceRef)
	require.Equal(t, entry["revision"], im.Revision)
	require.Equal(t, entry["expires"], im.Expires.Format(time.RFC3339))
	require.Equal(t, data, im.Data)
	require.Nil(t, cfg.Image)
	require.Regexp(t, "^p2/images/[0-9a-f]{64}$", cfg.Snapshot)

	corrupt := []byte("secret-invalid-image")
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), entry["file"]), corrupt, 0600))
	require.Equal(t, data, im.Data)
	entry["sha256"] = fmt.Sprintf("%x", sha256.Sum256(corrupt))
	writeImageManifest(t, file, entry)
	cli(t, db, "check", state.ChannelID, false, "-published-images", file)
}

func TestPublishedImagesPinBindingsAndContents(t *testing.T) {
	file, entry, _ := publicationImageFixture(t)
	writeImageManifest(t, file, entry)
	now := time.Now()
	_, snapshot, err := loadPublishedImages(file, now)
	require.NoError(t, err)
	entry["revision"] = "r2"
	writeImageManifest(t, file, entry)
	_, revised, err := loadPublishedImages(file, now)
	require.NoError(t, err)
	require.NotEqual(t, snapshot, revised)

	var replacement bytes.Buffer
	require.NoError(t, png.Encode(&replacement, image.NewGray(image.Rect(0, 0, 3, 3))))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), entry["file"]), replacement.Bytes(), 0600))
	_, _, err = loadPublishedImages(file, now)
	require.Error(t, err)
	entry["sha256"] = fmt.Sprintf("%x", sha256.Sum256(replacement.Bytes()))
	writeImageManifest(t, file, entry)
	_, changed, err := loadPublishedImages(file, now)
	require.NoError(t, err)
	require.NotEqual(t, revised, changed)
}

func TestPublishedImagesOmitExpiredEntries(t *testing.T) {
	file, entry, _ := publicationImageFixture(t)
	checkEmpty := func() {
		t.Helper()
		cfg, closeSources, err := (options{publishedImages: file}).supplements()
		require.NoError(t, err)
		closeSources()
		require.Empty(t, cfg.ReplyImages)
		require.Equal(t, "p2", cfg.Snapshot)
	}
	entry["expires"] = "2000-01-01T00:00:00Z"
	entry["file"] = "removed.png"
	writeImageManifest(t, file, entry)
	checkEmpty()
	require.NoError(t, os.WriteFile(file, []byte("[]"), 0600))
	checkEmpty()
}

func TestPublishedImagesRejectInvalidManifest(t *testing.T) {
	file, entry, _ := publicationImageFixture(t)
	o := options{publishedImages: file}
	reject := func() {
		t.Helper()
		cfg, _, err := o.supplements()
		require.Error(t, err)
		require.NotContains(t, err.Error(), "secret-")
		require.Empty(t, cfg.ReplyImages)
	}
	reject()
	for _, raw := range []string{"null", "[] []", "[{}]", "[]" + string(bytes.Repeat([]byte(" "), 1<<20))} {
		require.NoError(t, os.WriteFile(file, []byte(raw), 0600))
		reject()
	}
	writeImageManifest(t, file, entry, entry)
	reject()
	link := "tmp-20261219-symlink.png"
	require.NoError(t, os.Symlink(entry["file"], filepath.Join(filepath.Dir(file), link)))
	for key, bad := range map[string][]string{
		"id": {"", "file://secret-image"}, "product_id": {" "}, "source_ref": {""}, "revision": {""},
		"expires": {"", "0001-01-01T00:00:00Z"}, "sha256": {"", "bad"},
		"file": {file, "../secret-image", "..\\secret-image", link, ".", "https://example.org/in.png"},
	} {
		original := entry[key]
		for _, v := range bad {
			entry[key] = v
			writeImageManifest(t, file, entry)
			reject()
		}
		entry[key] = original
	}
	entry["download_code"] = "secret-inbound"
	writeImageManifest(t, file, entry)
	reject()
}
