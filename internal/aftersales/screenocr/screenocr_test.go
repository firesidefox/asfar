package screenocr_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/screenocr"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

func screenshot(t *testing.T, lines ...string) []byte {
	t.Helper()
	if len(lines) == 0 {
		lines = []string{"NSAG 7.0.29.2"}
	}
	f, err := opentype.Parse(goregular.TTF)
	require.NoError(t, err)
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 48, DPI: 72})
	require.NoError(t, err)
	defer face.Close()
	width := 780
	if strings.Contains(lines[0], "\t") {
		width = 1580
	}
	img := image.NewRGBA(image.Rect(0, 0, width, 118*len(lines)))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	d := font.Drawer{Dst: img, Src: image.NewUniform(color.Black), Face: face}
	for i, line := range lines {
		for col, cell := range strings.Split(line, "\t") {
			d.Dot = fixed.P(32+520*col, 76+118*i)
			d.DrawString(cell)
		}
	}
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, img))
	return data.Bytes()
}

func executable(t *testing.T, code string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tmp-"+time.Now().Format("20060102")+"-screen-ocr.sh")
	script := "#!/bin/sh\nset -eu\n" + `
[ "$#" -eq 1 ] && [ "$HOME" = "$1" ] && [ "$TMPDIR" = "$1" ] || exit 1
[ -z "${TEST_PRIVATE_SETTING:-}" ] || exit 2
set -- "$1"/*.png
[ "$#" -eq 1 ] && [ -s "$1" ] || exit 3
case "$(ls -ld "$HOME")" in drwx------*) ;; *) exit 4 ;; esac
case "$(ls -l "$1")" in -rw-------*) ;; *) exit 5 ;; esac
name=${1##*/}
ok() { printf '{"file":"%s","status":"ok","text":"NSAG 7.0.29.2\\n登录失败"}\n' "$name"; }
` + code + "\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0700))
	return path
}

func TestTrustedExecutable(t *testing.T) {
	bin := executable(t, "ok")
	link := bin + ".link"
	require.NoError(t, os.Symlink(bin, link))
	for _, path := range []string{"", "./ocr", filepath.Dir(bin), link, bin + ".absent"} {
		_, err := screenocr.New(path)
		require.Error(t, err)
	}
	for _, mode := range []os.FileMode{0600, 0777} {
		require.NoError(t, os.Chmod(bin, mode))
		_, err := screenocr.New(bin)
		require.Error(t, err)
	}
}

func TestPrivateDirectoryAndCleanup(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TEST_PRIVATE_SETTING", "not-for-helper")
	read, err := screenocr.New(executable(t, "ok"))
	require.NoError(t, err)
	t.Setenv("TMPDIR", root)
	text, err := read(t.Context(), screenshot(t))
	require.NoError(t, err)
	require.Equal(t, "NSAG 7.0.29.2\n登录失败", text)
	for _, payload := range [][]byte{nil, []byte("not a PNG"), make([]byte, (5<<20)+1)} {
		text, err = read(t.Context(), payload)
		require.Error(t, err)
		require.Empty(t, text)
	}
	items, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, items)
}

func TestRejectAmbiguousOrFailedResults(t *testing.T) {
	data := screenshot(t)
	for _, code := range []string{
		"ok; ok",
		"name=unrelated.png; ok",
		"ok; echo private-data >&2; exit 1",
		"echo private-data",
		`printf '{"file":"%s","status":"failed","text":"private-data"}' "$name"`,
		`printf '{"file":"%s","status":"ok","text":"  "}' "$name"`,
		`printf '{"file":"%s","status":"ok","text":"private-data","other":"unexpected"}' "$name"`,
		`printf '{"file":"wrong","file":"%s","status":"ok","text":"private-data"}' "$name"`,
		`ok; printf '%100000s' ' '`,
	} {
		root := t.TempDir()
		read, err := screenocr.New(executable(t, code))
		require.NoError(t, err)
		t.Setenv("TMPDIR", root)
		text, err := read(t.Context(), data)
		require.Error(t, err, code)
		require.Empty(t, text)
		require.NotContains(t, err.Error(), "private-data")
		require.NotContains(t, err.Error(), root)
		items, err := os.ReadDir(root)
		require.NoError(t, err)
		require.Empty(t, items)
	}
}

func TestVisionColdStart(t *testing.T) {
	if testing.Short() {
		t.Skip("simulate slow Vision initialization")
	}
	read, err := screenocr.New(executable(t, "sleep 9; ok"))
	require.NoError(t, err)
	data := screenshot(t)
	_, err = read(t.Context(), []byte("invalid"))
	require.Error(t, err)
	text, err := read(t.Context(), data)
	require.NoError(t, err)
	require.Contains(t, text, "NSAG")
	_, err = read(t.Context(), data)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestCancellationCleansUp(t *testing.T) {
	read, err := screenocr.New(executable(t, "exec sleep 15"))
	require.NoError(t, err)
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	data := screenshot(t)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	text, err := read(ctx, data)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Empty(t, text)
	items, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, items)
}

func TestLocalVision(t *testing.T) {
	path := os.Getenv("WEKNORA_TEST_SCREEN_OCR")
	if path == "" {
		t.Skip("set WEKNORA_TEST_SCREEN_OCR to the compiled cmd/aftersales-eval/ocr.swift")
	}
	read, err := screenocr.New(path)
	require.NoError(t, err)
	text, err := read(t.Context(), screenshot(t))
	require.NoError(t, err)
	require.Contains(t, text, "NSAG")
	require.Contains(t, text, "7.0.29.2")
	text, err = read(t.Context(), screenshot(t, "Product: NSAG", "Installed Version: 7.0.29.2"))
	require.NoError(t, err)
	require.Equal(t, "Product: NSAG\nInstalled Version: 7.0.29.2", text)
}

func TestNetworkTableVision(t *testing.T) {
	path := os.Getenv("WEKNORA_TEST_SCREEN_OCR")
	if path == "" {
		t.Skip("set WEKNORA_TEST_SCREEN_OCR to the compiled cmd/aftersales-eval/ocr.swift")
	}
	read, err := screenocr.New(path)
	require.NoError(t, err)
	// Vision may enumerate columns before rows. Use a different order and
	// different names from the support examples to catch offset errors.
	lines := []string{"Name\tStatus\tType", "main.css\t404\tstylesheet", "app.js\t403\tscript", "home.html\t200\tdocument"}
	text, err := read(t.Context(), screenshot(t, lines...))
	require.NoError(t, err)
	require.Equal(t, strings.ToLower(strings.Join(lines, "\n")), strings.ToLower(text))
	text, err = read(t.Context(), screenshot(t, lines[0], "main.css\t\tstylesheet", lines[2], lines[3]))
	require.NoError(t, err)
	require.NotContains(t, text, "main.css\t403")
}
