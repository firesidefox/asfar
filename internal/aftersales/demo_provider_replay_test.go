package aftersales_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Opt in with WEKNORA_DEMO_PROVIDER_REPLAY=1 and WEKNORA_DEMO_ROUTER_CASES
// pointing to the demo's router-agent/evals/cases. Requires Node and the pinned
// SDK installed under cmd/aftersales. Only the provider URL is replaced.
// The demo faults a product worker. Here the equivalent failure occurs at the
// shared model provider, before any product tool can run.
func TestDemoRouterProviderReplay(t *testing.T) {
	if os.Getenv("WEKNORA_DEMO_PROVIDER_REPLAY") != "1" {
		t.Skip("set WEKNORA_DEMO_PROVIDER_REPLAY=1 to exercise the installed Codex SDK")
	}
	root := os.Getenv("WEKNORA_DEMO_ROUTER_CASES")
	require.NotEmpty(t, root, "set WEKNORA_DEMO_ROUTER_CASES")
	raw, err := os.ReadFile(filepath.Join(root, "escalation.yaml"))
	require.NoError(t, err)
	var cases []demoCase
	require.NoError(t, yaml.Unmarshal(raw, &cases))
	node, err := exec.LookPath("node")
	require.NoError(t, err)
	sdk, err := filepath.Abs("../../cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js")
	require.NoError(t, err)
	require.FileExists(t, sdk)

	// HTTP status and error codes follow router-agent/evals/cases.mjs.
	faults := map[string]struct {
		status         int
		code           string
		cause          error
		outcome, reply string
	}{
		"http-error":        {429, "QUEUE_FULL", codex.ErrProviderRateLimit, "provider_rate_limit", "provider"},
		"auth-error":        {401, "UNAUTHORIZED", codex.ErrProviderAuth, "provider_auth", "provider"},
		"forbidden-error":   {403, "FORBIDDEN", codex.ErrProviderAuth, "provider_auth", "provider"},
		"unavailable-error": {503, "EXPERT_UNAVAILABLE", codex.ErrProviderHTTP503, "provider_unavailable", "provider"},
		"timeout":           {0, "", context.DeadlineExceeded, "timeout", "retry"},
	}
	seen := map[string]bool{}
	sharedOutage := false
	for _, c := range cases {
		require.NotEmpty(t, c.Turns)
		turn := c.Turns[0]
		name := c.ID
		shared := c.ID == "one-of-two-workers-unavailable"
		fault, ok := faults[turn.Mode]
		if shared {
			// Reuse only the question. In the demo just AISG fails. A shared
			// provider outage happens before either product can be answered.
			require.False(t, sharedOutage)
			sharedOutage = true
			require.Empty(t, turn.Mode)
			require.ElementsMatch(t, []string{"aisg", "nsag"}, turn.Routes)
			require.Equal(t, map[string]string{"aisg": "unavailable-error"}, turn.WorkerErrors)
			fault = faults["unavailable-error"]
			name = "two-products-shared-503"
		} else {
			if !ok {
				continue
			}
			require.False(t, seen[turn.Mode], "duplicate mode %s", turn.Mode)
			seen[turn.Mode] = true
		}
		require.Len(t, c.Turns, 1)
		require.NotEmpty(t, turn.Text)
		require.NotEmpty(t, turn.ReplyPattern)
		t.Run(name, func(t *testing.T) {
			const token = "synthetic-replay-token"
			const detail = "private-replay-error-detail"
			const model = "MiniMax-M3.1-Flash"
			var calls atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/v1/responses", r.URL.Path)
				assert.Equal(t, "Bearer "+token, r.Header.Get("Authorization"))
				var body struct {
					Model string
					Input json.RawMessage
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.Equal(t, model, body.Model)
				assert.Contains(t, string(body.Input), turn.Text)
				if fault.status == 0 {
					<-r.Context().Done()
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(fault.status)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": fault.code, "message": detail}})
			}))
			defer backend.Close()
			defer backend.CloseClientConnections()
			path := filepath.Join(t.TempDir(), "tmp-20261220-demo-provider-sdk.mjs")
			wrapper := fmt.Sprintf(`import {Codex as SDK} from %q
export class Codex extends SDK {
  constructor(opts) {
    if (opts.config.model_provider !== "MiniMax") throw new Error("unexpected provider")
    opts.config.model_providers.MiniMax.base_url = %q
    super(opts)
  }
}`, sdk, backend.URL+"/v1")
			require.NoError(t, os.WriteFile(path, []byte(wrapper), 0600))
			timeout := 15 * time.Second
			if fault.status == 0 {
				timeout = 5 * time.Second
			}
			rt, err := codex.New(codex.Config{
				NodePath: node, SDKPath: path, HomeDir: t.TempDir(),
				Model: model, Provider: "minimax", APIKey: token, Timeout: timeout,
			})
			require.NoError(t, err)

			var d demoTrace
			cfg := demoFixture(t, turn.Mode, nil)
			cfg.Clock = time.Now
			cfg.Groups = map[string][]string{"room": turn.Group}
			cfg.Observe = func(event a.Diagnostic) {
				switch event.Stage {
				case "execute":
					d.Outcome = event.Outcome
				case "failure_reply":
					d.FailureReply = event.Outcome
				}
			}
			runs := 0
			cfg.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
				runs++
				if shared {
					var prompt struct {
						Questions []struct {
							ID   string `json:"product_id"`
							Text string `json:"question"`
						} `json:"product_questions"`
					}
					require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
					require.Len(t, prompt.Questions, 2)
					for i, id := range turn.Routes {
						require.Equal(t, id, prompt.Questions[i].ID)
						require.Equal(t, turn.Split[id], prompt.Questions[i].Text)
					}
				}
				out, err := rt.Run(ctx, in)
				assert.ErrorIs(t, err, fault.cause)
				return out, err
			})
			d.replay(t, cfg, open(t, cfg), 0, turn.demoStimulus)
			require.Equal(t, 1, runs)
			require.EqualValues(t, 1, calls.Load())
			require.True(t, d.ExecutionFailed)
			require.Equal(t, fault.outcome, d.Outcome)
			require.Equal(t, fault.reply, d.FailureReply)
			require.Zero(t, d.Registered)
			require.Zero(t, d.Mentions)
			if shared {
				require.Contains(t, d.body, "模型服务暂时不可用")
				require.Contains(t, d.body, "未完成排查")
				require.NotRegexp(t, `(?i)AISG|NSAG|〔|已答复|已完成|成功|转研|研发|受理|通知`, d.body)
			} else {
				require.Regexp(t, turn.ReplyPattern, d.body)
			}
			// The demo patterns also allow a bare status code. Group members
			// need an actionable next step without the raw HTTP error.
			if fault.cause == codex.ErrProviderAuth {
				require.Contains(t, d.body, "管理员")
			} else {
				require.Contains(t, d.body, "稍后重试")
			}
			require.NotRegexp(t, "401|403|429|503|unexpected status|exceeded retry limit", d.body)
			if fault.status == 0 {
				require.Regexp(t, "未确认|尚未确定|结果未知|无法确认|不确定|未收到", d.body)
			} else {
				require.NotContains(t, d.body, fault.code)
			}
			for _, private := range []string{token, detail, backend.URL, fault.cause.Error(), "已转研", "已受理"} {
				require.NotContains(t, d.body, private)
			}
		})
	}
	require.Len(t, seen, len(faults), "all five demo provider errors must be exercised")
	require.True(t, sharedOutage, "missing dual-product shared provider outage")
}
