package aftersales

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestMonitorRowOCRHeading(t *testing.T) {
	const screen = "NSAG 管理台 一系统监控／服务监控（主机节点 A）\n服务监控页笠列表\n［代理服务］［策略服务］（无其他页签）"
	role, tabs := monitorRow(screen)
	require.Equal(t, "主机", role)
	require.Equal(t, []string{"代理服务", "策略服务"}, tabs)
	for _, bad := range []string{
		strings.Replace(screen, "页笠列表", "当前展开页笠", 1),
		strings.Replace(screen, "节点 A", "节点 A 备机", 1),
		strings.Replace(screen, "［代理服务］", "［未启用］", 1),
	} {
		_, tabs = monitorRow(bad)
		require.Empty(t, tabs)
	}
}

func TestScreenExtensionNeedsIndependentPath(t *testing.T) {
	const table = "Name\tStatus\tType\tHost / Request URL\n/css/page. CSS\t404\tstylesheet\thttps://internal.example/css/page.css"
	checked := privacy.ScreenText(confirmPanelExtensions(table))
	require.NotContains(t, checked, "internal.example")
	require.Equal(t, []assetFailure{{"/css/page.css", "404"}}, networkRows(checked))
	for _, raw := range []string{
		strings.Replace(table, "example/css", "example/other", 1),
		strings.Replace(table, "example/css/page", "example/css/Page", 1),
		strings.Replace(table, "stylesheet", "script", 1),
		strings.Replace(table, "Host / Request URL", "Other", 1),
		strings.Replace(table, "page. CSS", "page.CSS", 1),
		table + "?key=secret", table + "#fragment", table + "\tother",
	} {
		require.Equal(t, raw, confirmPanelExtensions(raw))
	}
}

func TestScreenFirstCaptionAfterBareUpload(t *testing.T) {
	const caption = "NSAG 7.0.29.2，刚才的截图是这台设备的 F12，反代静态资源加载异常，怎么排查？"
	p := modelInput{MessageRef: "current", Previous: &previousCase{Question: &codex.AnswerItem{Kind: "clarify", Field: "product"}},
		Images: []imageRef{{Number: 1, ObjectRef: "panel", MessageRef: "photo"}}, Manual: make([]manualSection, 2),
		Site: catalog.Observations{{ProductID: "nsag", Version: "7.0.29.2", ObjectRef: "panel", Source: "current"}}}
	check := func(text string) bool { return p.panelSupplement(ingress.Message{Text: text}) }
	require.True(t, check(caption))
	for _, extra := range []string{"还需要怎么配置？", "请帮忙发布。", "还请查客户端和源码。", "能转研发吗？", "能否提供操作手册？"} {
		require.False(t, check(caption+extra))
	}
	p.Site[0].ObjectRef = "other"
	require.False(t, check(caption))
	p.Site[0].ObjectRef = "panel"
	p.Previous.Original = "另一个问题"
	require.False(t, check(caption))
}

func TestNetworkRowsKeepRequestIdentity(t *testing.T) {
	const ocr = "Name\tStatus\tType\nmain.css\t404\tstylesheet\n/x/start.js\t403\tscript"
	require.Equal(t, []assetFailure{{"main.css", "404"}, {"/x/start.js", "403"}}, networkRows(ocr))
	for _, bad := range []string{
		strings.ReplaceAll(ocr, "\t", "\n"),
		strings.Repeat("x", maxScreenRunes) + "\n" + ocr,
		strings.Replace(ocr, "404", "", 1), strings.Replace(ocr, "stylesheet", "script", 1),
		strings.Replace(ocr, "start.js", "start.js?session=abc", 1),
		ocr + "\n/y/start.js\t404\tscript", ocr + "\n/download\t500\tfetch",
		ocr + "\n/y/start.js\t200\tscript",
		ocr + "\n/y/start.js?ver=7\t304\tscript",
	} {
		require.Empty(t, networkRows(bad))
	}
	p := modelInput{ScreenFocus: proxyScreenFocus, Images: []imageRef{{OCR: ocr}}}
	require.True(t, p.coversNetworkRows("main.css 返回 404，核对路径与上游实际收到的 URI。\nstart.js 返回 403，对照同次请求的访问日志确认拒绝来源。"))
	for _, draft := range []string{
		"start.js 返回 404，main.css 返回 403。查访问日志并核对 URI。",
		"start.js 返回 404，main.css 返回 404，start.js 返回 403。查访问日志并核对 URI。",
		"main.css 404，start.js 403，点击「管理发布路径」。",
		"start.js 和 main.css 一起返回了 403 和 404。",
		"domain.css 返回 404，start.js 返回 403。查访问日志并核对 URI。",
		"main.css 返回 404，/y/start.js 返回 403。查访问日志并核对 URI。",
		"main.css 404，start.js 403。在浏览器中直接查 upstream_status。查访问日志并核对 URI。",
		"main.css 返回 404，start.js 返回 403。先试改路径。",
		"main.css 返回 404，start.js 返回 403。",
	} {
		require.False(t, p.coversNetworkRows(draft), draft)
	}
}
