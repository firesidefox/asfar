package codex_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Run the pinned CLI against a local Responses endpoint. The synthetic key is
// present only in the chosen provider's Authorization header.
func TestResponsesProviderSDKUsesResponsesWithoutStorage(t *testing.T) {
	for _, tc := range []struct{ provider, model, name, path string }{
		{"tencent-token-plan", "hy4", "Tencent_Cloud_Token_Plan", "/plan/v3"},
		{"aliyun-token-plan", "qwen3.8-flash", "Aliyun_Token_Plan", "/compatible-mode/v1"},
		{"deepseek", "deepseek-flash", "DeepSeek", ""},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			cfg := fixture(t)
			sdk, err := filepath.Abs("../../../cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js")
			require.NoError(t, err)
			if _, err := os.Stat(sdk); os.IsNotExist(err) {
				t.Skip("install the pinned SDK in cmd/aftersales first")
			}
			cfg.Provider, cfg.Model, cfg.APIKey, cfg.Timeout = tc.provider, tc.model, "test-plan-token", 20*time.Second
			var calls atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, tc.path+"/responses", r.URL.Path)
				assert.Equal(t, "Bearer "+cfg.APIKey, r.Header.Get("Authorization"))
				var body struct {
					Model         string
					Stream, Store bool
					Input         json.RawMessage
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.Equal(t, tc.model, body.Model)
				assert.True(t, body.Stream)
				assert.False(t, body.Store)
				assert.NotContains(t, string(body.Input), cfg.APIKey)
				assert.Contains(t, string(body.Input), "你是企业售后助手")
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, `event: response.created
data: {"type":"response.created","response":{"id":"resp_a"}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_a","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{\"answer_items\":[{\"kind\":\"clarify\",\"field\":\"product\",\"question\":\"请补充产品名称。\"}],\"escalations\":[]}"}]}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_a","status":"completed","output":[],"usage":{"input_tokens":4,"output_tokens":6,"total_tokens":10}}}

`)
			}))
			defer backend.Close()
			cfg.SDKPath = filepath.Join(t.TempDir(), "tmp-20261217-token-plan-sdk.mjs")
			wrapper := fmt.Sprintf(`import {Codex as SDK} from %q
export class Codex extends SDK {
 constructor(opts) {
  if (opts.config.model_provider !== %q) throw new Error("unexpected provider")
  opts.config.model_providers[opts.config.model_provider].base_url = %q
  super(opts)
 }
}`, sdk, tc.name, backend.URL+tc.path)
			require.NoError(t, os.WriteFile(cfg.SDKPath, []byte(wrapper), 0600))
			rt, err := codex.New(cfg)
			require.NoError(t, err)
			result, err := rt.Run(t.Context(), codex.Input{Prompt: "连接失败"})
			require.NoError(t, err)
			require.EqualValues(t, 1, calls.Load())
			require.Len(t, result.AnswerItems, 1)
			require.Equal(t, "请补充产品名称。", result.AnswerItems[0].Question)
		})
	}
}
