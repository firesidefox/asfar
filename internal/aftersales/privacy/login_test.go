package privacy_test

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/stretchr/testify/require"
)

func TestManualLoginImageAfterForgotPasswordHeading(t *testing.T) {
	const article = "1. 入口-忘记密码\n\n    ![管理系统_口令登录](uploads/管理系统_口令登录.png)"
	require.Equal(t, article, privacy.RepositoryText(article))
	for _, suffix := range []string{"\nVerySecret", "=VerySecret", "\n![入口](https://example.org/VerySecret)", "\n![入口](uploads/口令登录.png?key=VerySecret)"} {
		require.NotContains(t, privacy.RepositoryText("忘记密码"+suffix), "VerySecret")
	}
}

func TestPublishedLoginTermsAndAssignments(t *testing.T) {
	for _, term := range []string{
		"管理员登录方式（口令 vs UKey 证书）",
		"账号密码登录走 HTTPS 反代",
		"密码登录步骤",
		"管理员密码登录\n\n- 操作步骤",
		"| 管理员密码登录 | 登录页 |",
		"密码/UKey/SSO 登录并核对权限",
		"密码/证书/外部 SSO 认证",
		"密码与证书均关，未开密码且已绑证书禁密码登录。",
		"取消口令登录恢复",
		"口令认证插件的字段字典",
		"口令与证书并存",
	} {
		published := privacy.RepositoryText(term)
		require.Equal(t, term, published)
		require.Equal(t, term, privacy.LoginText(privacy.LoginText(published)))
		require.NotEqual(t, term, privacy.Text(term))
	}
	for _, text := range []string{
		"密码登录=VerySecret", "密码登录的值是 VerySecret", "**密码登录**=VerySecret",
		"密码登录VerySecret", "密码登录-VerySecret", "密码登录_VerySecret", "口令认证 VerySecret",
		"口令登录：Bearer VerySecret", "口令 vs UKey=VerySecret", "密码/证书/SSO: VerySecret",
		"密码登录内容=-----BEGIN PRIVATE KEY-----\nVerySecret\n-----END PRIVATE KEY-----",
		"token=VerySecret，密码登录步骤", "用口令登录，账号密码为VerySecret",
		"密码登录的密码：VerySecret", "密码=密码登录VerySecret", "口令 vs UKeyVerySecret=VerySecret",
		"密码登录步骤，密码VerySecret", "密码登录步骤，https://example.org/VerySecret",
		"口令 vs UKey 证书，Cookie: id=VerySecret", "密码=VerySecret\uE000",
	} {
		require.NotContains(t, privacy.RepositoryText(text), "VerySecret", text)
		require.NotContains(t, privacy.LoginText(text), "VerySecret", text)
	}
	require.NotContains(t, privacy.LoginText("口令 vs UKeyExtra"), "口令 vs UKey")
	require.NotContains(t, privacy.LoginText("密码机连接失败"), "密码机")
}
