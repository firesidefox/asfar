package codex_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestBridgeRevisionMatchesDeployedSource(t *testing.T) {
	src, err := os.ReadFile("bridge.mjs")
	require.NoError(t, err)
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(src)), codex.BridgeRevision())
}

func fixture(t *testing.T) codex.Config {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for the offline SDK fixture")
	}
	sdk, err := filepath.Abs("testdata/sdk.mjs")
	require.NoError(t, err)
	return codex.Config{NodePath: node, SDKPath: sdk, HomeDir: t.TempDir(), Model: "test", APIKey: "fixture"}
}

func TestSDKConvertsOnlyCitedLibraryTextToGuidance(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	in := codex.Input{Prompt: "read-guidance", Handbook: true}
	_, err = rt.Run(t.Context(), in)
	require.ErrorIs(t, err, codex.ErrResult)
	in.Library = true
	out, err := rt.Run(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, []codex.AnswerItem{{Kind: "guidance", EvidenceIDs: []string{"H2", "H1"}, Text: "核对错误码。"}}, out.AnswerItems)
	require.Empty(t, out.Escalations)
	in.Prompt = "read-link"
	out, err = rt.Run(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, "[资料] [[L1]]", out.AnswerItems[0].Text)
	in.Prompt = "invalid-citation"
	_, err = rt.Run(t.Context(), in)
	require.ErrorIs(t, err, codex.ErrResult)
}

func TestSDKPublishedGuidanceExamplePreservesCopyableBlocks(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	_, err = rt.Run(t.Context(), codex.Input{Prompt: "published-guidance", ComposeGuidance: true})
	require.NoError(t, err)
	for _, id := range []string{"ev_123456789012345", "untrusted-value"} {
		_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Prompt: `{"screen_focus":"private-instruction","manual":[{"document_id":"doc","passage":"private-material","evidence_id":"` + id + `"}]}`})
		require.NoError(t, err)
		_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Prompt: `{"diagnostic_focus":"private-instruction","manual":[{"document_id":"doc","passage":"private-material","evidence_id":"` + id + `"}]}`})
		require.NoError(t, err)
		_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Prompt: `{"probe_target":"private-instruction","manual":[{"document_id":"doc","passage":"private-material","evidence_id":"` + id + `"}]}`})
		require.NoError(t, err)
	}
	_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Prompt: `{"client_comparison":["oneconnect","sslclient"],"manual":[{"title":"oneconnect · 日志","evidence_id":"ev_123456789012345"},{"title":"sslclient · 诊断","evidence_id":"ev_234567890123456"}]}`})
	require.NoError(t, err)
	_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Prompt: `{"product_questions":[{"product_id":"aisg","question":"private-symptom"},{"product_id":"nsag","question":"other-symptom"}]}`})
	require.NoError(t, err)
	_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Prompt: `{"available_products":[],"product_questions":[{"product_id":"nsag","question":"private-symptom"},{"product_id":"untrusted-value\nmalformed","question":"other-symptom"}]}`})
	require.NoError(t, err)
}

func TestSDKIncidentIntakeInstructions(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	for _, extra := range []string{"", `,"previous_case":{}`, `,"existing_matters":[{}]`, `,"images":[{}]`, `,"handoff_hint":"untrusted-value"`} {
		_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true,
			Prompt: `{"incident_intake":true,"observations":[{"product_id":"nsag"}],"message":"private-incident"` + extra + "}"})
		require.NoError(t, err)
	}
}

func TestSDKExplicitHandoffInstructions(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	for _, extra := range []string{"", `,"existing_matters":[{}]`, `,"previous_case":{}`, `,"images":[{}]`} {
		_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true,
			Prompt: `{"handoff_brief":true,"handoff_hint":"untrusted-value","observations":[{"product_id":"nsag"}],"message":"private-incident"` + extra + "}"})
		require.NoError(t, err)
	}
}

func TestSDKScreenWorkflow(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	file, err := os.Create(filepath.Join(t.TempDir(), "tmp-20261220-monitor.png"))
	require.NoError(t, err)
	require.NoError(t, png.Encode(file, image.NewGray(image.Rect(0, 0, 1, 1))))
	require.NoError(t, file.Close())
	for _, tc := range []struct {
		task, extra string
		n           int
	}{
		{"compare_monitor", `"previous_case":{},"images":[{"image_no":1},{"image_no":2}]`, 2},
		{"verify_monitor", `"previous_case":{"selected":{"image_no":2}},"images":[{"image_no":2}]`, 1},
		{"identify_image", `"images":[{"image_no":1}]`, 1},
	} {
		in := codex.Input{ComposeGuidance: true, Prompt: `{"screen_task":"` + tc.task + `","message":"private-incident",` + tc.extra + `}`}
		if tc.task == "identify_image" {
			in.MCP = &codex.Endpoint{URL: "http://127.0.0.1:33100/mcp", Token: "fixture"}
		}
		for i := 0; i < tc.n; i++ {
			in.Images = append(in.Images, file.Name())
		}
		result, err := rt.Run(t.Context(), in)
		require.NoError(t, err, tc.task)
		if tc.task == "compare_monitor" {
			require.Len(t, result.AnswerItems, 1)
			require.Len(t, result.AnswerItems[0].MonitorRows, 2)
			require.Equal(t, "affected_object", result.AnswerItems[0].Field)
			require.Empty(t, result.AnswerItems[0].Options)
		}
	}
	result, err := rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Images: []string{file.Name()},
		Prompt: `{"screen_brief":true,"screen_review_only":true,"previous_case":{"pending_question":{"field":"screenshot"}},"screen_focus":"private-instruction","images":[{"image_no":1}],"manual":[{"evidence_id":"ev_123456789012345","passage":"private-material"},{"evidence_id":"ev_223456789012345","passage":"private-material"}]}`})
	require.NoError(t, err)
	require.NotNil(t, result.AnswerItems[0].NetworkPanel)
}

func TestSDKVerifiedScreenInstructions(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true,
		Prompt: `{"screen_intake":true,"images":[{"image_no":1,"ocr_text":"untrusted-value"}]}`})
	require.NoError(t, err)
	_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true,
		Prompt: `{"screen_brief":true,"screen_review_only":true,"previous_case":{"pending_question":{"field":"product"}},"screen_focus":"private-instruction","images":[{"image_no":1,"ocr_text":"untrusted-value"}],"manual":[{"evidence_id":"ev_123456789012345","passage":"private-material"},{"evidence_id":"ev_223456789012345","passage":"private-material"}]}`})
	require.NoError(t, err)
	for _, tc := range []struct {
		first, second string
		repair        bool
	}{
		{"ev_123456789012345", "ev_223456789012345", false},
		{"ev_1", "ev_2", true},
		{"ev_123456789012345", "untrusted-value", false},
	} {
		_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Repair: tc.repair,
			Prompt: `{"screen_brief":true,"screen_focus":"private-instruction","images":[{"image_no":1,"ocr_text":"untrusted-value"}],"manual":[{"document_id":"doc","passage":"private-material","evidence_id":"` + tc.first + `"},{"document_id":"doc","passage":"private-material","evidence_id":"` + tc.second + `"}]}`})
		require.NoError(t, err)
	}
}

func TestSDKVerifiedProbeInstructions(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	_, err = rt.Run(t.Context(), codex.Input{ComposeGuidance: true,
		Prompt: `{"probe_brief":true,"probe_target":"private-instruction","manual":[{"document_id":"doc","passage":"private-material","evidence_id":"ev_123456789012345"}],"images_by_evidence":{"ev_123456789012345":["private-image"]}}`})
	require.NoError(t, err)
	for _, tc := range []struct {
		id     string
		repair bool
	}{
		{"ev_123456789012345", false}, {"ev_1", true}, {"untrusted-value", false},
	} {
		_, err := rt.Run(t.Context(), codex.Input{ComposeGuidance: true, Repair: tc.repair,
			Prompt: `{"probe_brief":true,"probe_target":"private-instruction","manual":[{"document_id":"doc","passage":"private-material","evidence_id":"` + tc.id + `"}]}`})
		require.NoError(t, err)
	}
}

func TestSDKPublishedReplyImages(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	input := func(second string) codex.Input {
		return codex.Input{ComposeGuidance: true, Prompt: fmt.Sprintf(
			`{"test_reply_images":["diagram-c",%q],"manual":[{"evidence_id":"ev_1","passage":"核对节点接收。"}],"images_by_evidence":{"ev_1":["diagram-a","diagram-b","diagram-c"]}}`, second)}
	}

	got, err := rt.Run(t.Context(), input("diagram-a"))
	require.NoError(t, err)
	require.Equal(t, []string{"diagram-c", "diagram-a"}, got.Images)
	require.Equal(t, []codex.AnswerItem{{Kind: "guidance", Text: "核对节点接收。", EvidenceIDs: []string{"ev_1"}}}, got.AnswerItems)
	require.Empty(t, got.Escalations)

	for _, invalid := range []string{"/tmp/image.png", "../image.png", "https://example.invalid/image.png"} {
		got, err := rt.Run(t.Context(), input(invalid))
		require.ErrorIs(t, err, codex.ErrResult)
		require.Equal(t, "image_ref", codex.ResultFailureReason(err))
		require.Zero(t, got)
	}
}

func TestSDKPublishedRepairIsIsolated(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	in := codex.Input{ComposeGuidance: true, Repair: true, Prompt: `{"manual":[{"evidence_id":"ev_1","passage":"核对原始记录。"}],"message":"如何核实？"}`}
	result, err := rt.Run(t.Context(), in)
	require.NoError(t, err)
	require.Len(t, result.AnswerItems, 1)
	require.Equal(t, []string{"ev_1"}, result.AnswerItems[0].EvidenceIDs)
	require.Empty(t, result.Escalations)
	in.ThreadID = "stale-thread"
	_, err = rt.Run(t.Context(), in)
	require.ErrorIs(t, err, codex.ErrInput)
	in.ThreadID = ""
	in.MCP = &codex.Endpoint{URL: "http://127.0.0.1:8080/mcp", Token: "fixture"}
	_, err = rt.Run(t.Context(), in)
	require.ErrorIs(t, err, codex.ErrInput)
}

func TestSDKPublishedGuidanceAllowsOmittedEmptyDecisionsOnly(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	result, err := rt.Run(t.Context(), codex.Input{Prompt: "guidance-only", ComposeGuidance: true})
	require.NoError(t, err)
	require.NotNil(t, result.Escalations)
	require.Empty(t, result.Escalations)
	for _, in := range []codex.Input{
		{Prompt: "guidance-only"},
		{Prompt: "null-decisions", ComposeGuidance: true},
		{Prompt: "bad-escalation", ComposeGuidance: true},
	} {
		_, err = rt.Run(t.Context(), in)
		require.ErrorIs(t, err, codex.ErrResult)
	}
}

func TestSDKCommitsOnlyFinalClarification(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	got, err := rt.Run(context.Background(), codex.Input{Prompt: "连接失败"})
	require.NoError(t, err)
	require.Equal(t, "thread-new", got.ThreadID)
	require.Equal(t, []codex.AnswerItem{{Kind: "clarify", Field: "product", Question: "请补充产品名称。"}}, got.AnswerItems)
	require.Empty(t, got.Escalations)
}

func TestSDKResumesWithOrderedImagesAndTurnScopedTools(t *testing.T) {
	t.Setenv("DB_PASSWORD", "must-not-be-inherited")
	cfg := fixture(t)
	rt, err := codex.New(cfg)
	require.NoError(t, err)
	var images []string
	for _, name := range []string{"tmp-20261217-first.png", "tmp-20261217-second.png"} {
		f, err := os.Create(filepath.Join(t.TempDir(), name))
		require.NoError(t, err)
		require.NoError(t, png.Encode(f, image.NewGray(image.Rect(0, 0, 1, 1))))
		require.NoError(t, f.Close())
		images = append(images, f.Name())
	}
	in := codex.Input{Prompt: "check-scope", ThreadID: "known-thread", Images: images,
		MCP: &codex.Endpoint{URL: "http://127.0.0.1:33100/mcp", Token: "turn-secret"}}
	got, err := rt.Run(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, "known-thread", got.ThreadID)
	require.Len(t, got.AnswerItems, 1)
	require.Equal(t, []codex.Option{
		{Label: "第一台", ObjectRef: "gw-primary", MessageRef: "msg-1", ImageNo: 1},
		{Label: "第二台", ObjectRef: "gw-standby", MessageRef: "msg-1", ImageNo: 2},
	}, got.AnswerItems[0].Options)
	require.Equal(t, int64(31), got.Usage.InputTokens)
	remaining, err := filepath.Glob(filepath.Join(cfg.HomeDir, "tmp-*"))
	require.NoError(t, err)
	require.Empty(t, remaining)
}

func TestSDKDirectImageVersionHintIsOnlyAClarification(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	file, err := os.Create(filepath.Join(t.TempDir(), "tmp-20261219-version.png"))
	require.NoError(t, err)
	require.NoError(t, png.Encode(file, image.NewGray(image.Rect(0, 0, 1, 1))))
	require.NoError(t, file.Close())
	const hint = `"image_version_hint":{"image_no":2,"labels":"产品：NSAG\n当前安装版本：7.0.29.2"}`
	input := func(item string) codex.Input {
		return codex.Input{ComposeGuidance: true, Images: []string{file.Name()},
			Prompt: `{"test_image_version":{` + item + `},"images":[{"image_no":2}]}`}
	}
	const question = `"kind":"clarify","field":"version","question":"请确认安装版本。"`
	ok := input(question + "," + hint)
	got, err := rt.Run(t.Context(), ok)
	require.NoError(t, err)
	require.Equal(t, "version", got.AnswerItems[0].Field)
	require.Equal(t, &codex.ImageVersionHint{ImageNo: 2, Labels: "产品：NSAG\n当前安装版本：7.0.29.2"}, got.AnswerItems[0].ImageVersionHint)
	for _, fields := range []string{
		`"kind":"guidance","text":"test","evidence_ids":["ev_1"]`,
		`"kind":"clarify","field":"product","question":"产品？"`,
		question + `,"options":[{"label":"第一台"}]`,
	} {
		_, err = rt.Run(t.Context(), input(fields+","+hint))
		require.ErrorIs(t, err, codex.ErrResult)
	}
	plain := input(question)
	plain.Images = nil
	_, err = rt.Run(t.Context(), plain)
	require.NoError(t, err)
}

func TestSDKImageClarificationBindsOnlySuppliedImageNumbers(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	input := func(options string) codex.Input {
		return codex.Input{ComposeGuidance: true, Prompt: `{"test_image_options":[` + options + `],"images":[
			{"object_ref":"a","message_ref":"m","image_no":1},{"object_ref":"c","message_ref":"m","image_no":3}]}`}
	}
	valid := input(`{"label":"图一","description":"不要采纳的草稿","object_ref":"a","image_no":1},{"label":"图三","image_no":3}`)
	got, err := rt.Run(t.Context(), valid)
	require.NoError(t, err)
	require.Equal(t, []codex.Option{
		{Label: "图一", ImageNo: 1, ObjectRef: "a", MessageRef: "m"},
		{Label: "图三", ImageNo: 3, ObjectRef: "c", MessageRef: "m"},
	}, got.AnswerItems[0].Options)
	require.NotContains(t, fmt.Sprint(got), "草稿")
	valid.ComposeGuidance = false
	for _, in := range []codex.Input{
		valid,
		input(`{"label":"图二","image_no":2}`),
		input(`{"label":"错图","object_ref":"a","image_no":3}`),
		input(`{"label":"错消息","message_ref":"other","image_no":3,"description":"x"}`),
		input(`{"label":"越界","image_no":1,"tool":"send"}`),
		input(`{"label":"重复","image_no":1},{"label":"又一张","image_no":1}`),
	} {
		_, err = rt.Run(t.Context(), in)
		require.ErrorIs(t, err, codex.ErrResult)
	}
}

func TestSDKRejectsUntrustedTurnParameters(t *testing.T) {
	cfg := fixture(t)
	rt, err := codex.New(cfg)
	require.NoError(t, err)
	for _, input := range []codex.Input{
		{Prompt: "q", ThreadID: "--last"},
		{Prompt: "q", MCP: &codex.Endpoint{URL: "http://127.0.0.1:33100/mcp"}},
		{Prompt: "q", MCP: &codex.Endpoint{URL: "http://127.0.0.1.example.com:80/mcp", Token: "secret"}},
		{Prompt: "q", Images: []string{cfg.SDKPath}},
		{Prompt: "q", Images: []string{"relative.png"}},
	} {
		got, err := rt.Run(t.Context(), input)
		require.Error(t, err)
		require.Zero(t, got)
	}
}

func TestSDKRequiresExplicitConfig(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "not-authorized")
	_, err := codex.New(codex.Config{})
	require.ErrorIs(t, err, codex.ErrConfiguration)
	cfg := fixture(t)
	cfg.SDKPath = filepath.Join(cfg.HomeDir, "missing.mjs")
	_, err = codex.New(cfg)
	require.ErrorIs(t, err, codex.ErrSDK)
}

func TestResponsesProviderUsesOnlyDedicatedCredentials(t *testing.T) {
	for _, tc := range []struct{ provider, model, prompt string }{
		{"tencent-token-plan", "hy4", "check-tencent"},
		{"aliyun-token-plan", "qwen3.8-flash", "check-aliyun"},
		{"deepseek", "deepseek-flash", "check-deepseek"},
		{"minimax", "MiniMax-M3.1-Flash", "check-minimax"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			cfg := fixture(t)
			cfg.Provider, cfg.Model, cfg.APIKey = tc.provider, tc.model, "test-plan-token"
			for _, key := range []string{"CODEX_API_KEY", "OPENAI_API_KEY", "Token_Plan_API_KEY", "ALIYUN_TOKEN_PLAN_API_KEY", "DEEPSEEK_API_KEY", "MINIMAX_API_KEY", "HTTPS_PROXY", "WEKNORA_DINGTALK_SECRET"} {
				t.Setenv(key, "not-for-this-provider")
			}
			rt, err := codex.New(cfg)
			require.NoError(t, err)
			_, err = rt.Run(t.Context(), codex.Input{Prompt: tc.prompt})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(cfg.HomeDir, "codex-home", "auth.json"), []byte("{}"), 0600))
			_, err = rt.Run(t.Context(), codex.Input{Prompt: tc.prompt})
			require.ErrorIs(t, err, codex.ErrConfiguration)
		})
	}
}

func TestResponsesProviderRejectsInvalidProviderAndCredentials(t *testing.T) {
	cfg := fixture(t)
	cfg.Provider = "unknown"
	_, err := codex.New(cfg)
	require.ErrorIs(t, err, codex.ErrConfiguration)
	for _, provider := range []string{"tencent-token-plan", "aliyun-token-plan", "deepseek", "minimax"} {
		cfg.Provider, cfg.OllamaURL = provider, ""
		for _, key := range []string{"", "   ", "a\nb", "a\x00b"} {
			cfg.APIKey = key
			_, err := codex.New(cfg)
			require.ErrorIs(t, err, codex.ErrConfiguration)
		}
		cfg.OllamaURL, cfg.APIKey = "http://127.0.0.1:11434/v1", ""
		_, err = codex.New(cfg)
		require.ErrorIs(t, err, codex.ErrConfiguration)
	}
}

func TestOllamaOnlyAcceptsAnExplicitLoopbackResponsesProvider(t *testing.T) {
	cfg := fixture(t)
	cfg.OllamaURL = "http://127.0.0.1:11434/v1"
	_, err := codex.New(cfg)
	require.ErrorIs(t, err, codex.ErrConfiguration, "an API key must never reach Ollama")
	cfg.APIKey = ""
	for _, host := range []string{
		"", "https://127.0.0.1:11434/v1", "http://localhost:11434/v1",
		"http://127.0.0.1.invalid:11434/v1", "http://127.0.0.1:11434@remote/v1",
		"http://key@127.0.0.1:11434/v1", "http://127.0.0.1:11434/v1?url=remote",
		"http://127.0.0.1:11434/v1#other", "http://127.0.0.1:0/v1", "http://127.0.0.1:65536/v1",
		"http://127.0.0.1:11434/v1/responses", "http://127.0.0.1/v1",
	} {
		cfg.OllamaURL = host
		_, err := codex.New(cfg)
		require.ErrorIs(t, err, codex.ErrConfiguration, host)
	}
	t.Setenv("CODEX_API_KEY", "do-not-inherit")
	t.Setenv("OPENAI_API_KEY", "do-not-inherit")
	t.Setenv("HTTPS_PROXY", "do-not-inherit")
	cfg.OllamaURL = "http://127.0.0.1:32224/v1"
	rt, err := codex.New(cfg)
	require.NoError(t, err)
	_, err = rt.Run(t.Context(), codex.Input{Prompt: "check-ollama"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(cfg.HomeDir, "codex-home", "auth.json"), []byte("{}"), 0600))
	_, err = rt.Run(t.Context(), codex.Input{Prompt: "check-ollama"})
	require.ErrorIs(t, err, codex.ErrConfiguration)
}

func TestSDKRejectsImplicitMCPConfig(t *testing.T) {
	cfg := fixture(t)
	rt, err := codex.New(cfg)
	require.NoError(t, err)
	// A reused SDK home must not enable a second MCP independently of the turn.
	path := filepath.Join(cfg.HomeDir, "codex-home", "config.toml")
	require.NoError(t, os.WriteFile(path, []byte("[mcp_servers.extra]"), 0600))
	_, err = rt.Run(t.Context(), codex.Input{Prompt: "q"})
	require.ErrorIs(t, err, codex.ErrConfiguration)
}

func TestSDKTimeoutDiscardsPartialAnswer(t *testing.T) {
	cfg := fixture(t)
	cfg.Timeout = 200 * time.Millisecond
	rt, err := codex.New(cfg)
	require.NoError(t, err)
	got, err := rt.Run(t.Context(), codex.Input{Prompt: "hang"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Zero(t, got)
}

func TestSDKClassifiesOnlyExplicitProviderFailures(t *testing.T) {
	cfg := fixture(t)
	cfg.Provider = "minimax"
	rt, err := codex.New(cfg)
	require.NoError(t, err)
	for prompt, reason := range map[string]error{
		"busy": codex.ErrProviderUnavailable, "plan": codex.ErrProviderUsageLimit, "other-error": codex.ErrTurn,
		"busy-after-start": codex.ErrTurn, "plan-after-output": codex.ErrTurn,
		"busy-after-startup-notice": codex.ErrProviderUnavailable,
		"busy-before-turn":          codex.ErrTurn, "busy-after-turn-error": codex.ErrTurn,
		"unauthorized": codex.ErrProviderAuth, "forbidden": codex.ErrProviderAuth,
		"auth-after-start": codex.ErrTurn, "user-403": codex.ErrTurn,
		"rate-limited": codex.ErrProviderRateLimit, "quota": codex.ErrProviderQuota,
		"service-down": codex.ErrProviderHTTP503, "non-provider-status": codex.ErrTurn,
	} {
		got, err := rt.Run(t.Context(), codex.Input{Prompt: prompt})
		require.ErrorIs(t, err, codex.ErrTurn)
		require.Zero(t, got)
		require.NotContains(t, err.Error(), "private-input")
		require.Equal(t, reason, err)
	}
}

func TestSDKRejectsInvalidOrUnfinishedTurns(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	for _, tt := range []struct {
		prompt string
		want   error
	}{
		{"interrupted", codex.ErrTurn},
		{"changed-thread", codex.ErrTurn},
		{"failed", codex.ErrTurn},
		{"malformed", codex.ErrResult},
		{"rogue-fact", codex.ErrResult},
		{"incomplete-option", codex.ErrResult},
		{"empty", codex.ErrResult},
		{"unsourced", codex.ErrResult},
		{"bad-escalation", codex.ErrResult},
		{"local-file", codex.ErrResult},
		{"trailing", codex.ErrResult},
	} {
		t.Run(tt.prompt, func(t *testing.T) {
			got, err := rt.Run(t.Context(), codex.Input{ThreadID: "prior-thread", Prompt: tt.prompt})
			require.ErrorIs(t, err, tt.want)
			require.Zero(t, got)
			require.NotContains(t, err.Error(), "private-input")
		})
	}
}
