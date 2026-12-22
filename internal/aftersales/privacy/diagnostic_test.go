package privacy_test

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticWholeNameAndDeviceValues(t *testing.T) {
	const code = "ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS"
	const note = "核对密码机配置、密钥不落地。浏览器报 `" + code + "`。"
	require.NotEqual(t, note, privacy.Text(note))
	for _, clean := range []func(string) string{privacy.ManualText, privacy.RepositoryText, privacy.ScreenText, privacy.PublishedText, privacy.ProblemText} {
		require.Equal(t, note, clean(clean(note)))
		const certificate = "核对密码机 PFX 材料、密码机 Index 模式和密钥不落地 SM2 双证。"
		require.Equal(t, certificate, clean(certificate))
		const query = "密码机无法连接，密码机配置是否正确？核对“密码机是否配置”。密钥不落地方案。"
		require.Equal(t, query, clean(query))
		const issue = "密码机异常：" + code + "。密码机是否连接正常？"
		require.Equal(t, issue, clean(issue))
		for _, secret := range []string{
			"ERR_SSL_" + strings.Repeat("ABCD_", 7) + "XYZ", code + "-DemoValue", "prefix-" + code, code + "_DemoValue",
			"Bearer " + code, "token=" + code, "密码：" + code, "Authorization: " + code, "https://example.test/" + code,
			"密码机-DemoValue", "密码机_DemoValue", "密码机 SSLSuffix", "`密码机` = DemoValue",
			"密码机的 PIN = DemoValue", "密钥不落地：DemoValue", "密码机配置=DemoValue", "密码机异常DemoValue",
			"密码机 PFX=DemoValue", "密码机 Index-DemoValue", "密钥不落地 SM2_DemoValue",
			"密码机的管理员PIN=DemoValue", "密码机配置值=DemoValue", "密码机的管理员 PIN 为 DemoValue", "密码机配置项 token = DemoValue",
			"密码机（PIN）=DemoValue", "密码机【管理员PIN】：DemoValue", "密码机（PIN）为DemoValue", "密码机配置是DemoValue",
			"密码机是否需要管理员 PIN 为 DemoValue",
		} {
			got := clean(secret)
			require.NotContains(t, got, code, secret)
			require.NotContains(t, got, "DemoValue", secret)
			require.NotContains(t, got, "SSLSuffix", secret)
			require.Contains(t, got, "【已隐藏】", secret)
		}
	}
}

func TestPublishedDeviceLinkLabel(t *testing.T) {
	const label = "先解释[内置密码卡与外接密码机的默认边界](guide.md)，再核对密码机配置。"
	require.Equal(t, label, privacy.PublishedText(privacy.RepositoryText(label)))
	require.NotContains(t, privacy.PublishedText("内置密码卡与外接密码机 PIN=DemoValue"), "DemoValue")
	require.NotContains(t, privacy.PublishedText("密码卡=DemoValue"), "DemoValue")
}

func TestManualDeviceLogLabelDoesNotAllowValues(t *testing.T) {
	const label = "密码机诊断日志"
	for _, input := range []string{
		"密码机密钥：DemoValue", "密码机密钥 DemoValue", "密码：机诊断日志DemoValue", "密码：机DemoValue",
		"密码机密钥 @DemoValue", "密码机密钥 \"a DemoValue\"", "密码机密钥\nDemoValue",
		label + "DemoValue", label + "_DemoValue", label + "：DemoValue", label + "是DemoValue",
		label + " DemoValue", label + " PIN = DemoValue", label + "密钥为DemoValue",
	} {
		require.NotContains(t, privacy.ManualText(input), "DemoValue", input)
	}
	require.Equal(t, label, privacy.ManualText(label))
	require.Equal(t, "请核对"+label+"。", privacy.ManualText("请核对"+label+"。"))
	require.NotContains(t, privacy.ManualText("密码机密钥"), "密码机密钥")
	require.NotContains(t, privacy.ManualText("密码：机诊断日志"), "机诊断日志")
	require.NotContains(t, privacy.Text(label), label)
}
