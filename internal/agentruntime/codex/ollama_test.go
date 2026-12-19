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

func ollamaFixture(t *testing.T) codex.Config {
	t.Helper()
	cfg := fixture(t)
	sdk, err := filepath.Abs("../../../cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js")
	require.NoError(t, err)
	if _, err := os.Stat(sdk); os.IsNotExist(err) {
		t.Skip("install the pinned SDK in cmd/aftersales first")
	}
	cfg.SDKPath, cfg.Model, cfg.APIKey, cfg.Timeout = sdk, "qwen3:4b-instruct", "", 20*time.Second
	return cfg
}

func sendOllamaItem(w http.ResponseWriter, n int32, item map[string]any) {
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
}

// Exercise the pinned SDK's real namespace and tool output encoding against
// a local Responses stand-in. No Ollama installation or login is required.
func TestOllamaSDKCallsOnlyTheAdvertisedSupportTools(t *testing.T) {
	cfg := ollamaFixture(t)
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
		sendOllamaItem(w, n, item)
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

// Simulate model-selected calls in a published NSAG turn. The unrelated
// functions keep the namespace at the size used by the text replay.
func TestOllamaSDKGuidanceReadsSkillThenOriginal(t *testing.T) {
	cfg := ollamaFixture(t)
	const prompt = `{"message":"NSAG 测试字段异常如何排查？","product_skills":[{"path":".agents/skills/check/SKILL.md","description":"字段诊断"}]}`
	steps := []struct{ name, field, args, result string }{
		{"read_product_reference", "path", `{"product_id":"nsag","path":".agents/skills/check/SKILL.md"}`,
			`{"reference_only":true,"text":"在正式资料查测试字段"}`},
		{"search_product_knowledge", "query", `{"product_id":"nsag","query":"测试字段"}`,
			`{"leads":[{"document_id":"doc_17","readable":true,"match_start":3}]}`},
		{"read_document", "document_id", `{"product_id":"nsag","document_id":"doc_17","start":3}`,
			`{"passages":[{"evidence_id":"ev_000000000000017","text":"请核对测试字段的值。"}]}`},
	}
	names := []string{"list_products", "get_product", "wiki_index", "wiki_search", "wiki_read_page", "get_version",
		"search_client_knowledge", "read_client_document", "search_product_references", "search_issues", "get_issue", "query_compatibility", "escalate"}
	var toolCalls, calls atomic.Int32
	tools := server.NewMCPServer("test", "1", server.WithToolCapabilities(false))
	for _, name := range names {
		tools.AddTool(mcp.NewTool(name), func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			t.Errorf("unexpected call %q", req.Params.Name)
			return mcp.NewToolResultError("unexpected call"), nil
		})
	}
	for _, step := range steps {
		names = append(names, step.name)
		opts := []mcp.ToolOption{mcp.WithReadOnlyHintAnnotation(true), mcp.WithDestructiveHintAnnotation(false),
			mcp.WithOpenWorldHintAnnotation(false), mcp.WithString("product_id", mcp.Required())}
		if step.field == "query" {
			opts = append(opts, mcp.WithString("query"))
		} else {
			opts = append(opts, mcp.WithString(step.field, mcp.Required()), mcp.WithNumber("start"))
		}
		tools.AddTool(mcp.NewTool(step.name, opts...), func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			toolCalls.Add(1)
			args, err := json.Marshal(req.GetArguments())
			assert.NoError(t, err)
			assert.JSONEq(t, step.args, string(args))
			return mcp.NewToolResultText(step.result), nil
		})
	}
	mcpServer := httptest.NewServer(server.NewStreamableHTTPServer(tools, server.WithStateLess(true)))
	defer mcpServer.Close()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		type schema struct {
			Properties map[string]struct{ Type string }
			Required   []string
		}
		type input struct {
			Type, Name, Namespace, Arguments, Output string
			CallID                                   string `json:"call_id"`
			Content                                  json.RawMessage
		}
		var req struct {
			Tools []struct {
				Type, Name string
				Parameters schema
			}
			Input []input
		}
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			w.WriteHeader(422)
			return
		}
		catalog := make(map[string]schema)
		for _, tool := range req.Tools {
			assert.Equal(t, "function", tool.Type)
			catalog[tool.Name] = tool.Parameters
		}
		assert.Len(t, req.Tools, len(names))
		for _, name := range names {
			assert.Contains(t, catalog, name)
		}
		for _, step := range steps {
			params := catalog[step.name]
			assert.Equal(t, "string", params.Properties["product_id"].Type)
			assert.Contains(t, params.Required, "product_id")
			assert.Equal(t, "string", params.Properties[step.field].Type)
			if step.field != "query" {
				assert.Contains(t, params.Required, step.field)
				assert.Equal(t, "number", params.Properties["start"].Type)
			}
		}
		n := calls.Add(1)
		if int(n) > len(steps)+1 {
			t.Error("unexpected retry")
			w.WriteHeader(422)
			return
		}
		history, outputs := map[string]input{}, map[string]string{}
		var content string
		for _, item := range req.Input {
			switch item.Type {
			case "function_call":
				history[item.CallID] = item
			case "function_call_output":
				outputs[item.CallID] = item.Output
			default:
				content += string(item.Content)
			}
		}
		assert.Contains(t, content, ".agents/skills/check/SKILL.md")
		assert.Contains(t, content, "read_product_reference")
		assert.Len(t, history, int(n)-1)
		assert.Len(t, outputs, int(n)-1)
		for i, step := range steps[:n-1] {
			id := fmt.Sprintf("call_%d", i+1)
			assert.Empty(t, history[id].Namespace)
			assert.Equal(t, step.name, history[id].Name)
			assert.JSONEq(t, step.args, history[id].Arguments)
			assert.Contains(t, outputs[id], step.result)
		}
		if int(n) <= len(steps) {
			step := steps[n-1]
			sendOllamaItem(w, n, map[string]any{"type": "function_call", "id": fmt.Sprintf("fc_%d", n),
				"call_id": fmt.Sprintf("call_%d", n), "name": step.name, "arguments": step.args})
			return
		}
		sendOllamaItem(w, n, map[string]any{"type": "message", "id": "msg_1", "role": "assistant", "status": "completed",
			"content": []any{map[string]string{"type": "output_text", "text": `{"answer_items":[{"kind":"guidance","evidence_ids":["ev_000000000000017"],"text":"请核对测试字段的值。"}],"escalations":[]}`}}})
	}))
	defer backend.Close()
	cfg.OllamaURL = backend.URL + "/v1"
	rt, err := codex.New(cfg)
	require.NoError(t, err)
	result, err := rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Prompt: prompt,
		MCP: &codex.Endpoint{URL: mcpServer.URL + "/mcp", Token: "fixture-secret"}})
	require.NoError(t, err)
	require.EqualValues(t, 4, calls.Load())
	require.EqualValues(t, 3, toolCalls.Load())
	require.Equal(t, []codex.AnswerItem{{Kind: "guidance", EvidenceIDs: []string{"ev_000000000000017"}, Text: "请核对测试字段的值。"}}, result.AnswerItems)
}
