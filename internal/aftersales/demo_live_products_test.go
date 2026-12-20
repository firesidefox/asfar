package aftersales_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Exercise the model's own tool calls against the same synthetic manuals as
// TestIndependentProductOriginals and TestIndependentProductGitDelivery.
// The temporary database and simulated sender are independent of the demo
// Worker protocol, router report, live publications and group credentials.
func TestLiveDemoProducts(t *testing.T) {
	port := os.Getenv("WEKNORA_DEMO_PRODUCTS_PORT")
	if port == "" {
		t.Skip("set WEKNORA_DEMO_PRODUCTS_PORT to a local Ollama port")
	}
	_, model, err := replayDestination("", "", "fixture", port, "", false)
	require.NoError(t, err)
	require.Equal(t, "http://127.0.0.1:"+port+"/v1", model.OllamaURL)
	model.NodePath, err = exec.LookPath("node")
	require.NoError(t, err)
	model.SDKPath, err = filepath.Abs("../../cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js")
	require.NoError(t, err)
	root := os.Getenv("WEKNORA_DEMO_ROUTER_CASES")
	if root == "" {
		root = "../../../my-after-sales-ai-agent-demo/router-agent/evals/cases"
	}
	for _, tc := range []struct{ file, id string }{
		{"edge-cases.yaml", "two-products"},
		{"escalation.yaml", "one-of-two-workers-unavailable"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(root, tc.file))
			require.NoError(t, err)
			var cases []demoCase
			require.NoError(t, yaml.Unmarshal(raw, &cases))
			i := slices.IndexFunc(cases, func(c demoCase) bool { return c.ID == tc.id })
			require.GreaterOrEqual(t, i, 0)
			require.Len(t, cases[i].Turns, 1)
			turn := cases[i].Turns[0]
			require.ElementsMatch(t, []string{"nsag", "aisg"}, turn.Routes)
			require.Len(t, turn.Split, 2)
			require.Empty(t, turn.Group)
			require.Empty(t, turn.Image+turn.Suffix+turn.Mode)
			outage := tc.id == "one-of-two-workers-unavailable"
			if outage {
				require.Equal(t, map[string]string{"aisg": "unavailable-error"}, turn.WorkerErrors)
				require.NotEmpty(t, turn.ReplyPattern)
			} else {
				require.Empty(t, turn.WorkerErrors)
			}
			cfg := demoFixture(t, "", turn.WorkerErrors)
			cfg.Clock = time.Now
			cfg.Groups = map[string][]string{"room": turn.Group}
			cfg.Knowledge = liveDemoKnowledge(t, outage)
			local := model
			local.HomeDir = t.TempDir()
			cfg.Runtime, err = codex.New(local)
			require.NoError(t, err)
			checkLiveDemoProducts(t, cfg, turn)
		})
	}
}

func liveDemoKnowledge(t *testing.T, outage bool) *retrieval.Engine {
	all := retrieval.Scope{All: true}
	document := func(id, title, text string) retrieval.Product {
		return retrieval.Product{ID: id, Name: strings.ToUpper(id), Enabled: true,
			Bindings: []retrieval.Binding{{KBID: "fixture-" + id, Scope: all, Items: []retrieval.Item{{
				ID: id + "-1", DocumentID: id + "-check", Title: title, Content: text, Original: text,
				GitPath: id + ".md", GitPart: 1, Approved: true, Scope: all, Revision: "1",
			}}}}}
	}
	if outage {
		// Only AISG depends entirely on the failing query embedding. NSAG
		// can still match by keyword and return the approved original.
		engine, err := retrieval.NewWithModels(t.Context(), []retrieval.Product{
			document("nsag", "访问核对", "请核对管理页面的访问时间和浏览器响应状态，确认实际请求是否到达网关。"),
			{ID: "aisg", Name: "AISG", Enabled: true, Bindings: []retrieval.Binding{{
				KBID: "fixture-aisg", Scope: all, Items: []retrieval.Item{{
					ID: "marker-aisg", Kind: "faq", Title: "隔离测试标记", Content: "隔离测试标记 aisg",
					Negatives: []string{}, Revision: "1", Approved: true, Scope: all,
				}},
			}}},
		}, demoQueryTimeout{}, demoQueryTimeout{})
		require.NoError(t, err)
		return engine
	}
	engine, err := retrieval.New([]retrieval.Product{
		document("nsag", "登录核对", "NSAG 请记录登录超时发生时间和浏览器的完整提示。"),
		document("aisg", "转发核对", "AISG 请核对转发请求的响应状态与上游访问日志。"),
	})
	require.NoError(t, err)
	return engine
}

func checkLiveDemoProducts(t *testing.T, cfg a.Config, turn demoTurn) {
	t.Helper()
	var mu sync.Mutex
	var trace []a.Diagnostic
	cfg.Observe = func(d a.Diagnostic) {
		mu.Lock()
		defer mu.Unlock()
		trace = append(trace, d)
	}
	s := open(t, cfg)
	// Use just the original utterance, without demo expectations or metadata.
	m := message("input", "tester", turn.Text, time.Now().UnixMilli())
	receipt := receive(t, s, m)
	require.Equal(t, "queued", receipt.Status)
	ok, runErr := s.Process(t.Context())
	require.True(t, ok)
	msg := deliver(t, s, "sent")
	none(t, s)
	mu.Lock()
	events := slices.Clone(trace)
	mu.Unlock()

	var searched, opened, accepted, steps []string
	searchFailure := false
	for _, d := range events {
		switch d.Stage {
		case "retrieval", "read_document":
			if d.Origin != "mcp" {
				continue
			}
			if d.Stage == "retrieval" {
				searchFailure = searchFailure || d.Outcome == "error" || d.Outcome == "unavailable"
				searched = append(searched, d.Sources...)
			} else if d.Outcome == "ok" {
				opened = append(opened, d.Sources...)
			}
		case "guidance", "repair":
			if d.Outcome == "accepted" {
				accepted = d.Sources
			}
		case "runtime", "execute", "verification", "model_result":
		default:
			continue
		}
		steps = append(steps, d.Stage+"/"+d.Outcome)
	}
	t.Logf("local model, synthetic evidence, steps=%v", steps)

	// Recreate each expected digest *after* the turn, outside the service.
	// Neither this read nor any host preload can count as a model tool call.
	site := catalog.Observe(cfg.Products, m.Text, receipt.TurnID, m.CreatedAt)
	var want []string
	text := msg.Text
	for _, id := range turn.Routes {
		if turn.WorkerErrors[id] != "" {
			continue
		}
		o, err := site.Resolve(catalog.Selection{ProductID: id})
		require.NoError(t, err)
		require.NotEmpty(t, o.ObjectRef)
		q := retrieval.Query{ProductID: id, ObjectRef: o.ObjectRef, VersionRole: o.Role, Version: o.Version, Purpose: "answer"}
		page, err := cfg.Knowledge.ReadGitDocument(t.Context(), q, id+"-check", 1)
		require.NoError(t, err)
		require.Len(t, page.Passages, 1)
		e := page.Passages[0]
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(e.DocumentID+"\x00"+e.ID)))[:16]
		want = append(want, digest)
		hit, read, used := slices.Contains(searched, digest), slices.Contains(opened, digest), slices.Contains(accepted, digest)
		t.Logf("evidence product=%s mcp_hit=%t mcp_read=%t accepted=%t", id, hit, read, used)
		if !hit || !read || !used {
			t.Errorf("%s lacks independent MCP retrieval, original or accepted citation", id)
		}
		part, rest, cited := strings.Cut(text, "〔"+id+" · "+page.Title+"〕")
		other := map[string]string{"nsag": "AISG", "aisg": "NSAG"}[id]
		match := cited && strings.TrimSpace(part) != "" && !strings.Contains(strings.ToUpper(part), other)
		t.Logf("delivery product=%s separate_cited_section=%t", id, match)
		if !match {
			t.Errorf("missing or mixed %s reply", id)
		}
		text = rest
	}
	outage := len(turn.WorkerErrors) != 0
	notices := strings.Count(msg.Text, "AISG 资料暂不可用")
	handoffs := len(nsagHandoffs(t, cfg.DB, receipt.TurnID))
	t.Logf("delivery simulated=true composed=%t execution_failed=%t mcp_error=%t aisg_notices=%d handoffs=%d mentions=%d",
		msg.Composed, runErr != nil, searchFailure, notices, handoffs, len(msg.AtUserIDs))
	require.True(t, demoSameRequest(m, receipt.TurnID, msg))
	require.Zero(t, handoffs+len(msg.AtUserIDs)+len(msg.Images))
	require.True(t, runErr == nil && msg.Composed)
	for _, placeholder := range []string{"有依据的核对方法和判断条件", "现场现象**", "…**", "本轮原文编号"} {
		require.NotContains(t, msg.Text, placeholder)
	}
	require.Equal(t, want, accepted)
	require.Equal(t, len(want), strings.Count(msg.Text, "〔"))
	require.Equal(t, outage, searchFailure)
	if outage {
		require.Equal(t, 1, notices)
		require.True(t, regexp.MustCompile("(?is)"+turn.ReplyPattern).MatchString(text))
	} else {
		require.Zero(t, notices)
		require.True(t, strings.TrimSpace(text) == "", "unexpected trailing text after both sources")
	}
}
