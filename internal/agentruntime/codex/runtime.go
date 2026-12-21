package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed bridge.mjs
var bridge string

// BridgeRevision identifies the embedded instructions and SDK adapter.
// It excludes provider credentials, model inputs and conversation data.
func BridgeRevision() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(bridge)))
}

var (
	ErrConfiguration       = errors.New("codex: configure an absolute Node.js executable, SDK entry, private home, model and either an API key or a loopback Ollama URL")
	ErrSDK                 = errors.New("codex: cannot load @openai/codex-sdk")
	ErrTurn                = errors.New("codex: SDK turn did not complete")
	ErrProviderUnavailable = fmt.Errorf("%w: provider unavailable", ErrTurn)
	ErrProviderUsageLimit  = fmt.Errorf("%w: provider usage limit", ErrTurn)
	ErrProviderAuth        = fmt.Errorf("%w: provider access denied", ErrTurn)
	ErrProviderRateLimit   = fmt.Errorf("%w: provider rate limit", ErrTurn)
	ErrProviderQuota       = fmt.Errorf("%w: provider quota exceeded", ErrTurn)
	ErrProviderHTTP503     = fmt.Errorf("%w: provider HTTP 503", ErrTurn)
	ErrResult              = errors.New("codex: invalid structured answer")
	ErrInput               = errors.New("codex: invalid turn input")
)

type Runtime struct{ config Config }

// Only these fixed endpoints may receive a provider credential. Never take
// provider settings from the prompt or pass the key as the SDK's OpenAI key.
type responsesProvider struct {
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	EnvKey  string `json:"env_key"`
}

var remoteProviders = map[string]*responsesProvider{
	"deepseek":           {"DeepSeek", "https://api.deepseek.com", "DEEPSEEK_API_KEY"},
	"minimax":            {"MiniMax", "https://api.minimax.cn/v1", "MINIMAX_API_KEY"},
	"tencent-token-plan": {"Tencent_Cloud_Token_Plan", "https://tokenhub.tencentmaas.com/plan/v3", "Token_Plan_API_KEY"},
	"aliyun-token-plan":  {"Aliyun_Token_Plan", "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1", "ALIYUN_TOKEN_PLAN_API_KEY"},
}

// ResponsesProviderID returns the runtime provider for an exact model base URL.
func ResponsesProviderID(baseURL string) string {
	// WeKnora's native DeepSeek chat preset includes /v1. The Codex
	// Responses endpoint uses the provider root for either representation.
	if baseURL == "https://api.deepseek.com/v1" {
		return "deepseek"
	}
	for id, provider := range remoteProviders {
		if provider.BaseURL == baseURL {
			return id
		}
	}
	return ""
}

func New(c Config) (*Runtime, error) {
	if c.Provider != "" && (remoteProviders[c.Provider] == nil || c.OllamaURL != "" || strings.ContainsAny(c.APIKey, "\r\n\x00")) {
		return nil, ErrConfiguration
	}
	if !filepath.IsAbs(c.NodePath) || !filepath.IsAbs(c.HomeDir) || strings.TrimSpace(c.Model) == "" || c.Timeout < 0 {
		return nil, ErrConfiguration
	}
	if c.OllamaURL != "" {
		// Match the whole URL to reject DNS names, userinfo, queries and
		// alternate path encodings before anything reaches the SDK.
		u, err := url.Parse(c.OllamaURL)
		if err != nil || c.APIKey != "" {
			return nil, ErrConfiguration
		}
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 || c.OllamaURL != "http://127.0.0.1:"+u.Port()+"/v1" {
			return nil, ErrConfiguration
		}
	} else if strings.TrimSpace(c.APIKey) == "" {
		return nil, ErrConfiguration
	}
	if _, err := exec.LookPath(c.NodePath); err != nil {
		return nil, ErrConfiguration
	}
	if info, err := os.Stat(c.SDKPath); !filepath.IsAbs(c.SDKPath) || err != nil || !info.Mode().IsRegular() {
		return nil, ErrSDK
	}
	if err := os.MkdirAll(c.HomeDir, 0700); err != nil {
		return nil, ErrConfiguration
	}
	if info, err := os.Lstat(c.HomeDir); err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return nil, ErrConfiguration
	}
	private := filepath.Join(c.HomeDir, "codex-home")
	if err := os.MkdirAll(private, 0700); err != nil {
		return nil, ErrConfiguration
	}
	if info, err := os.Lstat(private); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, ErrConfiguration
	}
	if c.Timeout == 0 {
		c.Timeout = 2 * time.Minute
	}
	return &Runtime{config: c}, nil
}

func (r *Runtime) Run(ctx context.Context, in Input) (Result, error) {
	c := r.config
	if err := checkInput(in); err != nil {
		return Result{}, err
	}
	// An SDK home persists thread data only. Runtime policy and MCP endpoints
	// must not be merged with implicit settings from another deployment.
	private := filepath.Join(c.HomeDir, "codex-home")
	forbidden := []string{"config.toml", "AGENTS.md", "AGENTS.override.md", "hooks.json"}
	provider := remoteProviders[c.Provider]
	if c.OllamaURL != "" || provider != nil {
		forbidden = append(forbidden, "auth.json")
	}
	for _, name := range forbidden {
		if _, err := os.Lstat(filepath.Join(private, name)); !os.IsNotExist(err) {
			return Result{}, ErrConfiguration
		}
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	work, err := os.MkdirTemp(c.HomeDir, "tmp-"+time.Now().Format("20060102")+"-codex-turn-")
	if err != nil {
		return Result{}, ErrConfiguration
	}
	defer os.RemoveAll(work)
	// Each custom provider authenticates via its own environment variable.
	// Never pass that credential to the OpenAI client's apiKey option.
	openAIKey := c.APIKey
	if provider != nil {
		openAIKey = ""
	}
	payload, err := json.Marshal(struct {
		Input
		SDKPath   string             `json:"sdk"`
		APIKey    string             `json:"key,omitempty"`
		Provider  *responsesProvider `json:"responses_provider,omitempty"`
		OllamaURL string             `json:"ollama_url,omitempty"`
		Model     string             `json:"model"`
	}{in, c.SDKPath, openAIKey, provider, c.OllamaURL, c.Model})
	if err != nil {
		return Result{}, ErrConfiguration
	}
	cmd := exec.CommandContext(ctx, c.NodePath, "--input-type=module", "--eval", bridge)
	if err := ownProcessGroup(cmd); err != nil {
		return Result{}, err
	}
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = work
	cmd.Env = []string{
		"PATH=" + filepath.Dir(c.NodePath) + ":/usr/bin:/bin",
		"HOME=" + work, "TMPDIR=" + work,
		"CODEX_HOME=" + private,
	}
	if provider != nil {
		cmd.Env = append(cmd.Env, provider.EnvKey+"="+c.APIKey)
	}
	if in.MCP != nil {
		cmd.Env = append(cmd.Env, "WEKNORA_SUPPORT_URL="+in.MCP.URL, "WEKNORA_SUPPORT_TOKEN="+in.MCP.Token)
	}
	cmd.Stdin = bytes.NewReader(payload)
	var output bytes.Buffer
	cmd.Stdout = &output
	// No stderr is captured. SDK errors may contain model input or credentials.
	err = cmd.Run()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			switch exit.ExitCode() {
			case 2:
				return Result{}, ErrSDK
			case 73:
				return Result{}, ErrProviderUnavailable
			case 74:
				return Result{}, ErrProviderUsageLimit
			case 75:
				return Result{}, ErrProviderAuth
			case 76:
				return Result{}, ErrProviderRateLimit
			case 77:
				return Result{}, ErrProviderQuota
			case 78:
				return Result{}, ErrProviderHTTP503
			case 79:
				return Result{}, resultFailure("screen_shape")
			}
		}
		return Result{}, ErrTurn
	}
	return decodeResult(output.Bytes())
}

func checkInput(in Input) error {
	if in.Repair && (in.MCP != nil || in.ThreadID != "") {
		return ErrInput
	}
	if strings.TrimSpace(in.Prompt) == "" || in.ThreadID != "" && !opaqueID.MatchString(in.ThreadID) || len(in.Images) > 4 {
		return ErrInput
	}
	if ep := in.MCP; ep != nil {
		u, err := url.Parse(ep.URL)
		if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil ||
			u.RawQuery != "" || u.Fragment != "" || ep.Token == "" || strings.ContainsAny(ep.Token, " \r\n\t\x00") {
			return ErrInput
		}
	}
	for _, path := range in.Images {
		if !filepath.IsAbs(path) {
			return ErrInput
		}
		stat, err := os.Lstat(path)
		if err != nil || !stat.Mode().IsRegular() {
			return ErrInput
		}
		f, err := os.Open(path)
		if err != nil {
			return ErrInput
		}
		prefix, err := io.ReadAll(io.LimitReader(f, 512))
		f.Close()
		if err != nil {
			return ErrInput
		}
		switch http.DetectContentType(prefix) {
		case "image/png", "image/jpeg", "image/webp":
		default:
			return ErrInput
		}
	}
	return nil
}
