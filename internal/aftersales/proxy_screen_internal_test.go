package aftersales

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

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
