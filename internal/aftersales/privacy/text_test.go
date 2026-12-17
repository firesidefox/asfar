package privacy_test

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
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
