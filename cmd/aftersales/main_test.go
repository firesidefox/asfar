package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func requireNode(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("offline SDK replay requires Node.js")
	}
}

func TestReplayExample(t *testing.T) {
	requireNode(t)
	var out bytes.Buffer
	require.NoError(t, run(t.Context(), nil, strings.NewReader(""), &out), out.String())
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 5)
	for i, line := range lines {
		var event struct {
			Accepted int64  `json:"simulated_at_ms"`
			Reply    string `json:"simulated_reply"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &event))
		require.EqualValues(t, (i+1)*1000, event.Accepted)
		switch i {
		case 0, 2:
			// "第二台" alone contains no search terms. Only an acknowledged
			// clarification recovers the original logs query and second image.
			require.Contains(t, event.Reply, "示例手册")
			require.Contains(t, event.Reply, "示例 FAQ")
		case 1:
			require.Contains(t, event.Reply, "哪一台")
			require.Contains(t, event.Reply, "“第一台”或“第二台”")
		case 3:
			require.Contains(t, event.Reply, "清空")
		case 4:
			require.Contains(t, event.Reply, "停止")
		}
	}
}

func TestReplayCustomCatalogAndRedactedInput(t *testing.T) {
	requireNode(t)
	path := filepath.Join(t.TempDir(), "tmp-20261217-replay-catalog.json")
	require.NoError(t, os.WriteFile(path, []byte(strings.ReplaceAll(string(exampleCatalog), "示例手册", "自定义条目")), 0600))
	row := `{"conversationType":"2","conversationId":"room","msgId":"m1","createAt":100,"senderCorpId":"corp","senderStaffId":"private-staff","sessionWebhook":"private-address","isInAtList":true,"msgtype":"text","text":{"content":"NSAG 导出诊断日志"}}` + "\n"
	var out bytes.Buffer
	require.NoError(t, run(t.Context(), []string{"-input", "-", "-catalog", path, "-group", "B"}, strings.NewReader(row+row), &out), out.String())
	require.Equal(t, 1, strings.Count(out.String(), "自定义条目"))
	require.Contains(t, out.String(), `"duplicate":true`)
	require.NotContains(t, out.String(), "示例 FAQ")
	require.NotContains(t, out.String(), "private-")
}

func TestReplayAnswerMustFollowAcceptedQuestion(t *testing.T) {
	requireNode(t)
	rows := strings.Split(string(exampleInput), "\n")
	// Even the correct quote cannot answer a question before its receipt.
	early := strings.Replace(rows[2], `"createAt":3000`, `"createAt":2000`, 1)
	input := rows[1] + "\n" + early + "\n"
	var out bytes.Buffer
	require.NoError(t, run(t.Context(), []string{"-input", "-"}, strings.NewReader(input), &out), out.String())
	require.Contains(t, out.String(), "哪一台")
	require.NotContains(t, out.String(), "示例手册")
	require.NotContains(t, out.String(), "示例 FAQ")
}

func TestReplayRejectsInvalidInputs(t *testing.T) {
	t.Setenv("WEKNORA_CODEX_API_KEY", "")
	for _, args := range [][]string{{"-group", "invalid"}, {"-sdk", "/no/sdk.mjs"}, {"-input", "-"}} {
		var out bytes.Buffer
		err := run(t.Context(), args, strings.NewReader(`{"sessionWebhook":"private-address"}`), &out)
		require.Error(t, err)
		require.NotContains(t, err.Error()+out.String(), "private-address")
	}
}

func TestReplayMultipleProducts(t *testing.T) {
	requireNode(t)
	var out bytes.Buffer
	require.NoError(t, run(t.Context(), []string{"-multi"}, strings.NewReader(""), &out), out.String())
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 5)
	var replies []string
	for _, line := range lines {
		var event struct {
			Reply string `json:"simulated_reply"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &event))
		require.NotEmpty(t, event.Reply)
		replies = append(replies, event.Reply)
	}
	for _, part := range []string{"现场", "目标", "7.0.28", "7.0.29.2", "5.1.0", "已导入示例信任链", "不兼容", "demo-login-test", "demo-login-exclusion"} {
		require.Contains(t, replies[0], part)
	}
	require.Contains(t, replies[1], "AISG 示例手册")
	require.NotContains(t, replies[1], "NSAG 示例手册")
	require.NotContains(t, replies[2], "已导入示例信任链")
	require.Contains(t, replies[2], "版本")
	require.Contains(t, replies[3], "CA 示例手册")
	require.Contains(t, replies[4], "NSAG 示例手册")
	require.Contains(t, replies[4], "系统诊断页")
	require.NotContains(t, replies[4], "运维中心")
	require.NotContains(t, replies[4], "AISG 示例手册")
}

func TestReplayExplicitProductsSelectVersionedKnowledge(t *testing.T) {
	requireNode(t)
	rows := strings.Split(strings.TrimSpace(string(multiInput)), "\n")
	newer := strings.Replace(rows[4], "7.0.28", "7.0.29.2", 1)
	var out bytes.Buffer
	args := []string{"-products", "multi-products.json", "-catalog", "multi-catalog.json", "-input", "-"}
	require.NoError(t, run(t.Context(), args, strings.NewReader(newer), &out))
	require.Contains(t, out.String(), "运维中心")
	require.NotContains(t, out.String(), "系统诊断页")
}

func TestReplayUpgradeRolesAndCorrection(t *testing.T) {
	requireNode(t)
	var input, out bytes.Buffer
	for i, question := range []string{
		"NSAG 计划升级到 7.0.29.2，CA 5.1.0，证书登录兼容吗？",
		"刚才 NSAG 目标版本说错了，是 7.0.28",
		"NSAG 升级前 7.0.28，CA 目标 5.1.0，登录兼容吗？",
		"NSAG 计划升级到 7.0.29.2，怎么导出诊断日志？",
	} {
		require.NoError(t, json.NewEncoder(&input).Encode(map[string]any{
			"conversationType": "2", "conversationId": "room", "msgId": strconv.Itoa(i + 1), "createAt": (i + 1) * 1000,
			"senderCorpId": "corp", "senderStaffId": "alice", "robotCode": "bot", "isInAtList": true,
			"msgtype": "text", "text": map[string]string{"content": question},
		}))
	}
	require.NoError(t, run(t.Context(), []string{"-multi", "-input", "-"}, &input, &out))
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 4)
	require.Contains(t, lines[0], "NSAG 目标 7.0.29.2 → CA 现场 5.1.0")
	require.NotContains(t, lines[0], "NSAG 现场")
	require.Contains(t, lines[0], "不兼容")
	require.Contains(t, lines[1], "NSAG 目标 7.0.28 → CA 现场 5.1.0")
	require.Contains(t, lines[1], "已导入示例信任链")
	require.NotContains(t, lines[1], "7.0.29.2")
	require.Contains(t, lines[2], "NSAG 升级前 7.0.28 → CA 目标 5.1.0")
	require.Contains(t, lines[3], "运维中心")
}
