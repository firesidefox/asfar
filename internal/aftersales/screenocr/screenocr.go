// Package screenocr runs the local cmd/aftersales-eval/ocr.swift helper.
package screenocr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var errRead = errors.New("screenocr: screenshot text unavailable")

// New returns a reader for a single re-encoded PNG or JPEG screenshot.
// The text is untrusted. Callers must redact it before use and never log it.
func New(path string) (func(context.Context, []byte) (string, error), error) {
	info, err := os.Lstat(path)
	if err != nil || !filepath.IsAbs(path) || !info.Mode().IsRegular() ||
		info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 {
		return nil, errors.New("screenocr: expected an absolute path to a trusted local executable")
	}
	var started atomic.Bool
	return func(ctx context.Context, data []byte) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if len(data) > 5<<20 {
			return "", errRead
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || (format != "png" && format != "jpeg") || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 12e6 {
			return "", errRead
		}
		dir, err := os.MkdirTemp("", "tmp-"+time.Now().Format("20060102")+"-screen-ocr-")
		if err != nil {
			return "", errRead
		}
		defer os.RemoveAll(dir)
		ext := ".png"
		if format == "jpeg" {
			ext = ".jpg"
		}
		name := filepath.Base(dir) + ext
		if os.WriteFile(filepath.Join(dir, name), data, 0600) != nil {
			return "", errRead
		}

		// Vision can compile its on-device model on the first request.
		// Allow this once per reader, always within the parent turn deadline.
		timeout := 8 * time.Second
		if !started.Swap(true) {
			timeout = 35 * time.Second
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, dir)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=/usr/bin:/bin"}
		cmd.WaitDelay = time.Second
		var out boundedOutput
		cmd.Stdout = &out
		err = cmd.Run()
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil {
			return "", errRead
		}
		return result(out.buf.Bytes(), name)
	}, nil
}

type boundedOutput struct{ buf bytes.Buffer }

func (o *boundedOutput) Write(p []byte) (int, error) {
	if o.buf.Len()+len(p) > 64<<10 {
		return 0, io.ErrShortWrite
	}
	return o.buf.Write(p)
}

// Require one flat result for exactly this file. Decoding directly into a
// struct would silently accept a duplicate file or status field.
func result(raw []byte, name string) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') || !utf8.Valid(raw) {
		return "", errRead
	}
	fields := make(map[string]string, 3)
	for dec.More() {
		key, err := dec.Token()
		if err != nil || key != "file" && key != "status" && key != "text" {
			return "", errRead
		}
		k := key.(string)
		var value string
		if _, duplicate := fields[k]; duplicate || dec.Decode(&value) != nil {
			return "", errRead
		}
		fields[k] = value
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return "", errRead
	}
	text := strings.TrimSpace(fields["text"])
	if _, err := dec.Token(); err != io.EOF || fields["file"] != name || fields["status"] != "ok" || text == "" {
		return "", errRead
	}
	return text, nil
}
