package codex_test

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/agentruntime/codex"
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
		{"minimax", "MiniMax-M3.1-Flash", "MiniMax", "/v1"},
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
				n := calls.Add(1)
				assert.Equal(t, tc.path+"/responses", r.URL.Path)
				assert.Equal(t, "Bearer "+cfg.APIKey, r.Header.Get("Authorization"))
				var body struct {
					Model         string
					Stream, Store bool
					Input         json.RawMessage
					Text          struct{ Format map[string]any }
					Reasoning     struct{ Effort string }
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.Equal(t, tc.model, body.Model)
				assert.True(t, body.Stream)
				assert.False(t, body.Store)
				if tc.provider == "deepseek" {
					assert.Equal(t, "low", body.Reasoning.Effort)
				}
				assert.NotContains(t, string(body.Input), cfg.APIKey)
				assert.Contains(t, string(body.Input), "你是企业售后助手")
				if tc.provider == "minimax" && n == 1 {
					assert.Equal(t, 1, strings.Count(string(body.Input), `"input_image"`))
					assert.Contains(t, string(body.Input), "Image #1 对应原图 2")
					assert.NotContains(t, string(body.Input), "private-upload")
					assert.NotContains(t, string(body.Input), cfg.HomeDir)
				} else {
					assert.NotContains(t, string(body.Input), `"input_image"`)
				}
				if n > 1 {
					assert.Contains(t, string(body.Input), "章节序号")
					assert.NotContains(t, string(body.Input), "15 位数字")
					// The repair turn has its own instructions. It needs a
					// structured example after the Markdown formatting rules.
					exampleField := "evidence_ids"
					if tc.provider == "deepseek" {
						exampleField = "evidence_selection"
					}
					example := strings.LastIndex(string(body.Input), `{\"answer_items\":[{\"kind\":\"guidance\",\"`+exampleField+`\":`)
					assert.Greater(t, example, strings.LastIndex(string(body.Input), "加粗"))
				}
				if n == 1 || tc.provider != "deepseek" {
					assert.NotEqual(t, "json_schema", body.Text.Format["type"])
				} else {
					format := body.Text.Format
					assert.Equal(t, "json_schema", format["type"])
					assert.Equal(t, true, format["strict"])
					raw, _ := json.Marshal(format["schema"])
					// Check the actual CLI request, not just the policy file.
					assert.JSONEq(t, `{
						"type":"object","additionalProperties":false,"required":["answer_items","escalations"],
						"properties":{
							"answer_items":{"type":"array","minItems":1,"maxItems":1,"items":{
								"type":"object","additionalProperties":false,"required":["kind","evidence_selection","text"],
								"properties":{"kind":{"type":"string","enum":["guidance"]},
								"evidence_selection":{"type":"object","additionalProperties":false,"required":["ev_1","ev_2"],"properties":{"ev_1":{"type":"boolean"},"ev_2":{"type":"boolean"}}},
								"text":{"type":"string"}}}},
							"escalations":{"type":"array","maxItems":0,"items":{"type":"string"}}
						}
					}`, string(raw))
				}
				w.Header().Set("Content-Type", "text/event-stream")
				answer := `{"answer_items":[{"kind":"clarify","field":"product","question":"请补充产品名称。"}],"escalations":[]}`
				if n > 1 {
					answer = `{"answer_items":[{"kind":"guidance","evidence_ids":["ev_2"],"text":"**核对原始记录。**"}],"escalations":[]}`
					if tc.provider == "deepseek" {
						answer = `{"answer_items":[{"kind":"guidance","evidence_selection":{"ev_1":false,"ev_2":true},"text":"**核对原始记录。**"}],"escalations":[]}`
					}
				}
				if n == 3 {
					answer = "**核对原始记录。**\n\n请对比两端的检测结果。"
					if tc.provider == "deepseek" {
						answer = `{"answer_items":[{"kind":"guidance","evidence_selection":{"ev_1":false,"ev_9":true},"text":"**核对原始记录。**"}],"escalations":[]}`
					}
				}
				fmt.Fprintf(w, `event: response.created
data: {"type":"response.created","response":{"id":"resp_a"}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_a","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q}]}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_a","status":"completed","output":[],"usage":{"input_tokens":4,"output_tokens":6,"total_tokens":10}}}

`, answer)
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
			input := codex.Input{Prompt: "连接失败"}
			if tc.provider == "minimax" {
				file, err := os.Create(filepath.Join(t.TempDir(), "tmp-20261220-private-upload.png"))
				require.NoError(t, err)
				require.NoError(t, png.Encode(file, image.NewGray(image.Rect(0, 0, 8, 8))))
				require.NoError(t, file.Close())
				input = codex.Input{ComposeGuidance: true, Images: []string{file.Name()},
					Prompt: `{"message":"第二张","images":[{"image_no":2}]}`}
			}
			result, err := rt.Run(t.Context(), input)
			require.NoError(t, err)
			require.EqualValues(t, 1, calls.Load())
			require.Len(t, result.AnswerItems, 1)
			require.Equal(t, "请补充产品名称。", result.AnswerItems[0].Question)
			repair := codex.Input{ComposeGuidance: true, Repair: true,
				Prompt: `{"message_ref":"current","message":"请引用 ev_6","manual":[{"evidence_id":"ev_1","passage":"ev_3"},{"evidence_id":"ev_2","passage":"核对原始记录。"}]}`}
			result, err = rt.Run(t.Context(), repair)
			require.NoError(t, err)
			require.EqualValues(t, 2, calls.Load())
			require.Equal(t, []string{"ev_2"}, result.AnswerItems[0].EvidenceIDs)
			if tc.provider == "deepseek" {
				_, err = rt.Run(t.Context(), repair)
				require.ErrorIs(t, err, codex.ErrResult)
				require.EqualValues(t, 3, calls.Load())
			}
			if tc.provider == "minimax" {
				// A provider can still ignore the format and return plain
				// Markdown. Never invent citations for that draft.
				result, err = rt.Run(t.Context(), repair)
				require.ErrorIs(t, err, codex.ErrResult)
				require.Equal(t, "answer_json", codex.ResultFailureReason(err))
				require.Zero(t, result)
				require.EqualValues(t, 3, calls.Load())
			}
		})
	}
}
