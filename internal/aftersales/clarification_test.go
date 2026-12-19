package aftersales_test

import (
	"context"
	"strings"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestClarificationBeforePublishingAsksForAccessScope(t *testing.T) {
	const first = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const scope = "外地临时维护本机管理台，用 UKey 登录。"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if strings.Contains(in.Prompt, scope) {
			require.Contains(t, in.Prompt, `"previous_case"`)
			require.Contains(t, in.Prompt, first)
			require.NotContains(t, in.Prompt, "点击发布")
			return ask("purpose", "请确认 UKey 是在握手选证书，还是在登录页签名？"), nil
		}
		return ask("purpose", "点击发布，然后告诉我页面提示。"), nil
	})
	s := open(t, c)
	receive(t, s, message("ask", "one", first, 900))
	process(t, s)
	d := deliver(t, s, "sent")
	require.NotContains(t, d.Text, "截图")
	require.NotContains(t, d.Text, "点击发布")
	require.Contains(t, d.Text, "用途")
	require.Contains(t, d.Text, "本机还是另一台")
	require.Contains(t, d.Text, "UKey")
	receive(t, s, message("reply", "one", scope, 1001))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "握手")
}

func TestClarificationAfterFailedTurnDoesNotInventUpgradeMenu(t *testing.T) {
	const first = "我用系统管理员登录后没看到“网络诊断”，它在什么位置？"
	const display = "右上角显示的是 7.0。"
	const draft = "右上角只显示主次版本「7.0」，这还不足以确认该设备完整的安装版本，不能据此判断菜单入口或功能是否适用。请用系统管理员 sys 进入「系统配置 → 系统升级 → 升级历史」，将最近一次成功记录中的「升级后的版本」完整回传（例如 7.0.x.x）。若使用的是 7.0.21.x 这类旧版本，该入口在「系统维护 → 系统升级」页内也有「升级历史」。"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var rejected bool
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "clarification" && d.Outcome == "instruction" {
			rejected = true
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		require.NotContains(t, in.Prompt, `"previous_case"`)
		if strings.Contains(in.Prompt, first) {
			return codex.Result{}, codex.ErrTurn
		}
		require.NotContains(t, in.Prompt, "网络诊断")
		require.NotContains(t, in.Prompt, "升级历史")
		if strings.Contains(in.Prompt, display) {
			return ask("version", draft), nil
		}
		return ask("fault_time", "故障发生在什么时间？"), nil
	})
	s := open(t, c)
	receive(t, s, message("failed", "one", first, 900))
	taken, err := s.Process(context.Background())
	require.True(t, taken)
	require.ErrorIs(t, err, codex.ErrTurn)
	deliver(t, s, "sent")
	for _, user := range []string{"one", "fresh"} {
		rejected = false
		receive(t, s, message("display-"+user, user, display, 1100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.NotContains(t, d.Text, "升级历史")
		require.NotContains(t, d.Text, "菜单")
		require.Contains(t, d.Text, "问题")
		require.True(t, rejected)
		receive(t, s, message("next-"+user, user, "7.0.29.2", 1200))
		process(t, s)
		deliver(t, s, "sent")
	}
}

func TestClarificationAsksOnlyForMissingObservations(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	var draft codex.Result
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) { return draft, nil })
	s := open(t, c)
	const menu = "我用系统管理员登录后没看到诊断入口。"
	const known = "后台输出里 upgradeVersion 是 7.0.29.2。我确认登录的是 sys，展开“网络配置”后还是没看到网络诊断。"
	for _, tc := range []struct {
		name, message, field, question, want string
	}{
		{"menu", menu, "version", "请进入「系统升级」查看最近的版本号。", "完整版本"},
		{"short-label", menu, "affected_object", "点击「高级」后看到了什么？", "截图"},
		{"location", menu, "affected_object", "在「设置」里的「高级」选项卡能看到吗？", "截图"},
		{"path", menu, "affected_object", "请查看系统配置 > 系统升级 > 升级历史。", "截图"},
		{"command", menu, "affected_object", "请执行 ip route 并把结果发来。", "截图"},
		{"shell", menu, "affected_object", "请回传 `docker ps` 的输出。", "截图"},
		{"configuration", menu, "affected_object", "请把 Host 字段改为原始值后重试。", "截图"},
		{"assignment", menu, "affected_object", "networkDiagnosis=true 后试一下？", "截图"},
		{"action", menu, "affected_object", "请将开关关闭并重启服务后回传截图。", "截图"},
		{"bare-action", menu, "affected_object", "关闭登录开关后试一下。", "截图"},
		{"bare-restart", menu, "affected_object", "重启服务看看是否恢复？", "截图"},
		{"code", menu, "affected_object", "请尝试 `reboot` 后反馈结果。", "截图"},
		{"known-login", known, "affected_object", "请确认登录身份是不是 sys？", "截图"},
		{"known-login-name", known, "affected_object", "请问您是用 sys 登录的吗？", "截图"},
		{"login-ukey", "我用 UKey 登录后看不到诊断入口。", "affected_object", "请问您是用 sys 登录的吗？", ""},
		{"login-client", "用 OneConnect 登录后看不到诊断入口。", "affected_object", "请确认登录身份是不是 sys？", ""},
		{"login-role", menu, "affected_object", "请问登录身份是什么？", "截图"},
		{"login-as-role", "以系统管理员身份登录后看不到诊断入口。", "affected_object", "请问登录身份是什么？", "截图"},
		{"login-user", "我用 sys 登录后看不到诊断入口。", "affected_object", "请问您是用 sys 登录的吗？", "截图"},
		{"login-account", "用 operator01 账号登录后看不到诊断入口。", "affected_object", "请确认登录身份是不是 sys？", "截图"},
		{"known-version", known, "version", "请确认设备的完整版本号。", "截图"},
		{"denial", "NSAG 管理台 XHR 请求返回了 403。", "fault_time", "说明是后端接口拒绝，几点出现的？", "发生时间"},
		{"denial-screen", "NSAG 管理台页面报错：403。", "affected_object", "说明是账号没有权限，麻烦发张截图。", "脱敏"},
		{"denial-check", "NSAG 管理台 XHR 请求返回了 403。", "fault_time", "还不能确定是后端接口拒绝，几点出现的？", ""},
		{"known-both", "NSAG 7.0.29.2 登录的是 sys，没看到菜单", "version", "请用 sys 进入系统配置确认版本。", "截图"},
		{"version", menu, "version", "请补充最近一次成功升级记录里的完整版本号。", ""},
		{"evidence", known, "affected_object", "请发当前页面的脱敏截图和原始报错。", ""},
		{"version-evidence", known, "affected_object", "请提供包含版本号的原始截图。", ""},
		{"login-result", known, "affected_object", "目前登录是否仍然报错？", ""},
		{"choice", known, "affected_object", "请确认是图一还是图二？", ""},
		{"progress", known, "affected_object", "目前是已保存还是已发布？", ""},
		{"both", known, "affected_object", "目前是否已保存并发布？", ""},
		{"click-result", known, "affected_object", "点击保存后提示什么错误？", ""},
		{"save-result", known, "affected_object", "保存后是否有报错？", ""},
		{"switch", known, "affected_object", "当前开关是否已开启？", ""},
		{"other-product", "NSAG 7.0.29.2 如何配置证书？", "version", "请补充 CA 的当前版本号。", ""},
		{"partial", "NSAG 7.0 怎么处理？", "version", "请补充安装的完整版本号。", ""},
		{"target", "NSAG 7.0.29.2 如何升级？", "version", "计划升级到的目标版本是多少？", ""},
		{"peer", "NSAG 主机 7.0.29.2", "version", "备机是什么版本？", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft = ask(tc.field, tc.question)
			receive(t, s, message(tc.name, tc.name, tc.message, 900))
			process(t, s)
			d := deliver(t, s, "sent")
			if tc.want == "" {
				require.Equal(t, tc.question, d.Text)
			} else {
				require.NotContains(t, d.Text, tc.question)
				require.Contains(t, d.Text, tc.want)
				require.NotContains(t, d.Text, "sys")
			}
		})
	}
}

func TestClarificationResumeContainsOnlyDeliveredQuestion(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	const question = "NSAG 找不到诊断入口。"
	var follow codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if strings.Contains(in.Prompt, "7.0.29.2") {
			follow = in
			return ask("fault_time", "何时发生？"), nil
		}
		return ask("version", "请进入系统设置 → 升级历史，回传完整版本。"), nil
	})
	s := open(t, c)
	receive(t, s, message("q", "one", question, 900))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Contains(t, d.Text, "完整版本")
	require.NotContains(t, d.Text, "升级历史")
	receive(t, s, message("a", "one", "7.0.29.2", 1100))
	process(t, s)
	deliver(t, s, "sent")
	require.Empty(t, follow.ThreadID)
	require.Contains(t, follow.Prompt, `"previous_case"`)
	require.Contains(t, follow.Prompt, question)
	require.Contains(t, follow.Prompt, d.Text)
	require.NotContains(t, follow.Prompt, "升级历史")
}
