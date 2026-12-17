package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// A real SDK turn must be able to register a matter under the ordinary
// restricted MCP policy. Only the Responses provider and DingTalk are faked.
func TestPinnedSDKRegistersAndConfirmsEscalation(t *testing.T) {
	sdk, err := filepath.Abs("../aftersales/node_modules/@openai/codex-sdk/dist/index.js")
	require.NoError(t, err)
	if _, err := os.Stat(sdk); os.IsNotExist(err) {
		t.Skip("run npm ci in cmd/aftersales to exercise the pinned SDK")
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Tools []struct {
				Name  string
				Tools []struct{ Name string }
			}
			Input []struct{ Output json.RawMessage }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad request", 400)
			return
		}
		call := calls.Add(1)
		var item map[string]any
		switch call {
		case 1:
			var name, namespace string
			for _, tool := range req.Tools {
				if strings.HasSuffix(tool.Name, "escalate") {
					name = tool.Name
				}
				for _, nested := range tool.Tools {
					if nested.Name == "escalate" {
						name, namespace = nested.Name, tool.Name
					}
				}
			}
			if name == "" {
				t.Error("escalate missing from available tools")
				http.Error(w, "no escalation", 400)
				return
			}
			item = map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": name, "arguments": `{"product_id":"nsag","summary":"登录异常","reason":"核验现场","pending":["核对登录策略"]}`}
			if namespace != "" {
				item["namespace"] = namespace
			}
		case 2:
			var registration struct {
				Mode  string
				Event string `json:"event_id"`
				Ref   string `json:"matter_ref"`
			}
			for _, input := range req.Input {
				if len(input.Output) == 0 {
					continue
				}
				var result []struct{ Text string }
				if json.Unmarshal(input.Output, &result) == nil {
					for _, part := range result {
						if json.Unmarshal([]byte(part.Text), &registration) == nil && registration.Mode == "registered" {
							break
						}
					}
				}
			}
			if registration.Mode != "registered" || registration.Event == "" || registration.Ref == "" {
				t.Error("expected a registered matter")
				http.Error(w, "no matter", 400)
				return
			}
			ref := registration.Ref
			text, _ := json.Marshal(map[string]any{"answer_items": []any{}, "escalations": []any{map[string]any{
				"product_id": "nsag", "event_id": registration.Event, "confirm_refs": []string{ref}, "cancel_refs": []string{}, "cancel_reasons": map[string]string{},
				"details": map[string]any{ref: map[string]any{"summary": "登录异常", "pending": []string{"核对登录策略"}, "verification_refs": []any{}}},
			}}})
			item = map[string]any{"type": "message", "id": "msg_1", "role": "assistant", "status": "completed", "content": []any{map[string]string{"type": "output_text", "text": string(text)}}}
		default:
			t.Error("unexpected retry")
			http.Error(w, "retry", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		event := func(kind string, fields map[string]any) {
			fields["type"] = kind
			b, _ := json.Marshal(fields)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		}
		id := fmt.Sprintf("resp_%d", call)
		event("response.created", map[string]any{"response": map[string]any{"id": id}})
		event("response.output_item.done", map[string]any{"item": item, "output_index": 0})
		event("response.completed", map[string]any{"response": map[string]any{"id": id, "status": "completed", "output": []any{item}, "usage": map[string]int{"input_tokens": 4, "output_tokens": 5, "total_tokens": 9}}})
	}))
	defer server.Close()
	wrapper := filepath.Join(t.TempDir(), "tmp-20261217-local-escalation-sdk.mjs")
	code := fmt.Sprintf(`import {Codex as SDK} from %q
 export class Codex extends SDK{
 constructor(opts){
 super({...opts,baseUrl:%q,config:{...opts.config,model_provider:"replay",model_providers:{replay:{name:"replay",base_url:%q,wire_api:"responses",requires_openai_auth:false,request_max_retries:0,stream_max_retries:0}}}})
 }
 }`, sdk, server.URL, server.URL)
	require.NoError(t, os.WriteFile(wrapper, []byte(code), 0600))
	serveEscalation(t, wrapper, "gpt-5")
	require.EqualValues(t, 2, calls.Load())
}
