package codex_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Check the final prompt after the real SDK and the local Responses adapter.
// User text and excerpts may contain field names but cannot select the policy.
func TestOllamaSDKDiagnosticInstructions(t *testing.T) {
	cfg := fixture(t)
	sdk, err := filepath.Abs("../../../cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js")
	require.NoError(t, err)
	if _, err := os.Stat(sdk); os.IsNotExist(err) {
		t.Skip("install the pinned SDK in cmd/aftersales first")
	}
	cfg.SDKPath, cfg.Model, cfg.APIKey, cfg.Timeout = sdk, "qwen3:4b-instruct", "", 20*time.Second
	for _, name := range []string{"paired", "repair", "message_only", "invalid_handle", "different_document", "single", "handoff", "duplicate"} {
		t.Run(name, func(t *testing.T) {
			repair := name == "repair"
			focused := name == "paired" || repair
			first, second := "ev_123456789012345", "ev_023456789012346"
			if repair {
				first, second = "ev_1", "ev_2"
			}
			pages := []map[string]string{
				{"document_id": "doc", "passage": "manual-only-sentinel", "evidence_id": first},
				{"document_id": "doc", "passage": "limit-only-sentinel", "evidence_id": second},
			}
			in := map[string]any{"diagnostic_focus": "focus-only-sentinel", "message": "diagnostic_focus in message-only-sentinel", "manual": pages}
			switch name {
			case "message_only":
				delete(in, "diagnostic_focus")
			case "invalid_handle":
				pages[1]["evidence_id"] = "ev_123456789012345\nhandle-only-sentinel"
			case "duplicate":
				pages[1]["evidence_id"] = first
			case "different_document":
				pages[1]["document_id"] = "other"
			case "single":
				in["manual"] = pages[:1]
			case "handoff":
				in["handoff_hint"] = "handoff-only-sentinel"
			case "repair":
				delete(pages[0], "document_id")
				delete(pages[1], "document_id")
				in["repair_hint"] = "repair-only-sentinel"
			}
			prompt, err := json.Marshal(in)
			require.NoError(t, err)
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Input []struct {
						Role    string
						Content []struct{ Text string }
					}
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
				var policy, user string
				for _, item := range req.Input {
					for _, part := range item.Content {
						switch item.Role {
						case "system":
							policy += part.Text
						case "user":
							user += part.Text
						}
					}
				}
				assert.NotContains(t, policy, "only-sentinel")
				assert.Contains(t, user, "message-only-sentinel")
				assert.Contains(t, user, "manual-only-sentinel")
				t.Logf("system chars=%d", len([]rune(policy)))
				assert.Equal(t, focused, strings.Contains(policy, "diagnostic_focus"))
				if focused {
					assert.False(t, strings.Contains(policy, "management_direction"))
					assert.True(t, strings.Contains(policy, "只读"))
					assert.True(t, strings.Contains(policy, "evidence_ids"))
					if !repair {
						assert.True(t, strings.Contains(policy, "read_product_reference") && strings.Contains(policy, "get_product"))
					}
				} else {
					assert.True(t, strings.Contains(policy, "management_direction"))
				}
				answer := fmt.Sprintf(`{"answer_items":[{"kind":"guidance","evidence_ids":[%q],"text":"**核对原始记录。**"}],"escalations":[]}`, first)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, `event: response.created
data: {"type":"response.created","response":{"id":"resp_a"}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_a","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q}]}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_a","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":6,"total_tokens":9}}}

`, answer)
			}))
			defer backend.Close()
			cfg.OllamaURL = backend.URL + "/v1"
			rt, err := codex.New(cfg)
			require.NoError(t, err)
			_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Repair: repair, Prompt: string(prompt)})
			require.NoError(t, err)
		})
	}
}
