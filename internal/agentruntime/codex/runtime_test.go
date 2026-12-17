package codex_test

import (
	"context"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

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
