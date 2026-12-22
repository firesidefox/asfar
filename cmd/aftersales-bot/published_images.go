package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales"
)

type publishedImageEntry struct {
	ID        string    `json:"id"`
	ProductID string    `json:"product_id"`
	SourceRef string    `json:"source_ref"`
	Revision  string    `json:"revision"`
	Expires   time.Time `json:"expires"`
	File      string    `json:"file"`
	SHA256    string    `json:"sha256"`
}

// Only the opaque ID is ever offered to the model, in the format accepted by
// codex.Result.Validate. Neither an input attachment nor a tool can set File.
var publishedImageID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._:-]{0,255}$`)

func (e publishedImageEntry) valid() bool {
	for _, s := range []string{e.ProductID, e.SourceRef, e.Revision, e.File} {
		if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, "\r\n\t\x00") {
			return false
		}
	}
	sum, err := hex.DecodeString(e.SHA256)
	return err == nil && len(sum) == sha256.Size && publishedImageID.MatchString(e.ID) &&
		!e.Expires.IsZero() && e.File != "." && e.File != ".." && !strings.ContainsAny(e.File, "/\\:")
}

func readPublicationFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, aftersales.ErrInput
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, aftersales.ErrInput
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, aftersales.ErrInput
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, aftersales.ErrInput
	}
	return data, nil
}

func loadPublishedImages(path string, now time.Time) ([]aftersales.PublishedImage, string, error) {
	raw, err := readPublicationFile(path, 1<<20)
	if err != nil {
		return nil, "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var entries []publishedImageEntry
	if decoder.Decode(&entries) != nil || entries == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, "", aftersales.ErrInput
	}
	var images []aftersales.PublishedImage
	seen := make(map[string]bool)
	dir, _ := filepath.Split(path)
	remaining := int64(32 << 20)
	// Hash the active bindings and their verified content hashes in order.
	snapshot := sha256.New()
	encode := json.NewEncoder(snapshot)
	for _, e := range entries {
		if !e.valid() || seen[e.ID] {
			return nil, "", aftersales.ErrInput
		}
		seen[e.ID] = true
		if !e.Expires.After(now) {
			continue
		}
		data, err := readPublicationFile(dir+e.File, min(5<<20, remaining))
		if err != nil || !strings.EqualFold(e.SHA256, fmt.Sprintf("%x", sha256.Sum256(data))) {
			return nil, "", aftersales.ErrInput
		}
		im := aftersales.PublishedImage{
			ID: e.ID, ProductID: e.ProductID, SourceRef: e.SourceRef, Revision: e.Revision,
			Expires: e.Expires, Data: data,
		}
		if !im.ValidData() || encode.Encode(e) != nil {
			return nil, "", aftersales.ErrInput
		}
		remaining -= int64(len(data))
		images = append(images, im)
	}
	if len(images) == 0 {
		return nil, "", nil
	}
	return images, hex.EncodeToString(snapshot.Sum(nil)), nil
}
