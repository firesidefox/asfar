package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

const requestList = "Network\nName\tStatus\tType\nindex.html\t200\tdocument\n/icons/base.css\t404\tstylesheet\n/v2/app-7.js\t403\tscript"

func TestPublishedNSAGTranscribedPanel(t *testing.T) {
	pilot := publishedPilot(t)
	const panel = `[{"kind":"network_panel","network_panel":{"image_no":1,"rows":[{"name":"index.html","status":200,"type":"document"},{"name":"main-1.js","status":403,"type":"script"},{"name":"style-a.css","status":404,"type":"stylesheet"}]}}]`
	for _, tc := range []struct{ name, payload string }{
		{"verified", panel},
		{"shape_failure", ""},
		{"transcription_timeout", ""},
		{"unclear", `[{"kind":"clarify","field":"screenshot","question":"已确认反代路径错误。请提供本页截图。"}]`},
		{"wrong_image", strings.Replace(panel, `"image_no":1`, `"image_no":2`, 1)},
		{"duplicate", strings.Replace(panel, "index.html", "main-1.js", 1)},
		{"query", strings.Replace(panel, "style-a.css", "style-a.css?key=value", 1)},
		{"wrong_type", strings.Replace(panel, "script", "stylesheet", 1)},
		{"unrelated", panel},
		{"ocr_only", panel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pilot(t)
			c.Image = func(_ context.Context, id string) ([]byte, error) { return pngData(t, id[0]), nil }
			if tc.name == "ocr_only" {
				c.ImageOCR = func(context.Context, []byte) (string, error) { return requestList, nil }
			}
			var checked []string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "proxy_screen_check" {
					checked = append(checked, d.Outcome)
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if tc.payload == "" {
					require.False(t, in.Repair, "a generic answer repair cannot verify a missing transcription")
					require.Nil(t, in.MCP)
					if tc.name == "transcription_timeout" {
						return codex.Result{}, context.DeadlineExceeded
					}
					return codex.Result{}, codex.ErrResult
				}
				if tc.name != "unrelated" {
					require.True(t, strings.Contains(in.Prompt, `"screen_review_only":true`))
					require.True(t, strings.Contains(in.Prompt, "upstream_status"))
					require.Nil(t, in.MCP)
				}
				r := ask("product", "unused")
				r.AnswerItems = nil
				require.NoError(t, json.Unmarshal([]byte(tc.payload), &r.AnswerItems))
				return r, nil
			})
			s := open(t, c)
			caption := "NSAG 7.0.29.2 反代静态资源缺失，F12 如图，如何排查？"
			if tc.name != "unrelated" {
				receive(t, s, message("first", "alice", "NSAG 7.0.29.2 反向代理页面样式和脚本加载不出来，F12 里要截什么给你看？", c.Clock().UnixMilli()+1))
				process(t, s)
				require.Contains(t, deliver(t, s, "sent").Text, "状态码")
				caption = "同一台设备，补发截图。"
			}
			m := message("panel", "alice", caption, c.Clock().UnixMilli()+1)
			m.Images = []ingress.Image{{Code: "a", Number: 1}}
			receive(t, s, m)
			ok, err := s.Process(context.Background())
			require.True(t, ok)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			if tc.name == "unclear" || tc.payload == "" {
				switch tc.name {
				case "transcription_timeout":
					require.ErrorIs(t, err, context.DeadlineExceeded)
				case "shape_failure":
					require.ErrorIs(t, err, codex.ErrResult)
				default:
					require.NoError(t, err)
				}
				require.NotContains(t, d.Text, "已确认")
				require.NotContains(t, d.Text, "稍后重试")
				require.Contains(t, d.Text, "文件名、状态码和类型")
				require.Contains(t, d.Text, "去掉查询参数")
				require.Empty(t, checked)
				return
			}
			if tc.name != "verified" {
				require.Error(t, err)
				require.NotContains(t, checked, "accepted")
				require.NotContains(t, d.Text, "main-1.js")
				return
			}
			require.NoError(t, err)
			require.True(t, d.Composed, d.Text)
			require.Equal(t, []string{"accepted"}, checked)
			for _, term := range []string{"初步识别", "main-1.js 返回 403", "单看状态码还不能确定", "style-a.css 返回 404", "URI 与 Host", "upstream_status"} {
				require.Contains(t, d.Text, term)
			}
		})
	}
}

func TestProxyScreenBarePanelNeedsAnOwner(t *testing.T) {
	for _, tc := range []struct {
		name, ocr, caption string
		intake             bool
	}{
		{"bare", requestList, "", true},
		{"incident", requestList, "生产业务已中断", false},
		{"product", "NSAG 7.0.29.2\n" + requestList, "", false},
		{"unstructured", "样式加载失败 403", "", false},
		{"pair", "主机和备机\n" + requestList, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			c.Image = func(context.Context, string) ([]byte, error) { return pngData(t, 64), nil }
			c.ImageOCR = func(context.Context, []byte) (string, error) { return tc.ocr, nil }
			calls := 0
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.Equal(t, tc.intake, strings.Contains(in.Prompt, `"screen_intake":true`))
				require.Equal(t, tc.intake, in.MCP == nil)
				return ask("product", "请确认产品及版本。"), nil
			})
			s := open(t, c)
			m := message("panel", "me", tc.caption, 1000)
			m.Images = []ingress.Image{{Code: "panel", Number: 1}}
			receive(t, s, m)
			process(t, s)
			require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			require.Equal(t, 1, calls)
		})
	}
}

func TestPublishedNSAGProxyScreenVersionConflict(t *testing.T) {
	c := publishedPilot(t)(t)
	now := time.UnixMilli(2000)
	c.Clock = func() time.Time { return now }
	c.Image = func(context.Context, string) ([]byte, error) { return pngData(t, 'a'), nil }
	c.ImageOCR = func(context.Context, []byte) (string, error) { return "Version: 7.0.28.1\n" + requestList, nil }
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if calls == 1 {
			require.True(t, strings.Contains(in.Prompt, `"screen_intake":true`))
			require.False(t, strings.Contains(in.Prompt, `"product_guide"`))
			require.Nil(t, in.MCP)
			return ask("product", "请确认产品及版本。"), nil
		}
		require.Empty(t, in.ThreadID)
		require.NotNil(t, in.MCP)
		require.False(t, strings.Contains(in.Prompt, "screen_intake"))
		require.True(t, strings.Contains(in.Prompt, "7.0.28.1"), "screenshot was not carried over")
		require.True(t, strings.Contains(in.Prompt, "7.0.29.2"))
		require.False(t, strings.Contains(in.Prompt, "screen_focus"))
		return ask("version", "请确认安装版本与截图中版本是否一致。"), nil
	})
	s := open(t, c)
	m := message("screen", "alice", "反代页面样式和脚本加载不出来，见 F12 截图，怎么查？", 2000)
	m.Images = []ingress.Image{{Code: "a", Number: 1}}
	receive(t, s, m)
	process(t, s)
	deliver(t, s, "sent")
	now = time.UnixMilli(3000)
	receive(t, s, message("release", "alice", "是 NSAG 7.0.29.2，刚才的图就是这台设备。", 3000))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, 2, calls)
	require.NotContains(t, d.Text, "base.css")
}

func TestPublishedNSAGProxyScreenReview(t *testing.T) {
	pilot := publishedPilot(t)
	for _, tc := range []struct {
		name, input, question string
		direct, config        bool
	}{
		{"incomplete", requestList, "NSAG 7.0.29.2 反代样式和脚本缺失，F12 如图。", false, false},
		{"missing_rows", requestList, "NSAG 7.0.29.2 反代静态资源缺失，F12 如图，如何排查？", false, false},
		{"wrong_rows", requestList, "NSAG 7.0.29.2 反代静态资源缺失，F12 如图，如何排查？", false, false},
		{"unformatted", requestList, "NSAG 7.0.29.2 反代页面样式缺失，F12 和资源配置截图发你，怎么查路径？", false, true},
		{"incident", requestList, "NSAG 7.0.29.2 反代样式和脚本缺失，F12 如图，生产业务已中断。", false, false},
		{"unissued", requestList, "NSAG 7.0.29.2 反代样式和脚本缺失，F12 如图。", false, false},
		{"timeout", requestList, "NSAG 7.0.29.2 反代样式和脚本缺失，F12 如图。", false, false},
		{"configuration", requestList, "NSAG 7.0.29.2 反向代理页面样式和脚本加载不出来，F12 和资源配置截图，怎么查路径模式？", false, true},
		{"direct", "", "NSAG 7.0.29.2 反代样式和脚本缺失，F12 如图。", true, false},
		{"ambiguous", strings.Replace(requestList, "\t404\t", "\t\t", 1), "NSAG 7.0.29.2 反代样式和脚本缺失，F12 如图。", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pilot(t)
			var checked []string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "proxy_screen_check" {
					checked = append(checked, d.Outcome)
				}
			}
			c.Image = func(_ context.Context, id string) ([]byte, error) { return pngData(t, id[0]), nil }
			if !tc.direct {
				n := 0
				c.ImageOCR = func(_ context.Context, _ []byte) (string, error) {
					n++
					if n == 2 {
						return "NSAG 7.0.29.2 反向代理编辑页\n页面顶部操作栏按钮\n［保存］［取消］［工具箱］", nil
					}
					return tc.input, nil
				}
			}
			calls := 0
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				var p struct {
					Manual []struct {
						ID   string `json:"evidence_id"`
						Text string `json:"passage"`
					} `json:"manual"`
					Focus  string `json:"screen_focus"`
					Repair string `json:"repair_hint"`
					Brief  bool   `json:"screen_brief"`
					Guide  string `json:"product_guide"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Contains(t, p.Focus, "逐个请求")
				require.Contains(t, p.Focus, "网关")
				require.GreaterOrEqual(t, len(p.Manual), 2)
				if tc.name == "incident" {
					require.False(t, p.Brief)
					if !in.Repair {
						require.NotEmpty(t, p.Guide)
					}
				} else {
					require.True(t, p.Brief)
					require.Empty(t, p.Guide)
				}
				if tc.config {
					require.Contains(t, in.Prompt, "base.css")
					require.Len(t, p.Manual, 3)
					require.Contains(t, p.Manual[1].Text, "停用该入口")
				}
				if tc.direct {
					require.Len(t, in.Images, 1)
				}
				if tc.name == "unissued" {
					return guide("ev_000000000000000"), nil
				}
				if tc.name == "timeout" {
					return codex.Result{}, context.DeadlineExceeded
				}
				r := guide(p.Manual[0].ID)
				if !in.Repair {
					require.NotNil(t, in.MCP)
					if tc.name == "unformatted" {
						r.AnswerItems[0].Text = "不合规草稿，去旧页面改配置。"
						return r, nil
					}
					if tc.name == "missing_rows" || tc.name == "wrong_rows" {
						r.AnswerItems[0].Text = "**先核对失败请求。**\n\n对照网关用户访问日志和上游实际收到的 URI。"
						if tc.name == "wrong_rows" {
							r.AnswerItems[0].Text += "base.css 返回 403，app-7.js 返回 404。"
						}
						return r, nil
					}
					r.AnswerItems[0].Text = "**先核对失败路径。**\n\n查看 F12 的失败请求，对照用户访问日志。\n\n" + strings.Repeat("`", 3) + "text\nunknown-block\n" + strings.Repeat("`", 3)
					return r, nil
				}
				require.Nil(t, in.MCP)
				require.Contains(t, p.Repair, "逐个请求")
				require.NotContains(t, p.Repair, "完整的菜单路径")
				r.AnswerItems[0].Text = "**请核对访问该资源时的完整请求路径。**\n\n使用浏览器 F12 工具查看失败请求的完整信息，重点比对 status 与 upstream_status，确认请求是否命中后端资源。"
				return r, nil
			})
			s := open(t, c)
			m := message("assets", "alice", tc.question, 2000)
			m.Images = []ingress.Image{{Code: "a", Number: 1}}
			if tc.config {
				m.Images = append(m.Images, ingress.Image{Code: "b", Number: 2})
			}
			receive(t, s, m)
			switch tc.name {
			case "missing_rows", "wrong_rows", "unformatted":
				process(t, s)
				require.Equal(t, 1, calls, "a complete, verified table needs no second generation")
			case "unissued", "timeout":
				ok, err := s.Process(context.Background())
				require.True(t, ok)
				if tc.name == "unissued" {
					require.ErrorIs(t, err, a.ErrUnverified)
				} else {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				}
				require.Equal(t, 1, calls)
			default:
				process(t, s)
				require.Equal(t, 2, calls)
			}
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.NotContains(t, d.Text, "重点比对")
			require.NotContains(t, d.Text, "unknown-block")
			require.NotContains(t, d.Text, "不合规草稿")
			if tc.direct || tc.name == "ambiguous" {
				require.NotContains(t, d.Text, "base.css")
				require.NotContains(t, d.Text, "app-7.js")
				return
			}
			require.Equal(t, []string{"accepted"}, checked, d.Text)
			require.True(t, d.Composed, d.Text)
			require.Regexp(t, `base\.css.{0,16}404`, d.Text)
			require.Regexp(t, `app-7\.js.{0,16}403`, d.Text)
			require.Contains(t, d.Text, "网关")
			require.Contains(t, d.Text, "upstream_status")
			require.Contains(t, d.Text, "URI")
			require.Contains(t, d.Text, "〔nsag")
			require.NotContains(t, d.Text, "试改")
			if tc.config {
				require.Contains(t, d.Text, "管理发布路径")
				require.Contains(t, d.Text, "停用")
				require.Contains(t, d.Text, "第 2 张")
				require.Contains(t, d.Text, "工具箱")
				require.Contains(t, d.Text, "location")
			}
		})
	}
}
