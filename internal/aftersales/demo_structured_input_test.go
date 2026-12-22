package aftersales_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// The demo forwards a flat question to a product worker. Check the analogous
// structured input at WeKnora's provider boundary without fabricating that
// protocol or crediting a scripted answer as model reasoning.
func TestDemoRouterStructuredInput(t *testing.T) {
	if os.Getenv("WEKNORA_DEMO_PROVIDER_REPLAY") != "1" {
		t.Skip("set WEKNORA_DEMO_PROVIDER_REPLAY=1 to exercise the installed Codex SDK")
	}
	root := os.Getenv("WEKNORA_DEMO_ROUTER_CASES")
	require.NotEmpty(t, root)
	node, err := exec.LookPath("node")
	require.NoError(t, err)
	sdk, err := filepath.Abs("../../cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js")
	require.NoError(t, err)
	require.FileExists(t, sdk)
	const model = "MiniMax-M3.1-Flash"
	const key = "synthetic-structured-input-token"
	requests := make(chan json.RawMessage, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.True(t, r.Method == http.MethodPost && r.URL.Path == "/v1/responses")
		assert.True(t, r.Header.Get("Authorization") == "Bearer "+key)
		var body struct {
			Model string
			Input json.RawMessage
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, model, body.Model)
		select {
		case requests <- body.Input:
		default:
			t.Error("unexpected repeated provider request")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `event: response.created
data: {"type":"response.created","response":{"id":"resp_test"}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_test","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q}]}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}

`, `{"answer_items":[{"kind":"clarify","field":"time","question":"请提供发生时间。"}],"escalations":[]}`)
	}))
	defer backend.Close()
	path := filepath.Join(t.TempDir(), "tmp-20261220-demo-structured-input-sdk.mjs")
	wrapper := fmt.Sprintf(`import {Codex as SDK} from %q
export class Codex extends SDK {
  constructor(opts) {
    if (opts.config.model_provider !== "MiniMax") throw new Error("unexpected provider")
    opts.config.model_providers.MiniMax.base_url = %q
    super(opts)
  }
}`, sdk, backend.URL+"/v1")
	require.NoError(t, os.WriteFile(path, []byte(wrapper), 0600))
	var seen []string
	for _, suite := range []string{"clarification", "product-groups"} {
		raw, err := os.ReadFile(filepath.Join(root, suite+".yaml"))
		require.NoError(t, err)
		var cases []demoCase
		require.NoError(t, yaml.Unmarshal(raw, &cases))
		for _, c := range cases {
			require.Positive(t, len(c.Turns))
			last := c.Turns[len(c.Turns)-1]
			if last.RoutingOnlyPrefix == "" && last.WireText == "" {
				continue
			}
			seen = append(seen, c.ID)
			t.Run(c.ID, func(t *testing.T) {
				cfg := demoFixture(t, "", nil)
				// A follow-up must postdate the confirmed preceding delivery.
				at := time.Now()
				cfg.Clock = func() time.Time { return at }
				cfg.Groups = map[string][]string{"room": c.Turns[0].Group}
				rt, err := codex.New(codex.Config{NodePath: node, SDKPath: path, HomeDir: t.TempDir(),
					Model: model, Provider: "minimax", APIKey: key, Timeout: 20 * time.Second})
				require.NoError(t, err)
				cfg.Runtime = rt
				s := open(t, cfg)
				for i, turn := range c.Turns {
					at = at.Add(time.Second)
					var d demoTrace
					d.replay(t, cfg, s, i, turn.demoStimulus)
					require.False(t, d.ExecutionFailed)
					require.Zero(t, d.Registered+d.Mentions)
					if i+1 < len(c.Turns) {
						require.Zero(t, len(requests), "host clarification and directory need no provider")
						continue
					}
					require.True(t, strings.Contains(d.body, "请提供发生时间"))
					require.Equal(t, 1, len(requests))
					input := <-requests
					for _, token := range []string{key, c.ID, "routingOnlyPrefix", "priorFault", "replyPattern", "userSuffix", "wireText", "judge_context", "https://dev.koal.com/issues/"} {
						require.False(t, strings.Contains(string(input), token), "unexpected metadata in provider input")
					}
					checkStructuredPrompt(t, input, c, d.inputTurnID)
				}
			})
		}
	}
	require.ElementsMatch(t, []string{"redmine-link-then-product-details", "unclear-answer", "group-host-context-first"}, seen)
}

func checkStructuredPrompt(t *testing.T, input json.RawMessage, c demoCase, ref string) {
	t.Helper()
	var messages []struct {
		Role    string
		Content []struct{ Type, Text string }
	}
	require.NoError(t, json.Unmarshal(input, &messages))
	var p struct {
		Message  string
		Ref      string               `json:"message_ref"`
		Defaults []string             `json:"group_default_products"`
		Site     catalog.Observations `json:"observations"`
		Previous *struct {
			Original string
			Answers  []string
			Question *codex.AnswerItem `json:"pending_question"`
		} `json:"previous_case"`
	}
	n := 0
	for _, m := range messages {
		for _, item := range m.Content {
			if m.Role != "user" || item.Type != "input_text" || !json.Valid([]byte(item.Text)) {
				continue
			}
			require.NoError(t, json.Unmarshal([]byte(item.Text), &p))
			for _, key := range []string{`"expected"`, `"routes"`, `"checks"`, `"case_id"`, `"input_fingerprint"`} {
				require.False(t, strings.Contains(item.Text, key), "grading fields must stay outside the prompt")
			}
			n++
		}
	}
	require.Equal(t, 1, n)
	last := c.Turns[len(c.Turns)-1]
	require.True(t, p.Ref == ref && p.Message == last.Text+last.Suffix, "current message differs from the input")
	require.True(t, slices.Equal(p.Defaults, c.Turns[0].Group))
	if last.WireText != "" {
		require.True(t, strings.TrimSpace(catalog.WithoutConfigExamples(p.Message)) == last.WireText)
		require.True(t, p.Previous == nil && len(p.Site) == 0 && slices.Equal(p.Defaults, last.Routes))
		return
	}
	require.Equal(t, 1, len(p.Site))
	require.True(t, p.Site[0].ProductID == "nsag" && p.Site[0].Source == ref && p.Site[0].Version == "")
	require.NotNil(t, p.Previous)
	require.Zero(t, len(p.Previous.Answers), "product list is not a new observation")
	require.True(t, p.Previous.Question != nil && p.Previous.Question.Field == "product")
	first := c.Turns[0].Text
	if id, ok := strings.CutPrefix(first, "https://dev.koal.com/issues/"); ok {
		first = "工单 #" + id
	}
	require.True(t, p.Previous.Original == first, "original lost or replaced by intervening list")
}
