package aftersales_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/clientkb"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/issueindex"
	"github.com/Tencent/WeKnora/internal/aftersales/publication"
	"github.com/Tencent/WeKnora/internal/aftersales/screenocr"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// replay.py and visual_cases.py must opt in. No ambient credential or
// environment variable can turn an ordinary go test into a model request.
var (
	nsagLive     = flag.String("nsag-live-deepseek", "", "explicitly replay via the selected channel's DeepSeek Flash model")
	nsagInput    = flag.String("nsag-input", "", "selected turns, without evaluation fields")
	nsagBaseline = flag.String("nsag-baseline-sha256", "", "digest of the selected baseline text turns from replay.py")
	nsagVisual   = flag.String("nsag-visual-sha256", "", "verified visual_cases.py input digest including ordered image IDs")
	nsagDirect   = flag.Bool("nsag-direct-images", false, "send the selected screenshots to the model instead of local OCR")
	nsagLinks    = flag.String("nsag-published-links", "", "optional approved link manifest for simulated delivery")
	nsagOut      = flag.String("nsag-out", "", "new private JSONL answer file")
)

type replayRef struct {
	Suite       string `json:"suite"`
	Case        string `json:"case_id"`
	Turn        string `json:"turn_id"`
	Index       int    `json:"turn_index"`
	Fingerprint string `json:"input_fingerprint"`
}

type nsagTurn struct {
	replayRef
	User   string   `json:"user"`
	Images []string `json:"images"`
}

// Check the entire selection before opening the model or sending the first prompt.
func readNSAGTurns(r io.Reader) ([]nsagTurn, error) {
	return decodeNSAGTurns(r, "supplemental")
}

func TestNSAGReplaySelectedBaseline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tmp-20261218-nsag-baseline.jsonl")
	write := func(data string) string {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
		return fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	}
	const input = `{"suite":"standard","case_id":"A","turn_id":"a","turn_index":1,"input_fingerprint":"abc","images":[],"user":"NSAG 登录失败"}`
	digest := write(input)
	_, _, err := readNSAGBundle(path, "")
	require.Error(t, err)
	turns, images, err := readNSAGSelection(path, "", digest)
	require.NoError(t, err)
	require.Empty(t, images)
	require.Equal(t, "standard", turns[0].Suite)
	_, _, err = readNSAGSelection(path, digest, digest)
	require.Error(t, err)
	write(input + "\n")
	_, _, err = readNSAGSelection(path, "", digest)
	require.Error(t, err)
	var many []string
	for i := range 11 {
		many = append(many, strings.Replace(input, `"A"`, fmt.Sprintf(`"A%d"`, i), 1))
	}
	for _, bad := range []string{
		strings.Replace(input, `"images":[]`, `"images":["pic"]`, 1),
		strings.Replace(input, `"user":`, `"checks":[],"user":`, 1),
		strings.Replace(input, "standard", "vision-regression", 1),
		strings.Replace(input, "standard", "field-regression", 1),
		strings.Join(many, "\n"),
	} {
		_, _, err = readNSAGSelection(path, "", write(bad))
		require.Error(t, err)
	}
}

func decodeNSAGTurns(r io.Reader, mode string) ([]nsagTurn, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var turns []nsagTurn
	hasImages := map[string]bool{}
	var prev nsagTurn
	for {
		var row nsagTurn
		err := dec.Decode(&row)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		field := row.Suite == "field-regression" && strings.HasPrefix(row.Case, "FIELD-")
		synthetic := row.Suite == "synthetic-regression" && strings.HasPrefix(row.Case, "SYN-")
		if row.Turn == "" || row.Fingerprint == "" || strings.TrimSpace(row.User) == "" {
			return nil, errors.New("incomplete replay turn")
		}
		switch mode {
		case "baseline":
			switch row.Suite {
			case "", "baseline", "archived-frozen", "vision-regression", "field-regression", "synthetic-regression":
				return nil, errors.New("invalid baseline text suite")
			}
			if row.Case == "" || len(row.Images) != 0 || row.Case != prev.Case && len(hasImages) >= 10 {
				return nil, errors.New("invalid baseline text selection")
			}
		case "visual":
			if row.Suite != "vision-regression" || !strings.HasPrefix(row.Case, "VISION-") || len(row.Images) > 4 {
				return nil, errors.New("invalid visual replay turn")
			}
		default:
			if (!field && !synthetic) || len(row.Images) != 0 {
				return nil, errors.New("invalid supplemental text turn")
			}
		}
		if row.Case != prev.Case {
			if _, seen := hasImages[row.Case]; seen || row.Index != 1 {
				return nil, errors.New("invalid case order")
			}
		} else if row.Index != prev.Index+1 || row.Suite != prev.Suite {
			return nil, errors.New("invalid turn order")
		}
		hasImages[row.Case] = hasImages[row.Case] || len(row.Images) > 0
		turns = append(turns, row)
		prev = row
	}
	if len(turns) == 0 {
		return nil, errors.New("empty replay")
	}
	for _, ok := range hasImages {
		if mode == "visual" && !ok {
			return nil, errors.New("visual case has no images")
		}
	}
	return turns, nil
}

type nsagImages map[string][]byte

func (images nsagImages) read(_ context.Context, code string) ([]byte, error) {
	if data, ok := images[code]; ok {
		return data, nil
	}
	return nil, a.ErrInput
}

func (images nsagImages) configure(c *a.Config, ocrPath string, direct bool) error {
	if len(images) == 0 {
		if direct {
			return errors.New("direct images require a verified visual selection")
		}
		return nil
	}
	if direct {
		c.Image, c.ImageOCR = images.read, nil
		c.Snapshot += "/images=direct"
		return nil
	}
	reader, err := screenocr.New(ocrPath)
	if err != nil {
		return err
	}
	helper, err := os.ReadFile(ocrPath)
	if err != nil {
		return err
	}
	c.Image, c.ImageOCR = images.read, reader
	c.Snapshot += fmt.Sprintf("/images=ocr/ocr=%x", sha256.Sum256(helper))
	return nil
}

func readNSAGBundle(path, digest string) ([]nsagTurn, nsagImages, error) {
	return readNSAGSelection(path, digest, "")
}

// Preload the exact verified bundle. Only directory entries are used as
// filenames, never strings taken from a question or an image reference.
func readNSAGSelection(path, digest, baseline string) ([]nsagTurn, nsagImages, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil, errors.New("invalid replay input")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	if baseline != "" {
		if digest != "" || fmt.Sprintf("%x", sha256.Sum256(data)) != baseline {
			return nil, nil, errors.New("invalid baseline selection or input changed")
		}
		turns, err := decodeNSAGTurns(bytes.NewReader(data), "baseline")
		return turns, nil, err
	}
	if digest == "" {
		turns, err := readNSAGTurns(bytes.NewReader(data))
		return turns, nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return nil, nil, errors.New("visual turn or image order changed")
	}
	turns, err := decodeNSAGTurns(bytes.NewReader(data), "visual")
	if err != nil {
		return nil, nil, err
	}
	images := nsagImages{}
	for _, row := range turns {
		for _, id := range row.Images {
			images[id] = nil
		}
	}
	dir := path + ".assets"
	info, err = os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, nil, errors.New("invalid image directory")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != len(images) {
		return nil, nil, errors.New("image set mismatch")
	}
	for _, file := range files {
		name := file.Name()
		info, err := file.Info()
		if _, ok := images[name]; !ok || err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 5<<20 {
			return nil, nil, errors.New("invalid image asset")
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != name {
			return nil, nil, errors.New("image content mismatch")
		}
		images[name] = raw
	}
	return turns, images, nil
}

func replayNSAG(t *testing.T, c a.Config, turns []nsagTurn, out io.Writer) {
	t.Helper()
	var trace []a.Diagnostic
	var mu sync.Mutex
	c.Observe = func(d a.Diagnostic) {
		mu.Lock()
		trace = append(trace, d)
		mu.Unlock()
	}
	c.ComposeGuidance = true
	c.Groups = map[string][]string{"room": {"nsag"}}
	s := open(t, c)
	snapshot := c.Snapshot + "/" + a.GuidanceRevision
	if len(c.ReplyLinks) > 0 {
		// Match the service's canonical manifest digest without exporting URLs.
		raw, err := json.Marshal(c.ReplyLinks)
		require.NoError(t, err)
		snapshot += fmt.Sprintf("/links/%x", sha256.Sum256(raw))
	}
	enc := json.NewEncoder(out)
	var sender string
	for i, row := range turns {
		// Opaque per-case senders isolate sessions. No case ID or evaluation
		// metadata enters the message. deliver() records a simulated receipt.
		if row.Index == 1 {
			sender = fmt.Sprintf("sender-%d", i)
		}
		m := message(fmt.Sprintf("q-%d", i), sender, row.User, time.Now().UnixMilli()+1)
		for j, digest := range row.Images {
			m.Images = append(m.Images, ingress.Image{Number: j + 1, Code: digest})
		}
		require.Equal(t, "queued", receive(t, s, m).Status)
		worked, err := s.Process(t.Context())
		require.True(t, worked)
		d := deliver(t, s, "sent")
		require.Equal(t, m.ID, d.MessageID)
		mu.Lock()
		events := trace
		trace = nil
		mu.Unlock()
		if len(c.ReplyLinks) > 0 {
			// Observe the actual handoff. A valid citation may lose its link
			// when the channel requests a shorter message.
			require.NotEmpty(t, events)
			last := len(events) - 1
			require.Equal(t, "delivery", events[last].Stage)
			link := a.Diagnostic{Turn: events[last].Turn, Stage: "published_link", Outcome: "absent"}
			if d.Link != nil {
				require.True(t, d.Composed && slices.Contains(c.ReplyLinks, *d.Link))
				raw, err := json.Marshal(d.Link)
				require.NoError(t, err)
				digest := sha256.Sum256(raw)
				link.Outcome, link.Sources = "attached", []string{fmt.Sprintf("%x", digest[:8])}
			}
			events = slices.Insert(events, last, link)
		}
		require.NoError(t, enc.Encode(struct {
			replayRef
			Snapshot string         `json:"snapshot"`
			Reply    string         `json:"simulated_reply"`
			Composed bool           `json:"composed"`
			Failed   bool           `json:"execution_failed"`
			Trace    []a.Diagnostic `json:"trace"`
		}{row.replayRef, snapshot, d.Text, d.Composed, err != nil, events}))
		if err != nil {
			t.Errorf("execution failed at turn %d (%T)", i+1, err)
		}
	}
}

func replayModel(ctx context.Context, db *gorm.DB, tenant uint64, channel string) (codex.Config, error) {
	var agent types.CustomAgent
	var model types.Model
	id := db.WithContext(ctx).Table("im_channels").Select("agent_id").
		Where("id=? AND tenant_id=? AND platform='dingtalk' AND scenario='after_sales' AND enabled=? AND deleted_at IS NULL", channel, tenant, true)
	err := db.WithContext(ctx).Select("config").Where("id IN (?) AND tenant_id=? AND is_builtin=?", id, tenant, false).Take(&agent).Error
	if err != nil || !agent.IsAgentMode() || agent.Config.ModelID == "" {
		return codex.Config{}, a.ErrAgent
	}
	err = db.WithContext(ctx).Where("id=? AND tenant_id=? AND is_builtin=? AND name=? AND type=? AND status=? AND source=?",
		agent.Config.ModelID, tenant, false, "deepseek-flash", types.ModelTypeKnowledgeQA, types.ModelStatusActive, types.ModelSourceRemote).Take(&model).Error
	if err != nil || codex.ResponsesProviderID(strings.TrimSuffix(model.Parameters.BaseURL, "/")) != "deepseek" || types.IsRedactedOrEmpty(model.Parameters.APIKey) {
		return codex.Config{}, a.ErrRuntime
	}
	return codex.Config{Model: model.Name, Provider: "deepseek", APIKey: model.Parameters.APIKey, Timeout: 110 * time.Second}, nil
}

func bindReplaySources(c *a.Config, root string, tenant uint64) error {
	// Only an absent directory disables an optional reader. A broken
	// inventory or an inaccessible path must fail as it does in serve.
	optional := func(name string) string {
		path := filepath.Join(root, "git", name)
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			return ""
		}
		return path
	}
	if err := c.BindSourceSnapshots(optional("gateway-sources"), optional("client-sources")); err != nil {
		return err
	}
	return c.BindReleaseSource(optional("sources"), tenant)
}

func TestLiveNSAGReplay(t *testing.T) {
	if *nsagLive == "" {
		t.Skip("select cases with replay.py or visual_cases.py --live-deepseek")
	}
	root := *nsagLive
	require.True(t, filepath.IsAbs(root) && filepath.IsAbs(*nsagInput) && filepath.IsAbs(*nsagOut))
	turns, images, err := readNSAGSelection(*nsagInput, *nsagVisual, *nsagBaseline)
	require.NoError(t, err)
	var links []a.PublishedLink
	if *nsagLinks != "" {
		require.True(t, filepath.IsAbs(*nsagLinks))
		links, err = a.LoadPublishedLinks(*nsagLinks)
		require.NoError(t, err)
	}
	out, err := os.OpenFile(*nsagOut, os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600)
	require.NoError(t, err)
	defer func() { require.NoError(t, out.Close()) }()

	read := func(path string, target any) {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil || json.Unmarshal(data, target) != nil {
			t.Fatal("invalid local replay configuration")
		}
	}
	var settings struct{ Tenant uint64 }
	var channel struct {
		ID string `json:"channel_id"`
	}
	var keys struct {
		System string `json:"SYSTEM_AES_KEY"`
	}
	read("config/settings.json", &settings)
	read("config/channel.json", &channel)
	read("private/keys.json", &keys)
	require.True(t, settings.Tenant > 0 && channel.ID != "" && keys.System != "")
	t.Setenv("SYSTEM_AES_KEY", keys.System)

	// Read a single publication. Only setup(t)'s disposable DB sees any writes.
	u := url.URL{Scheme: "file", Path: filepath.Join(root, "state/weknora.sqlite"), RawQuery: "mode=ro&_query_only=1&_busy_timeout=5000"}
	db, err := gorm.Open(sqlite.Open(u.String()), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()
	model, err := replayModel(t.Context(), db, settings.Tenant, channel.ID)
	require.NoError(t, err)
	bundle, err := publication.Load(t.Context(), db, settings.Tenant, "D")
	require.NoError(t, err)
	require.NotEmpty(t, bundle.Engine.GitPublication().Skills)
	current, err := filepath.EvalSymlinks(filepath.Join(root, "state/snapshots/current"))
	require.NoError(t, err)
	kb, err := clientkb.Open(filepath.Join(current, "knowledge.sqlite"))
	require.NoError(t, err)
	defer kb.Close()
	idx, err := issueindex.Open(filepath.Join(current, "nsag-redmine.json"))
	require.NoError(t, err)
	model.NodePath, err = exec.LookPath("node")
	require.NoError(t, err)
	model.SDKPath, err = filepath.Abs("../../cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js")
	require.NoError(t, err)
	model.HomeDir = t.TempDir()
	c := setup(t)
	c.Runtime, err = codex.New(model)
	require.NoError(t, err)
	c.Timeout = 115 * time.Second
	c.ReplyLinks = links
	c.Knowledge, c.Products = bundle.Engine, bundle.Products
	c.ClientKnowledge, c.ReadIssues = kb, idx.Read
	c.Snapshot = strings.Join([]string{model.Model, bundle.ID, kb.Revision(), idx.Revision(), codex.BridgeRevision()}, "/")
	require.NoError(t, bindReplaySources(&c, root, settings.Tenant))
	require.NoError(t, images.configure(&c, filepath.Join(root, "bin", "aftersales-ocr"), *nsagDirect))
	replayNSAG(t, c, turns, out)
}
