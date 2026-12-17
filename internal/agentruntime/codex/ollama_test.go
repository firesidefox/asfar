package codex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Exercise the pinned SDK's real namespace and tool output encoding against
// a local Responses stand-in. No Ollama installation or login is required.
func TestOllamaSDKCallsOnlyTheAdvertisedSupportTools(t *testing.T) {
	cfg := fixture(t)
	sdk, err := filepath.Abs("../../../cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js")
	require.NoError(t, err)
	if _, err := os.Stat(sdk); os.IsNotExist(err) {
		t.Skip("install the pinned SDK in cmd/aftersales first")
	}
	cfg.SDKPath, cfg.Model, cfg.APIKey, cfg.Timeout = sdk, "qwen3:4b-instruct", "", 20*time.Second
	var toolCalls, calls atomic.Int32
	tools := server.NewMCPServer("test", "1", server.WithToolCapabilities(false))
	tools.AddTool(mcp.NewTool("search_product_knowledge", mcp.WithReadOnlyHintAnnotation(true), mcp.WithDestructiveHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false)), func(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		toolCalls.Add(1)
		return mcp.NewToolResultText(`{"evidence":[{"evidence_id":"example-id","excerpt":"打开策略中心"}]}`), nil
	})
	mcpServer := httptest.NewServer(server.NewStreamableHTTPServer(tools, server.WithStateLess(true)))
	defer mcpServer.Close()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools  []struct{ Type, Name string }
			Model  string
			Input  json.RawMessage
			Stream bool
		}
		assert.Equal(t, "/v1/responses", r.URL.Path)
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.True(t, req.Stream)
		assert.Equal(t, cfg.Model, req.Model)
		assert.NotContains(t, string(req.Input), "fixture-secret")
		assert.NotContains(t, string(req.Input), "You are a coding agent")
		assert.Contains(t, string(req.Input), "你是企业售后助手")
		assert.NotContains(t, string(req.Input), "skills_instructions")
		assert.Contains(t, string(req.Input), "如何查看策略？")
		assert.Equal(t, 1, strings.Count(string(req.Input), `"role":"system"`))
		if !assert.Len(t, req.Tools, 1) {
			w.WriteHeader(422)
			return
		}
		assert.Equal(t, "function", req.Tools[0].Type)
		assert.Equal(t, "search_product_knowledge", req.Tools[0].Name)
		var item map[string]any
		n := calls.Add(1)
		switch n {
		case 1:
			item = map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "search_product_knowledge", "arguments": "{}"}
		case 2:
			assert.Contains(t, string(req.Input), "example-id")
			assert.NotContains(t, string(req.Input), `"namespace"`)
			item = map[string]any{"type": "message", "id": "msg_1", "role": "assistant", "status": "completed", "content": []any{map[string]string{"type": "output_text", "text": `{"answer_items":[{"kind":"guidance","text":"操作说明","evidence_ids":["example-id"]}],"escalations":[]}`}}}
		default:
			t.Error("unexpected retry")
			w.WriteHeader(422)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		event := func(kind string, fields map[string]any) {
			fields["type"] = kind
			b, _ := json.Marshal(fields)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		}
		id := fmt.Sprintf("resp_%d", n)
		event("response.created", map[string]any{"response": map[string]string{"id": id}})
		event("response.output_item.done", map[string]any{"item": item, "output_index": 0})
		event("response.completed", map[string]any{"response": map[string]any{"id": id, "status": "completed", "output": []any{item}, "usage": map[string]int{"input_tokens": 4, "output_tokens": 6, "total_tokens": 10}}})
	}))
	defer backend.Close()
	cfg.OllamaURL = backend.URL + "/v1"
	rt, err := codex.New(cfg)
	require.NoError(t, err)
	result, err := rt.Run(t.Context(), codex.Input{Prompt: "如何查看策略？", MCP: &codex.Endpoint{URL: mcpServer.URL + "/mcp", Token: "fixture-secret"}})
	require.NoError(t, err)
	require.EqualValues(t, 2, calls.Load())
	require.EqualValues(t, 1, toolCalls.Load())
	require.Len(t, result.AnswerItems, 1)
	require.Equal(t, []string{"example-id"}, result.AnswerItems[0].EvidenceIDs)
}
