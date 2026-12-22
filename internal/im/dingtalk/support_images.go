package dingtalk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/im"
)

const maxSupportImages = 4

// ErrSupportImageUpload avoids exposing credentials, response bodies or media IDs.
var ErrSupportImageUpload = errors.New("support image upload failed")

var supportMediaID = regexp.MustCompile(`^@?[A-Za-z0-9_-]+$`)

func validSupportMediaID(id string) bool {
	return supportMediaID.MatchString(id) && !strings.EqualFold(id, "@all")
}

// Only accept bounded, complete PNGs already sanitized by the publication layer.
func validSupportPNG(raw []byte) bool {
	if len(raw) == 0 || len(raw) > 5<<20 {
		return false
	}
	c, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || c.Width > 8192 || c.Height > 8192 || c.Width*c.Height > 12e6 {
		return false
	}
	r := bytes.NewReader(raw)
	_, err = png.Decode(r)
	return err == nil && r.Len() == 0
}

// UploadSupportImages uploads an approved batch in order without sending a
// group message. A partial upload never authorizes a partial reply.
func (a *Adapter) UploadSupportImages(ctx context.Context, images [][]byte) ([]string, error) {
	if len(images) == 0 || len(images) > maxSupportImages || a.clientID == "" || a.clientSecret == "" {
		return nil, ErrSupportImageUpload
	}
	for _, raw := range images {
		if ctx.Err() != nil || !validSupportPNG(raw) {
			return nil, ErrSupportImageUpload
		}
	}
	client := supportHTTPClient()
	token, err := a.getAccessTokenWithClient(ctx, client)
	if err != nil {
		return nil, ErrSupportImageUpload
	}
	ids := make([]string, 0, len(images))
	uploaded := make(map[[sha256.Size]byte]string)
	for _, raw := range images {
		if ctx.Err() != nil {
			return nil, ErrSupportImageUpload
		}
		key := sha256.Sum256(raw)
		id, ok := uploaded[key]
		if !ok {
			id, err = uploadSupportPNG(ctx, client, token, raw)
			if err != nil {
				return nil, err
			}
			uploaded[key] = id
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func uploadSupportPNG(ctx context.Context, client *http.Client, token string, raw []byte) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="media"; filename="image.png"`},
		"Content-Type":        {"image/png"},
	})
	if err != nil {
		return "", ErrSupportImageUpload
	}
	if _, err := part.Write(raw); err != nil || form.Close() != nil {
		return "", ErrSupportImageUpload
	}
	query := url.Values{"access_token": {token}, "type": {"image"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oapi.dingtalk.com/media/upload?"+query.Encode(), &body)
	if err != nil {
		return "", ErrSupportImageUpload
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := client.Do(req)
	if err != nil {
		return "", ErrSupportImageUpload
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", ErrSupportImageUpload
	}
	data, err := im.ReadIMResponse(resp.Body)
	var result struct {
		Code *int64 `json:"errcode"`
		ID   string `json:"media_id"`
	}
	if err != nil || json.Unmarshal(data, &result) != nil || result.Code == nil || *result.Code != 0 || !validSupportMediaID(result.ID) {
		return "", ErrSupportImageUpload
	}
	return result.ID, nil
}
