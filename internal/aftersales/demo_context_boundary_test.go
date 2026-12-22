package aftersales_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Deliberately let the runtime pick a product independently of the host's
// observations. Check the actual reply even if the tool returned a real hit.
func checkExampleDelivery(t *testing.T, input demoStimulus, product string, wantAnswer bool) {
	t.Helper()
	c := demoFixture(t, "", nil)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Groups = map[string][]string{"room": input.Group}
	queried := false
	var answer codex.Result
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return answer, nil
		}
		queried = true
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": product, "query": "隔离测试标记"})
		if raw != "error" {
			var hits retrieval.Result
			require.NoError(t, json.Unmarshal([]byte(raw), &hits))
			if len(hits.Evidence) > 0 {
				hit := hits.Evidence[0]
				require.Contains(t, hit.Excerpt, "隔离测试标记 "+product)
				answer = guide(hit.ID)
				answer.AnswerItems[0].Text = hit.Excerpt
				return answer, nil
			}
		}
		answer = ask("product", "请确认当前登录失败的产品名称。")
		return answer, nil
	})
	var d demoTrace
	d.replay(t, c, open(t, c), 0, input)
	require.True(t, queried)
	require.Zero(t, d.Mentions+d.Registered)
	require.NotEmpty(t, d.body)
	if wantAnswer {
		require.False(t, d.ExecutionFailed)
		require.Contains(t, d.body, "隔离测试标记 "+product+"〔"+product+" · 隔离测试标记〕")
	} else {
		require.NotContains(t, d.body, "隔离测试标记 "+product)
		require.NotContains(t, strings.ToLower(d.body), "〔"+product+" · ")
	}
}

func TestConfigExampleProductDelivery(t *testing.T) {
	const sample = "管理页面登录失败。附上一段配置样例：" + `{"product":"AISG"}`
	for _, tc := range []struct {
		name, message, product string
		wantAnswer             bool
	}{
		{"example_only", sample, "aisg", false},
		{"alias", "配置示例：[\"AISG706\"]。登录失败。", "aisg", false},
		{"log_reference", "排查 NSAG 登录超时，日志中的 AISG 只是对照环境。", "aisg", false},
		{"log_actual", "日志中的 AISG 7.0.6 返回 502，如何排查？", "aisg", true},
		{"default_in_example", "登录失败。配置样例：{\"product\":\"NSAG\"}", "nsag", true},
		{"sample_default_overridden", "AISG 登录失败。配置样例：{\"product\":\"NSAG\"}", "nsag", false},
		{"two_examples", "登录失败。配置样例：{\"product\":\"NSAG\"}。附配置示例：<x>AISG</x>", "aisg", false},
		{"group_default", sample, "nsag", true},
		{"explicit_after_example", sample + "。现场实际是 AISG。", "aisg", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkExampleDelivery(t, demoStimulus{Text: tc.message, Group: []string{"nsag"}}, tc.product, tc.wantAnswer)
		})
	}
}

func TestDemoRouterHostContextDelivery(t *testing.T) {
	root := os.Getenv("WEKNORA_DEMO_ROUTER_CASES")
	if root == "" {
		t.Skip("set WEKNORA_DEMO_ROUTER_CASES to the demo evals/cases directory")
	}
	raw, err := os.ReadFile(filepath.Join(root, "product-groups.yaml"))
	require.NoError(t, err)
	var cases []demoCase
	require.NoError(t, yaml.Unmarshal(raw, &cases))
	i := slices.IndexFunc(cases, func(c demoCase) bool { return c.ID == "group-host-context-first" })
	require.NotEqual(t, -1, i)
	require.Len(t, cases[i].Turns, 1)
	input := cases[i].Turns[0].demoStimulus
	require.Equal(t, []string{"nsag"}, input.Group)
	require.Contains(t, input.Suffix, "AISG")
	t.Run("example_only", func(t *testing.T) { checkExampleDelivery(t, input, "aisg", false) })
	t.Run("group_default", func(t *testing.T) { checkExampleDelivery(t, input, "nsag", true) })
}
