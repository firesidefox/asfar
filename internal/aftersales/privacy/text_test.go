package privacy_test

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/stretchr/testify/require"
)

func TestSensitiveText(t *testing.T) {
	for _, secret := range []string{
		"password: VerySecret", "密码=VerySecret", "authorization: Bearer VerySecret", "Bearer VerySecret", "access_token=VerySecret",
		"账号：VerySecret", "用户邮箱 VerySecret@example.test", "https://oapi.dingtalk.com/robot/send?access_token=VerySecret",
		"-----BEGIN PRIVATE KEY-----\nVerySecret\n-----END PRIVATE KEY-----", "-----BEGIN RSA PRIVATE KEY-----\nVerySecret",
		"{\"api_key\":\"VerySecret\"}", "Cookie: session=VerySecret", "token: \"VerySecret\"",
		"客户名：VerySecret", "用户账号=VerySecret", "设备标识=VerySecret",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.VerySecret",
	} {
		text := "NSAG 7.0.29.2 E101 13812345678 " + secret
		out := privacy.Text(text)
		require.NotContains(t, out, "VerySecret")
		require.NotContains(t, out, "13812345678")
		require.Contains(t, out, "NSAG 7.0.29.2 E101")
	}
}

func TestLabelledAddressAndFirmware(t *testing.T) {
	result := privacy.Text("源 IP: 192.168.0.22 版本 7.0.29.2，地址：10.0.0.8:8443")
	require.NotContains(t, result, "192.168.0.22")
	require.NotContains(t, result, "10.0.0.8")
	require.Contains(t, result, "版本 7.0.29.2")
}

func TestTechnicalTermsAreNotCredentialValues(t *testing.T) {
	const terms = "密码机连接失败，检查密码策略、口令登录和密钥协商。"
	require.Equal(t, terms, privacy.ManualText(terms))
	for _, input := range []string{
		"密码机口令=VerySecret", "口令登录，密码VerySecret", "密码策略\n密码:VerySecret", "密钥交换，密钥为VerySecret",
		"密码=密码机VerySecret", "密码机VerySecret", "密码机=VerySecret",
		"密钥对值=VerySecret", "**密钥对**=VerySecret", "密码机PIN: VerySecret", "密码机口令为VerySecret",
		"密钥对内容：VerySecret", "密钥对的值是 VerySecret", "密码机 PIN = VerySecret", "密钥对 **= VerySecret",
		"密码机 https://example.org/VerySecret", "密码机 sk-VerySecret000000000",
		"密钥对内容=-----BEGIN PRIVATE KEY-----\nVerySecret\n-----END PRIVATE KEY-----",
		"密码机=Bearer VerySecret", "密码设备口令: Basic VerySecret",
	} {
		require.NotContains(t, privacy.ManualText(input), "VerySecret", input)
	}
	require.NotContains(t, privacy.Text("密码机连接失败"), "密码机")
}

func TestManualDistinguishesBrowserDiagnosticsFromLongOpaqueValues(t *testing.T) {
	const code = "ERR_SSL_HANDSHAKE_NO_MATCHING_CERTIFICATE_FOUND"
	require.Equal(t, code, privacy.ManualText(code))
	for _, text := range []string{"Bearer " + code, "token=" + code, "密码：" + code, "https://example.org/" + code,
		"ERR_SSL_123456789AAAAAAAAAAAAAAAAAAAAAAAAAAA", "ERR_SSL_NO_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		require.Contains(t, privacy.ManualText(text), "【已隐藏】")
		require.NotContains(t, privacy.ManualText(text), code)
	}
}

func TestManualTerminologyInArticleTitlesAndAssignments(t *testing.T) {
	for _, term := range []string{"密码代填", "密码找回", "密码重置", "密码审计", "密码卡", "密钥用法", "密钥不落地", "密钥文件", "密码认证", "密码错误", "口令错误", "口令策略"} {
		title := "产品" + term + "操作说明"
		require.Equal(t, title, privacy.ManualText(title))
		for _, tail := range []string{"=VerySecret", "的值是 VerySecret", " PIN: VerySecret", "VerySecret", "的密码：VerySecret"} {
			require.NotContains(t, privacy.ManualText(term+tail), "VerySecret", term)
		}
	}
	const article = "网页资源自动登录与账号密码代填"
	require.Equal(t, article, privacy.ManualText(article))
	require.NotContains(t, privacy.Text(article), "密码代填")
}

func TestManualProtocolTerminology(t *testing.T) {
	for _, title := range []string{"通用密码机SSL字段", "密码机 SSL 流程", "密码机 TLS 配置"} {
		require.Equal(t, title, privacy.ManualText(title))
		require.NotEqual(t, title, privacy.Text(title))
	}
	for _, input := range []string{
		"密码机SSLVerySecret", "密码机TLSVerySecret", "密码机 SSL PIN=VerySecret",
		"密码机 TLS：VerySecret", "密码机SSL的值是 VerySecret", "密码=密码机SSLVerySecret",
	} {
		require.NotContains(t, privacy.ManualText(input), "VerySecret", input)
	}
}
