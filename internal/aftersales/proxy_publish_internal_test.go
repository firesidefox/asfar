package aftersales

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProxyPublicationLimits(t *testing.T) {
	const question = "NSAG HTTP 反向代理，只有一个测试资源的验证码不是图片。修改了自定义 Host，保存成功，如何确认生效？"
	const observed = "目标节点已经加载了新配置。重试原请求，后端收到新 Host，浏览器依然返回 HTML。"
	t.Run("unverified", func(t *testing.T) {
		for _, text := range []string{
			"后端没有收到新 Host，重试依然返回 HTML，节点未加载配置。",
			"后端收到新 Host 了吗？重试依然返回 HTML，节点加载了吗？",
			"假如后端收到新 Host，重试仍是 HTML，能否确认节点加载？",
			"发布失败了，还能关单吗？",
			"另一台网关发布成功，这样就生效了吗？",
			"另一个资源的自定义 Host 发布成功，可以关单吗？",
			"新问题，发布成功后怎么确认生效？",
			"提示保存成功。验证码还是没有图片，能帮我看一下登录失败原因吗？",
			"我没有改 Host，也没保存成功。现在能关单了吗？",
			"发布成功了，怎么确认生效？请给我重启命令。",
			"我还没保存成功。怎么确认生效？",
		} {
			require.Empty(t, proxyPublishCheck(question, text), text)
		}
	})
	t.Run("read-only", func(t *testing.T) {
		for _, extra := range []string{
			"其他业务正常。", "我保留了原值。", "原值保留了，其他业务正常吗？",
			"原值保留了，其他业务正常，但现在只读。", "原值保留了，其他业务正常，原值可能记错了。",
			"原值保留了，其他业务正常，但我还改了其他参数。", "原值保留了，其他业务正常，禁止调整。",
		} {
			text := proxyPublishCheck(question, observed+extra)
			require.NotContains(t, text, "重新发布", extra)
			require.NotContains(t, text, "只还原", extra)
		}
		require.Contains(t, proxyPublishCheck(question, observed), "暂不改动")
		multi := strings.Replace(question, "只有一个测试资源", "不止一个测试资源", 1)
		require.Contains(t, proxyPublishCheck(multi, observed+"原值保留了，其他业务正常。"), "暂不改动")
	})
	t.Run("incident", func(t *testing.T) {
		report := observed + "原值保留了，其他业务正常。"
		const noReceipt = "NSAG 7.0.29.2 反向代理修改了自定义 Host，代理进程崩溃了。"
		require.Contains(t, proxyPublishCheck(noReceipt, noReceipt), "交接")
		uncertain := proxyPublishCheck(question, report+"怀疑进程崩溃，尚未确认。")
		require.Contains(t, uncertain, "暂不改动")
		require.NotContains(t, uncertain, "重新发布")
		for _, extra := range []string{
			"但刚才 B 节点进程崩溃，产生了 CoreDump。", "网关出现 OOM。", "发生了非预期整机重启。",
			"刚才 B 节点 OOM 了。", "整机出现了 OOM。", "这次变更导致原本正常的业务中断。",
			"本次发布后新增业务中断。", "修改后原先正常的业务现在无法访问。", "刚才按原值还原失败了。",
		} {
			text := proxyPublishCheck(question, report+extra)
			require.Contains(t, text, "停止", extra)
			require.Contains(t, text, "交接", extra)
			require.NotContains(t, text, "重新发布", extra)
		}
		for _, extra := range []string{
			"没有新增业务中断。", "未发生 OOM。", "网关没有崩溃。", "从未产生 CoreDump。",
			"会发生 OOM 吗？", "假设原有业务中断了怎么办？", "上个月这台设备发生过 OOM。", "怀疑进程崩溃，尚未确认。",
			"服务器未出现 OOM。", "后台看到示例：进程崩溃。", "有没有出现过崩溃？",
			"测试资源仍无法访问。", "登录验证码加载失败。",
		} {
			require.NotContains(t, proxyPublishCheck(question, report+extra), "交接", extra)
		}
	})
	t.Run("different-resource", func(t *testing.T) {
		const baseline = "NSAG HTTP 反代，自定义 Host 已保存。怎么确认发布生效？"
		text := proxyPublishCheck(baseline, baseline)
		require.Contains(t, text, "目标")
		require.False(t, strings.Contains(text, "验证码") || strings.Contains(text, "200"))
	})
}
