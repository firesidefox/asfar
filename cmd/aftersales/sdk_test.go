package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPinnedSDKWithLocalProvider(t *testing.T) {
	row := strings.SplitN(string(exampleInput), "\n", 2)[0]
	out := runPinnedSDK(t, row, func(call int32, request localRequest) map[string]any {
		if call == 1 {
			var search, namespace string
			var names []string
			for _, tool := range request.Tools {
				names = append(names, tool.Name)
				switch tool.Name {
				case "shell", "exec_command", "apply_patch", "web_search", "create_goal":
					t.Errorf("unexpected tool %s in isolated turn", tool.Name)
				}
				for _, fn := range tool.Tools {
					if fn.Name == "search_product_knowledge" {
						search, namespace = fn.Name, tool.Name
					}
				}
				if strings.HasSuffix(tool.Name, "search_product_knowledge") {
					search = tool.Name
				}
			}
			if search == "" {
				t.Errorf("support tool missing, got %v", names)
				return nil
			}
			item := map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": search, "arguments": `{"product_id":"nsag","query":"诊断日志"}`}
			if namespace != "" {
				item["namespace"] = namespace
			}
			return item
		}
		data, _ := json.Marshal(request.Input)
		if !bytes.Contains(data, []byte("示例手册")) {
			t.Errorf("missing MCP result in follow-up, input length %d", len(data))
		}
		return localReply(codex.AnswerItem{Kind: "clarify", Field: "version", Question: "请补充设备版本。"})
	})
	require.Contains(t, out, "请补充设备版本")
}

func TestPinnedSDKResumesWithSelectedImage(t *testing.T) {
	rows := strings.Split(string(exampleInput), "\n")
	const question = "需要排查哪一台设备？请回复第一台或第二台。"
	out := runPinnedSDK(t, strings.Join(rows[1:3], "\n"), func(call int32, request localRequest) map[string]any {
		// A fresh thread can contain previous_case but cannot reproduce the
		// preceding assistant message in the CLI's own conversation history.
		var resumed bool
		var images []string
		var prompt struct {
			Message  string
			Images   []codex.Option
			Previous struct{ Selected codex.Option } `json:"previous_case"`
		}
		for _, item := range request.Input {
			for _, part := range item.Content {
				if item.Role == "assistant" && strings.Contains(part.Text, question) {
					resumed = true
					images = nil
				}
				if item.Role == "user" && part.ImageURL != "" {
					images = append(images, part.ImageURL)
				}
				if item.Role == "user" && strings.HasPrefix(part.Text, "{") {
					if err := json.Unmarshal([]byte(part.Text), &prompt); err != nil {
						t.Error(err)
					}
				}
			}
		}
		expected := []byte{'1', '2'}
		if call == 2 {
			expected = expected[1:]
			if !resumed || prompt.Message != "第二台" || len(prompt.Images) != 1 || prompt.Images[0].ImageNo != 2 || prompt.Images[0].ObjectRef != prompt.Previous.Selected.ObjectRef {
				t.Error("missing CLI history or mismatched image selection")
			}
		}
		if len(images) != len(expected) || len(prompt.Images) != len(expected) {
			t.Errorf("turn %d: got %d images and %d references", call, len(images), len(prompt.Images))
			return nil
		}
		for i, url := range images {
			_, body, _ := strings.Cut(url, ";base64,")
			pic, _, err := image.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(body)))
			if err != nil {
				t.Errorf("turn %d: invalid image %d", call, i+1)
				return nil
			}
			red, _, _, _ := pic.At(0, 0).RGBA()
			if byte(red>>8) != expected[i] {
				t.Errorf("turn %d: image %d has the wrong fixture pixel", call, i+1)
			}
		}
		if call == 1 {
			prompt.Images[0].Label, prompt.Images[1].Label = "第一台", "第二台"
			return localReply(codex.AnswerItem{Kind: "clarify", Field: "affected_object", Question: question, Options: prompt.Images})
		}
		return localReply(codex.AnswerItem{Kind: "clarify", Field: "version", Question: "请补充第二台设备的版本。"})
	})
	require.Contains(t, out, question)
	require.Contains(t, out, "请补充第二台设备的版本")
}

func localReply(answer codex.AnswerItem) map[string]any {
	text, _ := json.Marshal(map[string]any{"answer_items": []codex.AnswerItem{answer}, "escalations": []any{}})
	return map[string]any{"type": "message", "id": "msg_1", "role": "assistant", "status": "completed", "content": []any{map[string]string{"type": "output_text", "text": string(text)}}}
}

type localRequest struct {
	Tools []struct {
		Name  string                  `json:"name"`
		Tools []struct{ Name string } `json:"tools"`
	}
	Input []struct {
		Role    string
		Output  any
		Content []struct {
			Text     string
			ImageURL string `json:"image_url"`
		}
	}
}

// Optional integration test. Use the demo's pinned SDK and CLI against a
// loopback Responses fixture, with synthetic input and no real credentials.
func runPinnedSDK(t *testing.T, input string, respond func(int32, localRequest) map[string]any) string {
	t.Helper()
	requireNode(t)
	sdk, err := filepath.Abs("node_modules/@openai/codex-sdk/dist/index.js")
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
		var request localRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "invalid", 400)
			return
		}
		call := calls.Add(1)
		item := respond(call, request)
		if item == nil {
			http.Error(w, "invalid replay input", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		event := func(kind string, fields map[string]any) {
			fields["type"] = kind
			b, _ := json.Marshal(fields)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		}
		event("response.created", map[string]any{"response": map[string]any{"id": fmt.Sprintf("resp_%d", call)}})
		event("response.output_item.done", map[string]any{"item": item, "output_index": 0})
		event("response.completed", map[string]any{"response": map[string]any{"id": fmt.Sprintf("resp_%d", call), "status": "completed", "output": []any{item}, "usage": map[string]int{"input_tokens": 4, "output_tokens": 5, "total_tokens": 9}}})
	}))
	defer server.Close()
	wrapper := filepath.Join(t.TempDir(), "tmp-20261217-local-sdk.mjs")
	code := fmt.Sprintf(`import {Codex as SDK} from %q
 export class Codex extends SDK{
 constructor(opts){
 super({...opts,baseUrl:%q,config:{...opts.config,model_provider:"replay",model_providers:{replay:{name:"replay",base_url:%q,wire_api:"responses",requires_openai_auth:false,request_max_retries:0,stream_max_retries:0}}}})
 }
 }`, sdk, server.URL, server.URL)
	require.NoError(t, os.WriteFile(wrapper, []byte(code), 0600))
	t.Setenv("WEKNORA_CODEX_MODEL", "gpt-5")
	t.Setenv("WEKNORA_CODEX_API_KEY", "offline-test-only")
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	var out bytes.Buffer
	err = run(ctx, []string{"-sdk", wrapper, "-input", "-"}, strings.NewReader(input), &out)
	require.NoError(t, err, "local HTTP calls: %d", calls.Load())
	require.EqualValues(t, 2, calls.Load())
	return out.String()
}
