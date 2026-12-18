package aftersales_test

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/clientkb"
	"github.com/Tencent/WeKnora/internal/aftersales/issueindex"
	"github.com/Tencent/WeKnora/internal/aftersales/publication"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Only replay.py opts into a live run. No ambient credential or environment
// variable can turn an ordinary go test into a model request.
var (
	nsagLive  = flag.String("nsag-live-deepseek", "", "explicitly replay via the selected channel's DeepSeek Flash model")
	nsagInput = flag.String("nsag-input", "", "selected supplemental turns, without evaluation fields")
	nsagOut   = flag.String("nsag-out", "", "new private JSONL answer file")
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
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var turns []nsagTurn
	seen := map[string]bool{}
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
		if (!field && !synthetic) || row.Turn == "" || row.Fingerprint == "" || strings.TrimSpace(row.User) == "" || len(row.Images) != 0 {
			return nil, errors.New("invalid supplemental text turn")
		}
		if row.Case != prev.Case {
			if seen[row.Case] || row.Index != 1 {
				return nil, errors.New("invalid case order")
			}
			seen[row.Case] = true
		} else if row.Index != prev.Index+1 {
			return nil, errors.New("invalid turn order")
		}
		turns = append(turns, row)
		prev = row
	}
	if len(turns) == 0 {
		return nil, errors.New("empty replay")
	}
	return turns, nil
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
	enc := json.NewEncoder(out)
	var sender string
	for i, row := range turns {
		// Opaque per-case senders isolate sessions. No case ID or evaluation
		// metadata enters the message. deliver() records a simulated receipt.
		if row.Index == 1 {
			sender = fmt.Sprintf("sender-%d", i)
		}
		m := message(fmt.Sprintf("q-%d", i), sender, row.User, time.Now().UnixMilli()+1)
		require.Equal(t, "queued", receive(t, s, m).Status)
		worked, err := s.Process(t.Context())
		require.True(t, worked)
		d := deliver(t, s, "sent")
		require.Equal(t, m.ID, d.MessageID)
		mu.Lock()
		events := trace
		trace = nil
		mu.Unlock()
		require.NoError(t, enc.Encode(struct {
			replayRef
			Snapshot string         `json:"snapshot"`
			Reply    string         `json:"simulated_reply"`
			Composed bool           `json:"composed"`
			Failed   bool           `json:"execution_failed"`
			Trace    []a.Diagnostic `json:"trace"`
		}{row.replayRef, c.Snapshot, d.Text, d.Composed, err != nil, events}))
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

func TestLiveNSAGReplay(t *testing.T) {
	if *nsagLive == "" {
		t.Skip("select supplemental cases with replay.py --live-deepseek")
	}
	root := *nsagLive
	require.True(t, filepath.IsAbs(root) && filepath.IsAbs(*nsagInput) && filepath.IsAbs(*nsagOut))
	f, err := os.Open(*nsagInput)
	require.NoError(t, err)
	defer f.Close()
	turns, err := readNSAGTurns(f)
	require.NoError(t, err)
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
	c.Knowledge, c.Products = bundle.Engine, bundle.Products
	c.ClientKnowledge, c.ReadIssues = kb, idx.Read
	c.Snapshot = strings.Join([]string{model.Model, bundle.ID, kb.Revision(), idx.Revision()}, "/")
	replayNSAG(t, c, turns, out)
}
