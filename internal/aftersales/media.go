package aftersales

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const maxScreenRunes = 1600

type imageRef struct {
	MessageRef string `json:"message_ref"`
	ObjectRef  string `json:"object_ref"`
	Number     int    `json:"image_no"`
	OCR        string `json:"ocr_text,omitempty"`
}
type picture struct {
	imageRef
	// Private to the delivered case, never OCR or a verified device fact.
	Monitor *codex.MonitorRow `json:",omitempty"`
	Expires int64
	Data    []byte
	Text    string
}

// PublishedImage is supplied by the operator with the publication snapshot.
// It cannot be created by a customer attachment or an SDK response.
type PublishedImage struct {
	ID, ProductID, SourceRef, Revision string
	Expires                            time.Time
	Data                               []byte
}

// CheckPublishedImages inspects the active entries returned by the manifest
// loader. Read the catalog and the reviewed passages in one service snapshot.
// This is diagnostic only. No check result grants permission to send a file.
func CheckPublishedImages(ctx context.Context, db *gorm.DB, tenant uint64, images []PublishedImage) retrieval.ImageBindingReport {
	if len(images) == 0 {
		return retrieval.ImageBindingReport{Reasons: map[string]int{}}
	}
	snap, err := publication.Load(ctx, db, tenant, "D")
	if err != nil {
		return retrieval.ImageBindingReport{Unverified: len(images), Reasons: map[string]int{"publication_unavailable": len(images)}}
	}
	versions := map[string][]string{}
	for _, p := range snap.Products {
		for _, v := range p.Versions {
			if v.Status == "active" || v.Status == "retired" {
				versions[p.ID] = append(versions[p.ID], v.Version)
			}
		}
	}
	refs := make([]retrieval.ImageBinding, len(images))
	for i, im := range images {
		refs[i] = retrieval.ImageBinding{ProductID: im.ProductID, SourceRef: im.SourceRef, Revision: im.Revision}
	}
	return snap.Engine.CheckImageBindings(refs, versions)
}

// ValidData checks the same decoding and re-encoding limits as New, without
// requiring an active channel or retaining a second copy of the image.
func (im PublishedImage) ValidData() bool {
	return len(im.SanitizedData()) > 0
}

// SanitizedData applies the same decode limits and strips file metadata.
func (im PublishedImage) SanitizedData() []byte { return cleanImage(im.Data) }

// The resolver supplies already redacted screenshots. Re-encoding also strips
// metadata. Never treat a download code or a model reply as a local path.
func cleanImage(raw []byte) []byte {
	return reencodeImage(raw, false)
}

// User photos may be compact JPEGs whose lossless PNG representation is
// larger than the transport limit. Keep their full dimensions in this case.
func cleanInputImage(raw []byte) []byte {
	return reencodeImage(raw, true)
}

func reencodeImage(raw []byte, allowJPEG bool) []byte {
	const limit = 5 << 20
	if len(raw) == 0 || len(raw) > limit {
		return nil
	}
	c, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "png" && format != "jpeg") || c.Width < 1 || c.Height < 1 || c.Width > 8192 || c.Height > 8192 || c.Width*c.Height > 12e6 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	var b bytes.Buffer
	if png.Encode(&b, img) == nil && b.Len() <= limit {
		return b.Bytes()
	}
	if allowJPEG && format == "jpeg" {
		b.Reset()
		if jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}) == nil && b.Len() <= limit {
			return b.Bytes()
		}
	}
	return nil
}

func (s *Service) pictures(ctx context.Context, t turn, in input, p *modelInput) ([]picture, error) {
	var pics []picture
	for i, im := range in.Message.Images {
		if im.Number != i+1 || i >= len(in.Codes) {
			return nil, ErrInput
		}
		var data []byte
		if im.Number <= 4 && s.cfg.Image != nil && in.Codes[i] != "" {
			if err := s.current(ctx, t); err != nil {
				return nil, err
			}
			if in.archiveImages != nil {
				data = in.archiveImages[im.Number]
			} else if raw, err := s.cfg.Image(ctx, in.Codes[i]); err == nil {
				data = cleanInputImage(raw)
			}
		}
		if len(data) == 0 {
			p.Missing = append(p.Missing, im.Number)
			continue
		}
		pic := picture{imageRef: imageRef{MessageRef: t.ID, ObjectRef: uuid.NewString(), Number: im.Number}, Expires: s.cfg.Clock().Add(time.Hour).UnixMilli(), Data: data}
		if s.cfg.ImageOCR != nil {
			if err := s.current(ctx, t); err != nil {
				return nil, err
			}
			start := time.Now()
			text, err := s.cfg.ImageOCR(ctx, data)
			// Redact the complete input before truncating. A cutoff must not
			// separate a credential prefix from the value it protects.
			text = strings.TrimSpace(privacy.ScreenText(confirmPanelExtensions(text)))
			if err != nil || strings.TrimSpace(strings.ReplaceAll(text, types.RedactedMemoryPlaceholder, "")) == "" {
				s.observe(t, start, Diagnostic{Stage: "image_ocr", Outcome: "unreadable"})
				p.Missing = append(p.Missing, im.Number)
				continue
			}
			pic.Data = nil
			runes := []rune(text)
			pic.OCR = string(runes[:min(maxScreenRunes, len(runes))])
			s.observe(t, start, Diagnostic{Stage: "image_ocr", Outcome: "read"})
		}
		if s.cfg.ImageText != nil {
			if err := s.current(ctx, t); err != nil {
				return nil, err
			}
			if label, err := s.cfg.ImageText(ctx, data); err == nil && len(label) <= 4096 {
				pic.Text = privacy.Text(label)
			}
		}
		pics = append(pics, pic)
	}
	return pics, nil
}

// An explicit pair of fields can narrow a clarification, never grant a
// version to a tool. Reject partial labels, extra devices and comparison pages.
var installedScreen = regexp.MustCompile(`(?i)^(?:(?:关于本机|系统信息|设备信息)[ \t]*\r?\n)?` +
	`[ \t]*(?:产品(?:名称)?|product(?: name)?)[ \t]*[：:][ \t]*NSAG[ \t]*\r?\n` +
	`[ \t]*(?:当前安装版本号?|已安装版本号?|installed version|upgradeVersion)[ \t]*[：:=][ \t]*v?(7\.0\.\d+\.\d+)$`)

func (p *modelInput) imageVersionCandidate(next conversation, item codex.AnswerItem) string {
	if item.Field != "version" && item.Field != "product_version" || len(item.Options)+len(p.Missing) != 0 ||
		len(next.Pictures) != 1 || p.exactProduct("NSAG") != "nsag" || len(next.Site) > 1 {
		return ""
	}
	pic := next.Pictures[0]
	if pic.Text != "" {
		return ""
	}
	labels := pic.OCR
	if hint := item.ImageVersionHint; hint != nil {
		// Only the single image actually sent to the model can be quoted.
		// Direct input does not run OCR, and cannot override OCR-only input.
		if len(pic.Data) == 0 || pic.OCR != "" || hint.ImageNo != pic.Number ||
			len(p.Images) != 1 || p.Images[0] != pic.imageRef {
			return ""
		}
		labels = hint.Labels
	}
	if labels == "" || len([]rune(labels)) >= 1600 {
		return ""
	}
	// A replacement screenshot can be a different device. Only prompt on
	// the original turn or after a deliberate choice among those pictures.
	if p.Previous != nil && (p.Previous.Selected == nil || p.Previous.Selected.ObjectRef != pic.ObjectRef) {
		return ""
	}
	if len(next.Site) == 1 {
		o := next.Site[0]
		if o.ProductID != "nsag" || o.Version != "" || catalog.Role(o.Role) != "current" ||
			o.ObjectRef != pic.ObjectRef && (o.Source != pic.MessageRef || deviceLabel.MatchString(next.Original)) {
			return ""
		}
	}
	subject := catalog.Observation{ProductID: "nsag", Role: "current"}
	if !p.versionSubject(item.Question, subject) || !p.versionSubject(next.Original, subject) ||
		deviceLabel.MatchString(item.Question) || releaseUpdate.MatchString(next.Original) {
		return ""
	}
	match := installedScreen.FindStringSubmatch(labels)
	if match == nil || catalog.NSAGIndexRef(match[1]) == "" {
		return ""
	}
	return match[1]
}

func (p *modelInput) confirmedImageVersion(m ingress.Message, prev conversation) string {
	if prev.PendingImageVersion == "" || prev.Question == nil || len(prev.Pictures) != 1 ||
		len(m.Images)+len(m.QuotedImages) != 0 || len(prev.Facts) >= 8 || !prev.recentReply(m) {
		return ""
	}
	text := strings.TrimSpace(m.Text)
	if text == "确认" {
		return prev.PendingImageVersion
	}
	// The user may correct the reading with an explicit product and release.
	if parts := namedVersionAnswer.FindStringSubmatch(text); parts != nil && strings.EqualFold(parts[1], "NSAG") &&
		!deviceLabel.MatchString(text) && len(p.Site) == 1 && p.Site[0].ProductID == "nsag" &&
		catalog.Role(p.Site[0].Role) == "current" && catalog.NSAGIndexRef(p.Site[0].Version) != "" {
		return p.Site[0].Version
	}
	return ""
}

// Keep current attachments first and use only a bounded recent set from a
// verified continuation. Attachment numbers can repeat across messages.
func mergeFieldPictures(current, recent []picture, now int64) []picture {
	pics := slices.Clone(current)
	for _, pic := range recent {
		if len(pics) >= 4 {
			break
		}
		if pic.Expires <= now || len(pic.Data) == 0 || slices.ContainsFunc(pics, func(existing picture) bool {
			return existing.MessageRef == pic.MessageRef && existing.ObjectRef == pic.ObjectRef && existing.Number == pic.Number
		}) {
			continue
		}
		pics = append(pics, pic)
	}
	return pics
}

func stageImages(pics []picture, in *codex.Input) (func(), error) {
	if len(pics) == 0 {
		return func() {}, nil
	}
	prefix := "tmp-" + time.Now().Format("20060102") + "-support-"
	dir, err := os.MkdirTemp("", prefix+"images-")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	for i, pic := range pics {
		ext := ".png"
		if http.DetectContentType(pic.Data) == "image/jpeg" {
			ext = ".jpg"
		}
		path := filepath.Join(dir, prefix+"image-"+strconv.Itoa(i+1)+ext)
		if err := os.WriteFile(path, pic.Data, 0600); err != nil {
			cleanup()
			return nil, err
		}
		in.Images = append(in.Images, path)
	}
	return cleanup, nil
}

// An absent image and a caption asking only to look at it provide no
// evidence to a model. Keep any substantive text on the normal route.
var imageOnlyRequest = regexp.MustCompile(`^(?:(?:请|麻烦)?(?:帮忙|帮我)?(?:看(?:看|一下|下)?)?(?:截图|图片|图)[。！？!?]?)?$`)

func missingNotice(missing []int, enabled bool) string {
	if !enabled {
		return "当前未启用截图读取，请用文字补充截图中的报错和关键字段。"
	}
	var labels []string
	for _, n := range missing {
		labels = append(labels, strconv.Itoa(n))
	}
	notice := "未能处理原图 " + strings.Join(labels, "、") + "。"
	if missing[len(missing)-1] > 4 {
		notice += "每条消息只读取前 4 张图片。"
	}
	return notice + "请用文字补充报错和关键字段，或单独补发脱敏截图。"
}

var imageHint = regexp.MustCompile(`(?m)(^|[。！？])[ \t]*(?:请(?:逐项)?对照下图(?:示位置)?|见下图)。`)

// Only standalone pointers in prose are expendable. Preserve instructions,
// fenced examples and the independently verified citation suffix.
func withoutImageHint(body string) string {
	text, _, _ := strings.Cut(body, "〔")
	if !strings.Contains(text, "下图") {
		return body
	}
	parts := strings.Split(text, "```")
	for i := 0; i < len(parts); i += 2 {
		parts[i] = imageHint.ReplaceAllString(parts[i], "$1")
	}
	return strings.TrimSpace(strings.Join(parts, "```")) + body[len(text):]
}

func (im PublishedImage) matches(c citation, now time.Time) bool {
	return im.ProductID == c.product && im.SourceRef == c.item.SourceRef && im.Revision == c.item.SourceRevision && im.Expires.After(now)
}

func (tools *turnTools) manualImages(sections []manualSection) map[string][]string {
	if len(sections) == 0 || len(tools.service.cfg.ReplyImages) == 0 {
		return nil
	}
	images := make(map[string][]string)
	for _, section := range sections {
		if tools.evidence[section.ID].original && images[section.ID] == nil {
			tools.includeImages(images, section.ID)
		}
	}
	return images
}

// Expose only image IDs for exact passages returned to the model.
// Other pages and related document titles do not grant image choices.
func (tools *turnTools) includeImages(images map[string][]string, evidenceID string) {
	for _, im := range tools.service.cfg.ReplyImages {
		if im.matches(tools.evidence[evidenceID], tools.service.cfg.Clock()) {
			images[evidenceID] = append(images[evidenceID], im.ID)
		}
	}
}

func (tools *turnTools) approvedImage(id string, used map[string]bool) (PublishedImage, bool) {
	for _, im := range tools.service.cfg.ReplyImages {
		if im.ID != id {
			continue
		}
		for evidenceID := range used {
			if im.matches(tools.evidence[evidenceID], tools.service.cfg.Clock()) {
				return im, true
			}
		}
	}
	return PublishedImage{}, false
}
