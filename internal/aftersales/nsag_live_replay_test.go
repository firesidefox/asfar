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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/clientkb"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/issueindex"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/screenocr"
	"github.com/firesidefox/asfar/internal/aftersales/semantic"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	sqlitevec "github.com/asg017/sqlite-vec-go-bindings/cgo"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// replay.py and visual_cases.py must opt in. No ambient credential or
// environment variable can turn an ordinary go test into a model request.
var (
	nsagLive     = flag.String("nsag-live-deepseek", "", "explicitly replay via the selected channel's DeepSeek Flash model")
	nsagMiniMax  = flag.String("nsag-live-minimax", "", "explicitly replay via the selected channel's MiniMax-M3.1-Flash model")
	nsagLocal    = flag.String("nsag-live-ollama", "", "local replay with qwen3:4b-instruct (text or OCR) or qwen3-vl:2b (direct images)")
	nsagPort     = flag.String("nsag-ollama-port", "", "loopback Ollama port, default 11434")
	nsagInput    = flag.String("nsag-input", "", "selected turns, without evaluation fields")
	nsagBaseline = flag.String("nsag-baseline-sha256", "", "digest of the selected baseline text turns from replay.py")
	nsagVisual   = flag.String("nsag-visual-sha256", "", "verified visual_cases.py input digest including ordered image IDs")
	nsagDirect   = flag.Bool("nsag-direct-images", false, "send the selected screenshots to the model instead of local OCR")
	nsagLinks    = flag.String("nsag-published-links", "", "optional approved link manifest for simulated delivery")
	nsagOut      = flag.String("nsag-out", "", "new private JSONL answer file")
	nsagDrafts   = flag.String("nsag-drafts", "", "optional private JSONL model draft audit for field replay")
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
	User        string   `json:"user"`
	Images      []string `json:"images"`
	ReplyToTurn int      `json:"reply_to_turn,omitempty"` // Earlier bot reply within this case.
}

// Check the entire selection before opening the model or sending the first prompt.
func readNSAGTurns(r io.Reader) ([]nsagTurn, error) {
	return decodeNSAGTurns(r, "supplemental")
}

func TestNSAGReplayFieldVisualSelection(t *testing.T) {
	const rows = `{"suite":"field-regression","case_id":"FIELD-EXAMPLE","turn_id":"1","turn_index":1,"input_fingerprint":"first","user":"现场异常","images":[]}
{"suite":"field-regression","case_id":"FIELD-EXAMPLE","turn_id":"2","turn_index":2,"input_fingerprint":"second","user":"","images":["image-digest"]}`
	turns, err := decodeNSAGTurns(strings.NewReader(rows), "visual")
	require.NoError(t, err)
	require.Len(t, turns, 2)
	require.Equal(t, []string{"image-digest"}, turns[1].Images)
	_, err = decodeNSAGTurns(strings.NewReader(rows), "supplemental")
	require.Error(t, err)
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

const visualFollowups = "synthetic-visual-regression"

var visualFollowupID = regexp.MustCompile(`^SYN-[0-9]{8}-VISUAL-[A-Z0-9-]+-[0-9]{3}$`)

func decodeNSAGTurns(r io.Reader, mode string) ([]nsagTurn, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var turns []nsagTurn
	hasImages := map[string]bool{}
	var prev nsagTurn
	for {
		var row nsagTurn
		err := dec.Decode(&row)
		if prev.Suite == visualFollowups && row.Case != prev.Case && prev.Index < 2 {
			return nil, errors.New("visual follow-up has no second turn")
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		field := row.Suite == "field-regression" && strings.HasPrefix(row.Case, "FIELD-")
		synthetic := row.Suite == "synthetic-regression" && strings.HasPrefix(row.Case, "SYN-")
		photoOnly := mode == "visual" && (row.Suite == visualFollowups || field) && row.User == "" && len(row.Images) > 0
		if row.Turn == "" || row.Fingerprint == "" || !photoOnly && strings.TrimSpace(row.User) == "" {
			return nil, errors.New("incomplete replay turn")
		}
		switch mode {
		case "baseline":
			switch row.Suite {
			case "", "baseline", "archived-frozen", "vision-regression", visualFollowups, "field-regression", "synthetic-regression":
				return nil, errors.New("invalid baseline text suite")
			}
			if row.Case == "" || len(row.Images) != 0 || row.Case != prev.Case && len(hasImages) >= 10 {
				return nil, errors.New("invalid baseline text selection")
			}
		case "visual":
			baseline := row.Suite == "vision-regression" && strings.HasPrefix(row.Case, "VISION-")
			followup := row.Suite == visualFollowups && visualFollowupID.MatchString(row.Case)
			if (!baseline && !followup && !field) || len(row.Images) > 4 || prev.Suite != "" && row.Suite != prev.Suite {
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
		if row.ReplyToTurn < 0 || row.ReplyToTurn >= row.Index {
			return nil, errors.New("invalid quoted turn")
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

// Only the disposable test DB contains the synthetic enterprise and shift.
// Use the pilot's business date away from midnight. Products and sources
// are loaded separately from the read-only publication.
func nsagPilotConfig(t *testing.T) a.Config {
	t.Helper()
	p := newPilot(t)
	p.now = p.now.Add(-12 * time.Hour)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	start := time.Now()
	p.c.Clock = func() time.Time { return p.now.Add(time.Since(start)) }
	p.c.ProductDB = nil
	p.c.ConfiguredGroupsOnly = true
	return p.c
}

type nsagHandoff struct {
	EventID string
	State   string
	Current bool
}

// Read the decision before the simulated receipt changes pending to sent.
func nsagHandoffs(t *testing.T, db *gorm.DB, turnID string) []nsagHandoff {
	t.Helper()
	var states []nsagHandoff
	require.NoError(t, db.Raw(`SELECT d.id AS event_id, d.turn_id=t.id AS current, CASE
 WHEN d.turn_id=t.id AND m.status='pending' AND d.status='pending' THEN 'registered'
 WHEN d.turn_id=t.id AND m.status IN ('cancelled','blocked') THEN m.status
 WHEN d.turn_id<>t.id AND m.status='cancelled' THEN 'existing_cancelled'
 WHEN d.turn_id<>t.id AND m.status='sent' AND d.status='sent' THEN
   CASE WHEN d.resolved_ms>0 THEN 'existing_resolved' ELSE 'existing_open' END
 ELSE 'unconfirmed' END AS state
 FROM support_turns t JOIN support_matters m ON m.case_id=t.ticket_id
 JOIN support_delivery_tasks d ON d.id=m.event_id AND d.decision_revision=m.execution_epoch
 JOIN support_turns origin ON origin.id=d.turn_id AND origin.state_id=t.state_id AND origin.session_epoch=t.session_epoch
 WHERE t.id=? AND origin.binding_revision=t.binding_revision AND d.kind='escalation'
 AND d.status<>'reopened' AND m.status<>'superseded' ORDER BY d.id,m.id`, turnID).Scan(&states).Error)
	return states
}

// This optional proof is for a single open matter in an isolated session.
// Inspect the committed receipt, including other attempts and registrations.
// Multi-matter traces retain their ordinary diagnostics without this proof.
func nsagReceiptProof(t *testing.T, db *gorm.DB, d a.Delivery, matters []nsagHandoff) []string {
	t.Helper()
	if len(matters) != 1 || d.TurnID == "" {
		return nil
	}
	m := matters[0]
	if m.Current {
		if m.State != "registered" || d.ProductID != "nsag" || !slices.Equal(d.AtUserIDs, []string{"a"}) ||
			!strings.Contains(d.Text, "关联记录　"+m.EventID) {
			return nil
		}
	} else if m.State != "existing_open" || d.ProductID != "" || len(d.AtUserIDs) != 0 ||
		!strings.Contains(d.Text, "〔"+m.EventID+"〕") {
		return nil
	}
	var single bool
	require.NoError(t, db.Raw(`SELECT count(*)=1 AND count(CASE WHEN
 d.id=? AND d.status='sent' AND d.resolved_ms=0 AND d.target='nsag' AND d.attempt_no=1
 AND m.status='sent' AND m.decision_cipher<>'' AND m.execution_epoch=d.decision_revision AND m.case_id=t.ticket_id
 AND a.status='sent' AND a.late_status='' AND a.handed_ms>0 AND a.attempt_no=1 AND a.decision_revision=d.decision_revision
 AND a.staff_json='["a"]' AND a.staff_json=d.staff_json
 AND a.message_id=d.message_id AND d.message_id='out-' || origin.source_message_id THEN 1 END)=1
 FROM support_turns t JOIN support_turns origin ON origin.state_id=t.state_id AND origin.session_epoch=t.session_epoch
 JOIN support_delivery_tasks d ON d.turn_id=origin.id AND d.kind='escalation'
 LEFT JOIN support_delivery_attempts a ON a.task_id=d.id
 LEFT JOIN support_matters m ON m.event_id=d.id
 WHERE t.id=?`, m.EventID, d.TurnID).Scan(&single).Error)
	if !single {
		return nil
	}
	key := sha256.Sum256([]byte("nsag-handoff:" + m.EventID))
	return []string{fmt.Sprintf("%x", key[:8])}
}

// Local replay metadata only. A count of one cannot distinguish selecting
// the first screenshot from selecting the second after a multi-image turn.
type replayEvent struct {
	a.Diagnostic
	ImageNumbers   []int `json:"image_numbers,omitempty"`
	FieldExchanges int   `json:"field_exchanges,omitempty"`
}

// Inspect the first runtime call only. An OCR read records decoding, not
// whether the same text was actually supplied again on a later turn.
func replayImageInput(t *testing.T, in codex.Input, current string, uploads map[string]int, direct bool) replayEvent {
	t.Helper()
	var prompt struct {
		Ref          string            `json:"message_ref"`
		FieldHistory []json.RawMessage `json:"field_history"`
		Images       []struct {
			Ref    string `json:"message_ref"`
			Number int    `json:"image_no"`
			Text   string `json:"ocr_text"`
		} `json:"images"`
	}
	require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
	require.True(t, prompt.Ref == current && current != "")
	d := replayEvent{Diagnostic: a.Diagnostic{Turn: fmt.Sprintf("%x", sha256.Sum256([]byte(current)))[:16],
		Stage: "replay_images", Outcome: "none", ImageCount: len(prompt.Images)}, FieldExchanges: len(prompt.FieldHistory)}
	if direct {
		require.Len(t, in.Images, len(prompt.Images))
	} else {
		require.Empty(t, in.Images)
	}
	last := map[string]int{}
	var currentSeen, previousSeen bool
	for _, pic := range prompt.Images {
		require.True(t, pic.Number > last[pic.Ref] && pic.Number <= uploads[pic.Ref],
			"image order or owner does not match a supplied attachment in this case")
		require.Equal(t, direct, pic.Text == "")
		d.ImageNumbers = append(d.ImageNumbers, pic.Number)
		last[pic.Ref] = pic.Number
		if pic.Ref == current {
			require.False(t, previousSeen, "current attachments must precede previous attachments")
			currentSeen = true
		} else {
			previousSeen = true
		}
	}
	switch {
	case currentSeen && previousSeen:
		d.Outcome = "mixed"
	case currentSeen:
		d.Outcome = "current"
	case previousSeen:
		d.Outcome = "previous"
	}
	return d
}

func replayNSAG(t *testing.T, c a.Config, turns []nsagTurn, out io.Writer) {
	t.Helper()
	var trace []replayEvent
	var mu sync.Mutex
	observe := func(d replayEvent) {
		mu.Lock()
		trace = append(trace, d)
		mu.Unlock()
	}
	c.Observe = func(d a.Diagnostic) { observe(replayEvent{Diagnostic: d}) }
	c.ComposeGuidance = true
	c.Groups = map[string][]string{"room": {"nsag"}}
	uploads := map[string]int{}
	var current string
	var active nsagTurn
	var observed sync.Once
	visual := slices.ContainsFunc(turns, func(turn nsagTurn) bool { return len(turn.Images) > 0 })
	var drafts *json.Encoder
	if *nsagDrafts != "" {
		require.True(t, filepath.IsAbs(*nsagDrafts))
		file, err := os.OpenFile(*nsagDrafts, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, file.Close()) })
		drafts = json.NewEncoder(file)
	}
	if visual || drafts != nil {
		runtime := c.Runtime
		c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
			if visual {
				observed.Do(func() { observe(replayImageInput(t, in, current, uploads, c.ImageOCR == nil)) })
			}
			result, err := runtime.Run(ctx, in)
			if drafts != nil {
				require.NoError(t, drafts.Encode(struct {
					Case   string             `json:"case_id"`
					Turn   string             `json:"turn_id"`
					Repair bool               `json:"repair"`
					Items  []codex.AnswerItem `json:"answer_items"`
					Failed bool               `json:"failed"`
				}{active.Case, active.Turn, in.Repair, result.AnswerItems, err != nil}))
			}
			return result, err
		})
	}
	s := open(t, c)
	deadlineRevision := "replay-deadline-v2"
	if c.Timeout == a.PublishedGuidanceTimeout {
		deadlineRevision = "replay-deadline-600s"
	}
	snapshot := c.Snapshot + "/" + deadlineRevision + "/" + a.GuidanceRevision
	if c.CorpID != "" {
		snapshot += "/pilot-nsag"
	}
	if len(c.ReplyLinks) > 0 {
		// Match the service's canonical manifest digest without exporting URLs.
		raw, err := json.Marshal(c.ReplyLinks)
		require.NoError(t, err)
		snapshot += fmt.Sprintf("/links/%x", sha256.Sum256(raw))
	}
	enc := json.NewEncoder(out)
	var sender string
	receipts := map[int]string{}
	for i, row := range turns {
		active = row
		// Opaque per-case senders isolate sessions. No case ID or evaluation
		// metadata enters the message. deliver() records a simulated receipt.
		if row.Index == 1 {
			sender = fmt.Sprintf("sender-%d", i)
			clear(uploads)
			clear(receipts)
		}
		now := time.Now()
		if c.Clock != nil {
			now = c.Clock()
		}
		m := message(fmt.Sprintf("q-%d", i), sender, row.User, now.UnixMilli()+1)
		if row.ReplyToTurn > 0 {
			m.Quoted, m.ReplyToBot, m.QuotedID = true, true, receipts[row.ReplyToTurn]
		}
		for j, digest := range row.Images {
			m.Images = append(m.Images, ingress.Image{Number: j + 1, Code: digest})
		}
		receipt := receive(t, s, m)
		require.Equal(t, "queued", receipt.Status)
		current, observed = receipt.TurnID, sync.Once{}
		uploads[current] = len(row.Images)
		worked, err := s.Process(t.Context())
		require.True(t, worked)
		var matters []nsagHandoff
		if c.CorpID != "" {
			matters = nsagHandoffs(t, c.DB, receipt.TurnID)
		}
		var d a.Delivery
		delivered, sendErr := s.Deliver(t.Context(), func(_ context.Context, msg a.Delivery) a.Confirmation {
			require.Equal(t, receipt.TurnID, msg.TurnID)
			require.Equal(t, m.ID, msg.MessageID)
			require.Equal(t, "room", msg.ChatID)
			if msg.ProductID != "" {
				require.Equal(t, "nsag", msg.ProductID)
				require.Equal(t, []string{"a"}, msg.AtUserIDs)
				require.True(t, slices.ContainsFunc(matters, func(m nsagHandoff) bool {
					return m.State == "registered" && strings.Contains(msg.Text, m.EventID)
				}))
			} else {
				require.Empty(t, msg.AtUserIDs)
			}
			d = msg
			return a.Confirmation{Status: "sent", MessageID: "out-" + msg.MessageID}
		})
		require.NoError(t, sendErr)
		if err == nil {
			require.True(t, delivered && d.TurnID != "")
		}
		if d.TurnID != "" {
			receipts[row.Index] = "out-" + d.MessageID
		}
		// One NSAG notification or one ordinary reply. An invalid final
		// decision can block the entire turn without any delivery.
		none(t, s)
		mu.Lock()
		events := trace
		trace = nil
		mu.Unlock()
		// A product-filtered progress query can omit existing events on
		// the same ticket. Only count the ones the operator actually sees.
		var states []string
		for _, m := range matters {
			if m.Current || strings.Contains(d.Text, "〔"+m.EventID+"〕") {
				states = append(states, m.State)
			}
		}
		if d.ProductID != "" {
			require.Equal(t, "delivery", events[len(events)-1].Stage)
			require.Equal(t, "sent", events[len(events)-1].Outcome)
			states = append(states, "notified")
		}
		if len(states) > 0 {
			pos := slices.IndexFunc(events, func(e replayEvent) bool { return e.Stage == "execute" })
			require.NotEqual(t, -1, pos)
			for _, state := range states {
				item := a.Diagnostic{Turn: events[pos].Turn, Stage: "simulated_handoff", Outcome: state}
				if state == "notified" || state == "existing_open" {
					item.Sources = nsagReceiptProof(t, c.DB, d, matters)
				}
				events = slices.Insert(events, pos, replayEvent{Diagnostic: item})
				pos++
			}
		}
		if len(c.ReplyLinks) > 0 && d.TurnID != "" {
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
			events = slices.Insert(events, last, replayEvent{Diagnostic: link})
		}
		require.NoError(t, enc.Encode(struct {
			replayRef
			Snapshot string        `json:"snapshot"`
			Reply    string        `json:"simulated_reply"`
			Composed bool          `json:"composed"`
			Failed   bool          `json:"execution_failed"`
			Trace    []replayEvent `json:"trace"`
		}{row.replayRef, snapshot, d.Text, d.Composed, err != nil, events}))
		if err != nil {
			t.Errorf("execution failed at turn %d (%T)", i+1, err)
		}
	}
}

func replayModel(ctx context.Context, db *gorm.DB, tenant uint64, channel, provider string) (codex.Config, error) {
	var name string
	switch provider {
	case "deepseek":
		name = "deepseek-flash"
	case "minimax":
		name = "MiniMax-M3.1-Flash"
	default:
		return codex.Config{}, a.ErrRuntime
	}
	var agent types.CustomAgent
	var model types.Model
	id := db.WithContext(ctx).Table("im_channels").Select("agent_id").
		Where("id=? AND tenant_id=? AND platform='dingtalk' AND scenario='after_sales' AND enabled=? AND deleted_at IS NULL", channel, tenant, true)
	err := db.WithContext(ctx).Select("config").Where("id IN (?) AND tenant_id=? AND is_builtin=?", id, tenant, false).Take(&agent).Error
	if err != nil || !agent.IsAgentMode() || agent.Config.ModelID == "" {
		return codex.Config{}, a.ErrAgent
	}
	err = db.WithContext(ctx).Where("id=? AND tenant_id=? AND is_builtin=? AND name=? AND type=? AND status=? AND source=?",
		agent.Config.ModelID, tenant, false, name, types.ModelTypeKnowledgeQA, types.ModelStatusActive, types.ModelSourceRemote).Take(&model).Error
	base := strings.TrimSuffix(model.Parameters.BaseURL, "/")
	if err != nil || model.Name != name || provider == "minimax" && base != "https://api.minimax.cn/v1" ||
		codex.ResponsesProviderID(base) != provider || types.IsRedactedOrEmpty(model.Parameters.APIKey) {
		return codex.Config{}, a.ErrRuntime
	}
	return codex.Config{Model: model.Name, Provider: provider, APIKey: model.Parameters.APIKey}, nil
}

// Resolve local runs without consulting the service's agent or credentials.
// Remote runs still need replayModel to validate the exact channel binding.
func replayDestination(deepseek, minimax, ollama, port, visualDigest string, direct bool) (string, codex.Config, error) {
	switch {
	case direct && visualDigest == "":
		return "", codex.Config{}, errors.New("direct images require a verified visual selection")
	case deepseek != "" && minimax == "" && ollama == "" && port == "":
		return deepseek, codex.Config{Provider: "deepseek"}, nil
	case minimax != "" && deepseek == "" && ollama == "" && port == "":
		return minimax, codex.Config{Provider: "minimax"}, nil
	case ollama == "" || deepseek != "" || minimax != "":
		return "", codex.Config{}, errors.New("invalid replay provider selection")
	}
	if port == "" {
		port = "11434"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return "", codex.Config{}, errors.New("invalid Ollama port")
	}
	name := "qwen3:4b-instruct"
	if direct {
		name = "qwen3-vl:2b"
	}
	return ollama, codex.Config{Model: name, OllamaURL: "http://127.0.0.1:" + port + "/v1"}, nil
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

func openNSAGReplayDB(t *testing.T, file string) *gorm.DB {
	t.Helper()
	require.True(t, filepath.IsAbs(file))
	sqlitevec.Auto()
	u := url.URL{Scheme: "file", Path: file, RawQuery: "mode=ro&_query_only=1&_busy_timeout=5000"}
	db, err := gorm.Open(sqlite.Open(u.String()), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return db
}

func TestLiveNSAGReplay(t *testing.T) {
	if *nsagLive == "" && *nsagMiniMax == "" && *nsagLocal == "" {
		t.Skip("select a live provider with replay.py or visual_cases.py")
	}
	root, model, err := replayDestination(*nsagLive, *nsagMiniMax, *nsagLocal, *nsagPort, *nsagVisual, *nsagDirect)
	require.NoError(t, err)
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

	c := liveNSAGConfig(t, root, model)
	c.ReplyLinks = links
	require.NoError(t, images.configure(&c, filepath.Join(root, "bin", "aftersales-ocr"), *nsagDirect))
	replayNSAG(t, c, turns, out)
}

func liveNSAGConfig(t *testing.T, root string, model codex.Config) a.Config {
	t.Helper()
	read := func(path string, target any) {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil || json.Unmarshal(data, target) != nil {
			t.Fatal("invalid local replay configuration")
		}
	}
	var settings struct{ Tenant uint64 }
	read("config/settings.json", &settings)
	require.Positive(t, settings.Tenant)

	// Read a single publication. Only setup(t)'s disposable DB sees any writes.
	db := openNSAGReplayDB(t, filepath.Join(root, "state/weknora.sqlite"))
	if model.Provider != "" {
		var channel struct {
			ID string `json:"channel_id"`
		}
		var keys struct {
			System string `json:"SYSTEM_AES_KEY"`
		}
		read("config/channel.json", &channel)
		read("private/keys.json", &keys)
		require.True(t, channel.ID != "" && keys.System != "")
		t.Setenv("SYSTEM_AES_KEY", keys.System)
		selected, err := replayModel(t.Context(), db, settings.Tenant, channel.ID, model.Provider)
		require.NoError(t, err)
		model = selected
	}
	bundle, err := publication.Load(t.Context(), db, settings.Tenant, "D")
	require.NoError(t, err)
	require.NotEmpty(t, bundle.Engine.GitPublication().Skills)
	current, err := filepath.EvalSymlinks(filepath.Join(root, "state/snapshots/current"))
	require.NoError(t, err)
	kb, err := clientkb.Open(filepath.Join(current, "knowledge.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { kb.Close() })
	idx, err := issueindex.Open(filepath.Join(current, "nsag-redmine.json"))
	require.NoError(t, err)
	model.NodePath, err = exec.LookPath("node")
	require.NoError(t, err)
	model.SDKPath, err = filepath.Abs("../../cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js")
	require.NoError(t, err)
	model.HomeDir = t.TempDir()
	c := nsagPilotConfig(t)
	c.Timeout, model.Timeout = a.PublishedGuidanceTimeout, a.PublishedGuidanceTimeout
	c.Runtime, err = codex.New(model)
	require.NoError(t, err)
	var vectors semantic.Cache
	c.Knowledge, c.Products = vectors.Load(t.Context(), db, settings.Tenant, bundle.ID, bundle.Engine), bundle.Products
	c.ClientKnowledge, c.ReadIssues = kb, idx.Read
	if home, err := os.UserHomeDir(); err == nil {
		kws := filepath.Join(home, ".local/bin/kws")
		if _, err := os.Stat(kws); err == nil {
			c.ReadIssues, err = idx.WithEvidenceKWS(kws)
			require.NoError(t, err)
			c.HistoricalIssues = true
		}
	}
	c.Snapshot = strings.Join([]string{model.Model, bundle.ID, kb.Revision(), idx.Revision(), codex.BridgeRevision()}, "/")
	require.NoError(t, bindReplaySources(&c, root, settings.Tenant))
	return c
}
