package aftersales

import "testing"

func TestVerifiedMenuSentence(t *testing.T) {
	const draft = "系统管理员的标准入口是网络配置→网络诊断"
	const source = "系统管理员进入「网络配置 → 网络诊断」核对诊断日志。"
	for _, tc := range []struct {
		name, part, passage string
		want                bool
	}{
		{"role", draft, source, true},
		{"table", draft, "| 2 | `networkDiagnosis` | 启用网络诊断工具 | `true` | `sys`「网络配置 → 网络诊断」（`/network/debug`）及资源发布诊断入口 | 共有 |", true},
		{"ascii-arrow", "标准入口为网络配置→网络诊断", "标准入口为“网络配置 -> 网络诊断”。", true},
		{"three-level", "菜单路径是配置→服务→日志", "「配置 → 服务 → 日志」", true},
		{"wrong-role", draft, "安全管理员进入「网络配置 → 网络诊断」。", false},
		{"unquoted", draft, "系统管理员进入网络配置 → 网络诊断。", false},
		{"partial-quotes", draft, "系统管理员进入「网络配置」→「网络诊断」。", false},
		{"missing-level", draft, "系统管理员进入「网络配置 → 诊断工具 → 网络诊断」。", false},
		{"extra-level", draft + "→数据包捕获", source, false},
		{"reversed", "系统管理员的标准入口是网络诊断→网络配置", source, false},
		{"vague", "大概是网络配置→网络诊断", source, false},
		{"negative-draft", "标准入口不是网络配置→网络诊断", source, false},
		{"negative-source", draft, "系统管理员不能进入「网络配置 → 网络诊断」。", false},
		{"negative-after", draft, "系统管理员的标准入口是「网络配置 → 网络诊断」的说法不正确。", false},
		{"conditional", draft, "仅调试模式下，系统管理员进入「网络配置 → 网络诊断」。", false},
		{"negative-table", draft, "| 没有权限 | sys「网络配置 → 网络诊断」 |", false},
		{"split-table", draft, "| 系统管理 → | sys「网络配置 → 网络诊断」 |", false},
		{"mismatched-quotes", draft, "系统管理员进入「网络配置 → 网络诊断”。", false},
		{"not-a-path", "标准入口是网络诊断", "「网络诊断」", false},
		{"extra-instruction", draft + "然后重启", source, false},
		{"quoted-suffix", "入口是配置→日志", "「系统 → 配置 → 日志」", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := verifiedMenuSentence(tc.part, []string{tc.passage}); got != tc.want {
				t.Fatalf("verifiedMenuSentence(%q) = %v, want %v", tc.part, got, tc.want)
			}
		})
	}
	if verifiedMenuSentence(draft, []string{"系统管理员进入「网络配置 →", " 网络诊断」。"}) {
		t.Fatal("must not assemble a path across passages")
	}
	if verifiedMenuSentence(draft, []string{source, "系统管理员不能进入「网络配置 → 网络诊断」。"}) {
		t.Fatal("must not ignore a contradictory passage")
	}
	for _, child := range []string{"管理台「网络配置 → 网络诊断 → 数据包捕获」须核对版本。", "查看“网络配置 -> 网络诊断 -> 工具 -> 日志”。"} {
		if verifiedMenuPath("网络配置→网络诊断", true, []string{child}, true) ||
			!verifiedMenuPath("网络配置→网络诊断", true, []string{source, child}, true) {
			t.Fatal("a quoted descendant must neither prove nor contradict a verified parent")
		}
	}
	for _, conflict := range []string{
		"仅支持「网络配置 → 网络诊断 → 数据包捕获」。",
		"「网络配置 → 网络诊断 → 数据包捕获」替代「网络配置 → 网络诊断」。",
		"「网络配置 → 网络诊断 → 日志”",
	} {
		if verifiedMenuSentence(draft, []string{source, conflict}) {
			t.Fatalf("must not ignore ambiguous evidence %q", conflict)
		}
	}
}
