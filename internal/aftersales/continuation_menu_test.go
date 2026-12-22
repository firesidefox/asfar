package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func configuredMenuPilot(t *testing.T, method string) a.Config {
	t.Helper()
	const row = "| 3 | linkTest | 启用链路检测 | false | sys「维护 → 链路检测」（/check/link） | 共有 |"
	c := nsagPilotConfig(t)
	// The simulated follow-up must always follow the first delivery, even
	// when that turn takes longer than the 100 ms between test messages.
	at := c.Clock()
	c.Clock = func() time.Time { return at }
	c.ComposeGuidance = true
	all := retrieval.Scope{All: true}
	c.Products = pair(t)
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	items := []retrieval.Item{{
		ID: "visibility", DocumentID: "matrix", Title: "菜单权限矩阵.md", Content: row, Original: row,
		GitPath: "matrix.md", GitPart: 1, Revision: "r", Approved: true, Scope: all,
	}}
	if method != "" {
		items = append(items, retrieval.Item{
			ID: "version", DocumentID: "method", Title: "核实现场版本.md", Content: method, Original: method,
			GitPath: "method.md", GitPart: 1, Revision: "r", Approved: true, Scope: all,
		})
	}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "kb", Scope: all, Items: items}}}})
	require.NoError(t, err)
	c.Runtime = runtimeFunc(func(_ context.Context, _ codex.Input) (codex.Result, error) {
		return ask("purpose", "请说明需要处理的问题。"), nil
	})
	return c
}

func TestConfiguredGroupDisplayLabelNeedsOriginalAndRecentMenu(t *testing.T) {
	const method = "右上角展示值可修改，不是版本证据。核对升级历史的成功记录，查看升级后的版本。"
	const display = "右上角显示的是 7.0。"
	for _, tc := range []struct {
		name, source, user, msg string
		delay                   time.Duration
		direct                  bool
	}{
		{"current", method, "me", display, time.Minute, true},
		{"absent", "", "me", display, time.Minute, false},
		{"incomplete", "右上角展示值可修改。升级历史中有成功记录。", "me", display, time.Minute, false},
		{"different-user", method, "other", display, time.Minute, false},
		{"expired", method, "me", display, 10*time.Minute + time.Millisecond, false},
		{"different-device", method, "me", "另一台设备" + display, time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := configuredMenuPilot(t, tc.source)
			now := c.Clock()
			c.Clock = func() time.Time { return now }
			s := open(t, c)
			receive(t, s, message("intro", "me", "系统管理员登录后找不到链路检测", now.UnixMilli()))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "维护 → 链路检测")
			now = now.Add(tc.delay)
			receive(t, s, message("display", tc.user, tc.msg, now.UnixMilli()))
			process(t, s)
			d := deliver(t, s, "sent")
			if !tc.direct {
				require.Contains(t, d.Text, "请说明需要处理的问题")
				require.NotContains(t, d.Text, "核实现场版本.md")
				return
			}
			require.Contains(t, d.Text, "不能确认完整安装版本")
			require.Contains(t, d.Text, "升级后的版本")
			require.Contains(t, d.Text, "核实现场版本.md")
			require.NotContains(t, d.Text, "升级包")
		})
	}
}

func TestConfiguredGroupVerifiesMenuRowBeforeDraft(t *testing.T) {
	c := configuredMenuPilot(t, "")
	s := open(t, c)
	for _, tc := range []struct{ user, intro, feedback string }{
		{"me", "系统管理员登录后找不到链路检测", "开关已开启，还是看不到链路检测。"},
		{"short", "我用系统管理员登录后没看到“链路检测”，它在哪？", "开关已开启，还是看不到链路检测。"},
		{"entry", "我用系统管理员登录后没看到“链路检测”入口，在哪？", "开关已开启，还是看不到链路检测。"},
		{"menu", "我用 sys 登录后找不到「链路检测」菜单，在哪儿？", "开关已开启，还是看不到链路检测。"},
		{"split", "系统管理员登录后找不到链路检测", "开关已开启。还是看不到链路检测。"},
	} {
		t.Run(tc.user, func(t *testing.T) {
			for i, text := range []string{
				tc.intro,
				"后台输出里 upgradeVersion 是 7.0.29.2。我确认登录的是 sys，还是没看到链路检测。",
				tc.feedback,
			} {
				receive(t, s, message(tc.user+string(rune('a'+i)), tc.user, text, c.Clock().UnixMilli()+int64(i)*100))
				process(t, s)
				d := deliver(t, s, "sent")
				require.Contains(t, d.Text, "维护 → 链路检测", i)
				require.Contains(t, d.Text, "菜单权限矩阵.md")
				require.Equal(t, i > 0, strings.Contains(d.Text, "7.0.29.2"))
				require.Equal(t, i == 2, strings.Contains(d.Text, "你反馈"))
			}
		})
	}
	receive(t, s, message("other", "other", "系统管理员登录后找不到其他入口", c.Clock().UnixMilli()))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "请说明需要处理的问题")
}

func TestMenuLookupDoesNotAskForAnIrrelevantPage(t *testing.T) {
	const question = "我用系统管理员登录后没看到“网络诊断”，它在什么位置？"
	const page = "请说明当前所在页面或卡住的步骤？"
	const row = "| 2 | `networkDiagnosis` | 启用网络诊断工具 | `true` | `sys`「网络配置 → 网络诊断」（`/network/debug`）及资源发布诊断入口 | 共有 |"
	c := setup(t)
	c.ComposeGuidance, c.Products = true, pair(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Timeout = time.Minute
	c.Groups = map[string][]string{"room": {"nsag"}}
	all := retrieval.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "kb", Scope: all, Items: []retrieval.Item{{
			ID: "a", DocumentID: "d", Title: "网络诊断", Content: row, Original: row,
			GitPath: "menu.md", Revision: "r", Approved: true, Scope: all,
		}}}}}})
	require.NoError(t, err)
	var variant, resumed string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if variant == "replied" {
			require.Empty(t, in.ThreadID)
			resumed = in.Prompt
			return ask("purpose", "请提供当前所见的菜单名称。"), nil
		}
		if variant == "malformed" && in.Repair {
			require.Nil(t, in.MCP)
			return codex.Result{}, codex.ErrResult
		}
		require.False(t, in.Repair)
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "网络诊断"})
		require.Contains(t, raw, "networkDiagnosis")
		if variant == "search-only" {
			return ask("affected_object", page), nil
		}
		raw = toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": "d"})
		var doc struct {
			Passages []struct {
				ID string `json:"evidence_id"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &doc))
		require.Len(t, doc.Passages, 1)
		switch variant {
		case "malformed":
			return codex.Result{}, codex.ErrResult
		case "mixed":
			r := guide(doc.Passages[0].ID)
			r.AnswerItems = append(r.AnswerItems, ask("purpose", page).AnswerItems...)
			return r, nil
		case "version":
			return ask("version", "请确认本机安装版本。"), nil
		case "legitimate":
			return ask("purpose", "当前页面是否有权限提示？"), nil
		}
		return ask("affected_object", "还无法核实操作步骤。"+page), nil
	})
	s := open(t, c)
	for i, name := range []string{"pure", "mixed", "version", "legitimate", "search-only"} {
		variant = name
		receive(t, s, message(name, name, question, int64(100+i)))
		process(t, s)
		d := deliver(t, s, "sent")
		if name == "pure" || name == "mixed" {
			require.True(t, d.Composed, name)
			require.Contains(t, d.Text, "网络配置 → 网络诊断")
			require.NotContains(t, d.Text, "卡住")
			require.NotContains(t, d.Text, "任意生成")
		} else {
			require.False(t, d.Composed, name)
			require.Contains(t, d.Text, map[string]string{"legitimate": "权限提示", "version": "版本", "search-only": "卡住"}[name])
		}
	}
	for _, tc := range []struct {
		status, reply string
		keep          bool
	}{
		{"sent", "7.0.29.2", true}, {"unknown", "7.0.29.2", false}, {"sent", "7.0", false},
	} {
		id := tc.status + tc.reply
		variant = "malformed"
		receive(t, s, message(id, id, question, 900))
		taken, err := s.Process(t.Context())
		require.True(t, taken)
		require.ErrorIs(t, err, codex.ErrResult)
		d := deliver(t, s, tc.status)
		require.False(t, d.Composed)
		require.Contains(t, d.Text, "完整安装版本号")
		require.NotContains(t, d.Text, "〔")
		variant, resumed = "replied", ""
		receive(t, s, message(id+"-v", id, tc.reply, 1100))
		process(t, s)
		deliver(t, s, "sent")
		require.NotEmpty(t, resumed)
		require.Equal(t, tc.keep, strings.Contains(resumed, "previous_case"))
		if tc.keep {
			require.Contains(t, resumed, question)
			require.Contains(t, resumed, `"observed_version":"7.0.29.2"`)
			require.NotContains(t, resumed, "networkDiagnosis")
		}
	}
}

func TestMenuContinuationUsesOnlyObservedUpgradeVersion(t *testing.T) {
	const original = "我用系统管理员登录后没看到“网络诊断”，它在什么位置？"
	const display = "右上角显示的是 7.0。"
	const report = "后台输出里 upgradeVersion 是 7.0.29.2。我确认登录的是 sys，展开“网络配置”后还是没看到网络诊断。"
	const general = "网络诊断入口位于网络配置中。右上角的展示值不足以确认安装版本。"
	const method = "右上角展示值可修改。请核对升级历史的成功记录，查看升级后的版本。"
	const checkedMethod = "右上角展示值可修改，不是版本证据。请核对升级历史，回传成功记录，保留“升级后的版本”、升级包完整名称。"
	const route = "| `/403` / `/404` | 无权限 / 未找到页面 | 守卫拒绝时跳转 `name: 'no-permission'`（`/403`） |"
	const specific = "网络诊断入口没显示时，核对诊断工具开关。"
	const capture = "适用版本线：管理台「网络配置 -> 网络诊断 -> 数据包捕获」须在已核支持该入口的基础版本或目标设备页面使用。\n" +
		"先确认源和目的地址，不整卡下发。优先用 sys 管理台「网络配置 -> 网络诊断 -> 数据包捕获」，不可用时再核对其他采证方式。"
	const row = "| 2 | `networkDiagnosis` | 启用网络诊断工具 | `true` | `sys`「网络配置 → 网络诊断」（`/network/debug`）及资源发布诊断入口 | 共有 |"
	const skill = ".agents/skills/nsag-menu/SKILL.md"
	all := catalog.Scope{All: true}
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Products, c.ComposeGuidance = pair(t), true
	c.Groups = map[string][]string{"room": {"ca"}} // A default is never the identity of the observed device.
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	var err error
	items := []retrieval.Item{
		{ID: "location", DocumentID: "where", Title: "菜单位置.md", Content: general, GitPath: "where.md", Original: general, Approved: true, Scope: all, Revision: "a"},
		{ID: "visibility", DocumentID: "visibility", Title: "菜单权限矩阵.md", Content: row, GitPath: "visibility.md", GitPart: 1, Original: row, Approved: true, Scope: all, Revision: "a"},
		{ID: "denial", DocumentID: "routes", Title: "控制台路由.md", Content: route, GitPath: "routes.md", GitPart: 1, Original: route, Approved: true, Scope: all, Revision: "a"},
		{ID: "method", DocumentID: "history", Title: "版本取证.md", Content: method, GitPath: "history.md", Original: method, Approved: true, Scope: all, Revision: "a"},
		{ID: "checked", DocumentID: "checked", Title: "现场版本核实.md", Content: checkedMethod, GitPath: "checked.md", Original: checkedMethod, Approved: true, Scope: all, Revision: "a"},
		{ID: "switch", DocumentID: "switch", Title: "版本专用.md", Content: specific, GitPath: "switch.md", Original: specific, Approved: true, Scope: catalog.Scope{Include: []string{"7.0.29.2"}}, Revision: "a"},
		{ID: "capture", DocumentID: "capture", Title: "抓包采证卡.md", Content: capture, GitPath: "capture.md", Original: capture, Approved: true, Scope: all, Revision: "a"},
	}
	c.Products[1].Resources = []catalog.Resource{{Kind: "document", Ref: "other", Scope: all}}
	c.Knowledge, err = retrieval.New([]retrieval.Product{
		{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{KBID: "kb", Scope: all, Items: items, GitReferences: map[string]string{skill: "关注菜单权限。"}}}},
		{ID: "ca", Name: "CA", Enabled: true, Bindings: []retrieval.Binding{{KBID: "other", Scope: all, Items: items[:1]}}},
	})
	require.NoError(t, err)
	var mode, first string
	var confirmed bool
	var captureMode string
	var turn int
	var current *testing.T
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		t := current
		if in.Repair {
			require.NotEqual(t, "checked-display", mode, "a verified minimal request should not need a model rewrite")
			if turn == 4 && mode == "readonly-menu" {
				t.Fatal("the confirmed switch and cited visibility row should suffice for a read-only check")
			}
			if mode == "repair-display" && turn == 2 {
				require.Nil(t, in.MCP)
				require.Empty(t, in.ThreadID)
				require.Contains(t, in.Prompt, method)
				require.Contains(t, in.Prompt, original)
				require.Contains(t, in.Prompt, display)
				require.Contains(t, in.Prompt, "查法")
				require.Contains(t, in.Prompt, "不重复确认登录身份")
				require.NotContains(t, in.Prompt, "9.8.7.6")
				out := guide("ev_1")
				out.AnswerItems[0].Text = "**右上角展示值不足以确认完整版本。** 请核对升级历史最近的成功记录。"
				return out, nil
			}
			return codex.Result{}, codex.ErrResult
		}
		var p struct {
			LastReply string               `json:"last_delivered_reply"`
			Ref       string               `json:"message_ref"`
			Site      catalog.Observations `json:"observations"`
			Previous  *struct {
				Original string
				Answers  []string
			} `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if mode == "readonly-menu" && turn == 4 {
			t.Fatal("recheck the one reported switch against the current publication before asking for a new draft")
		}
		if turn == 5 {
			if !strings.Contains(in.Prompt, "XHR") {
				t.Fatal("a visible 403 alone needs the current route and a read-only check, not a new draft")
			}
			require.NotNil(t, p.Previous)
			require.Equal(t, original, p.Previous.Original)
			require.Contains(t, p.Previous.Answers, report)
			require.Contains(t, p.LastReply, "已开启")
			require.Len(t, p.Site, 1)
			require.Equal(t, "7.0.29.2", p.Site[0].Version)
			return ask("affected_object", "请确认该 XHR 请求的脱敏路径。"), nil
		}
		var hits retrieval.Result
		// No version argument comes from the model.
		product := "nsag"
		if mode == "different-products" && turn == 2 {
			product = "ca"
		}
		if mode == "confirmed" && turn < 3 {
			require.NotEqual(t, "error", toolResult(t, in, "get_product", map[string]any{"product_id": product}))
			require.Contains(t, toolResult(t, in, "read_product_reference", map[string]any{"product_id": product, "path": skill}), "关注菜单权限")
		}
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": product, "query": "网络诊断入口"})
		require.NoError(t, json.Unmarshal([]byte(raw), &hits), raw)
		if (strings.HasPrefix(mode, "checked-display") || mode == "patch-display") && turn == 2 {
			raw = toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "升级包完整名称"})
			var available retrieval.Result
			require.NoError(t, json.Unmarshal([]byte(raw), &available))
			for _, e := range available.Evidence {
				if e.DocumentID == "checked" {
					r := guide(e.ID)
					r.AnswerItems[0].Text = "**伪造菜单 → 新入口。** 右上角展示值可修改，核对升级历史。"
					if mode != "checked-display" {
						r.AnswerItems[0].Text = "**右上角展示值可修改，不是版本证据。** 请核对升级历史，回传成功记录、升级后的版本和升级包完整名称。"
					}
					return r, nil
				}
			}
			t.Fatal("missing current approved method")
		}
		if mode == "repair-display" {
			if turn == 2 {
				require.NotNil(t, p.Previous)
				require.NotEmpty(t, hits.Evidence)
				require.Contains(t, []string{"history", "checked"}, hits.Evidence[0].DocumentID)
				require.Empty(t, hits.Version)
				raw = toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "请核对升级历史的成功记录"})
				var limited retrieval.Result
				require.NoError(t, json.Unmarshal([]byte(raw), &limited))
				var methodID string
				for _, e := range limited.Evidence {
					if e.DocumentID == "history" {
						methodID = e.ID
					}
				}
				require.NotEmpty(t, methodID)
				r := guide(methodID)
				r.AnswerItems[0].Text = "**核对升级历史。** 界面应该显示 9.8.7.6。"
				return r, nil
			}
			require.NotContains(t, raw, "版本取证.md")
		}
		id, body := "where", general
		if turn == 4 {
			require.NotNil(t, p.Previous)
			require.Equal(t, first, p.Previous.Original)
			require.Equal(t, []string{display, report}, p.Previous.Answers)
			require.Contains(t, p.LastReply, "启用网络诊断工具")
			require.Equal(t, "7.0.29.2", hits.Version)
			require.Len(t, p.Site, 1)
			require.Equal(t, int64(1200), p.Site[0].At)
			id, body = "switch", specific
		} else if turn == 3 && confirmed {
			require.NotNil(t, p.Previous)
			require.Equal(t, first, p.Previous.Original)
			if mode == "direct" {
				require.Empty(t, p.Previous.Answers)
			} else {
				require.Equal(t, []string{display}, p.Previous.Answers)
			}
			require.Equal(t, "7.0.29.2", hits.Version)
			require.Contains(t, raw, "版本专用.md")
			require.Len(t, p.Site, 1)
			o := p.Site[0]
			require.Equal(t, "nsag", o.ProductID)
			require.Equal(t, "nsag-1", o.ObjectRef)
			require.Equal(t, "current", o.Role)
			require.Equal(t, "7.0.29.2", o.Version)
			require.Equal(t, "confirmed", o.VersionStatus)
			require.NotEmpty(t, p.Ref)
			require.Equal(t, p.Ref, o.Source)
			require.Equal(t, int64(1200), o.At)
			id, body = "switch", specific
		} else {
			require.NotContains(t, raw, "版本专用.md")
			require.NotContains(t, raw, specific)
			if turn == 3 {
				require.Empty(t, p.Site)
				if mode == "ask-about-field" || mode == "not-menu" {
					require.NotNil(t, p.Previous)
				} else {
					require.Nil(t, p.Previous)
				}
				require.Equal(t, "error", toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": "switch"}))
				return ask("affected_object", "请发当前页面的脱敏截图。"), nil
			}
		}
		if (mode == "checked-menu" || mode == "readonly-menu") && (turn == 1 || turn == 3) {
			id, body = "visibility", row
		}
		if turn == 4 && mode == "readonly-menu" {
			id, body = "visibility", row
		}
		read := toolResult(t, in, "read_document", map[string]any{"product_id": product, "document_id": id})
		var page struct {
			Passages []struct {
				ID   string `json:"evidence_id"`
				Text string
			}
		}
		require.NoError(t, json.Unmarshal([]byte(read), &page), read)
		require.Len(t, page.Passages, 1)
		require.Equal(t, body, page.Passages[0].Text)
		r := guide(page.Passages[0].ID)
		r.AnswerItems[0].Text = "**" + body + "**"
		if id == "visibility" {
			if captureMode != "" && (turn == 3 || turn == 1 && captureMode == "capture") {
				var extra retrieval.Result
				raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": product, "query": "数据包捕获"})
				require.NoError(t, json.Unmarshal([]byte(raw), &extra))
				for _, e := range extra.Evidence {
					if e.DocumentID == "capture" {
						r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, e.ID)
					}
				}
				require.Len(t, r.AnswerItems[0].EvidenceIDs, 2)
				if captureMode == "child-only" {
					r.AnswerItems[0].EvidenceIDs = r.AnswerItems[0].EvidenceIDs[1:]
				}
			}
			r.AnswerItems[0].Text = "**请进入「错误的入口 → 网络诊断」。**"
			if turn == 3 {
				r.AnswerItems[0].Text = "**请核对启用网络诊断工具。** 若显示关闭，菜单缺失即属预期，这是需要处理的唯一原因。"
			}
			if mode == "readonly-menu" {
				r.AnswerItems[0].Text = "**请核对启用网络诊断工具。** 如果关闭，只改这一项后保存并发布，再刷新页面查看。"
				if turn == 4 && strings.Contains(in.Prompt, "开关已开启") {
					r.AnswerItems[0].Text = "**现场版本支持启用网络诊断工具。** 请修改权限。"
				}
			}
		}
		if mode == "requested" && turn == 2 {
			r.AnswerItems[0].Text += " 请提供本机后台输出里的 upgradeVersion 字段值。"
		}
		if mode == "fallback" && turn == 2 {
			r.AnswerItems[0].Text = "未核实的操作。"
		}
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, first, last string
		bind              bool
	}{
		{"confirmed", original, report, true},
		{"repair-display", original, report, true},
		{"checked-display", original, report, true},
		{"checked-display-bare", original, "7.0.29.2", true},
		{"checked-display-field", original, "升级后的版本是 7.0.29.2。", true},
		{"checked-display-unrelated", original, "升级目标版本是 7.0.29.2。", false},
		{"checked-display-address", original, "10.1.2.3", false},
		{"checked-display-secondary", original, "备机升级后的版本是 7.0.29.2。", false},
		{"checked-display-undelivered", original, "7.0.29.2", false},
		{"bare-unrequested", original, "7.0.29.2", false},
		{"patch-display", "需要确认补丁是否已经成功安装，升级历史在哪里？", "7.0.29.2", false},
		{"checked-menu", original, report, true},
		{"checked-menu-field", original, report, true},
		{"readonly-menu", original, report, true},
		{"readonly-menu-capture", original, report, true},
		{"readonly-menu-child-only", original, report, true},
		{"readonly-menu-field", original, report, true},
		{"readonly-menu-spoken", original, report, true},
		{"readonly-menu-label", original, report, true},
		{"readonly-menu-plain-label", original, report, true},
		{"direct", original, report, true},
		{"reversed", original, "我确认登录的是 sys，还是没看到网络诊断，后台输出里 upgradeVersion=7.0.29.2。", true},
		{"requested", original, "upgradeVersion: 7.0.29.2", true},
		{"unrequested", original, "upgradeVersion: 7.0.29.2", false},
		{"ask-about-field", original, "在网络配置里还是没看到网络诊断，upgradeVersion 要在哪里看？", false},
		{"named", "NSAG " + original, report, true},
		{"target", original, "计划升级，" + report, false},
		{"example", original, "文档样例的" + report, false},
		{"ticket", original, "工单附件中的" + report, false},
		{"original-ticket", "工单附件里，" + original, report, false},
		{"not-menu", "网络诊断执行后服务器超时，怎么处理？", "网络诊断还是超时，后台输出里 upgradeVersion 是 7.0.29.2，登录后配置仍然未生效。", false},
		{"multi-product", "NSAG 和 CA，" + original, report, false},
		{"different-products", original, report, false},
		{"multi-device", "在两台设备上，" + original, report, false},
		{"prior-version", "NSAG 7.0.28.1，" + original, report, false},
		{"partial", original, strings.Replace(report, "7.0.29.2", "7.0", 1), false},
		{"other-device", original, "另一台设备的" + report, false},
		{"other-feature", original, strings.Replace(report, "网络诊断", "安全策略", 1), false},
		{"new-problem", original, report + "还有一个问题。", false},
		{"image", original, report, false},
		{"undelivered", original, report, false},
		{"expired", original, report, false},
		{"fallback", original, report, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, first, confirmed, current = tc.name, tc.first, tc.bind, t
			captureMode = ""
			if mode == "readonly-menu-capture" || mode == "readonly-menu-child-only" {
				captureMode = strings.TrimPrefix(mode, "readonly-menu-")
				mode = "readonly-menu"
			}
			feedback := "开关已开启，还是看不到网络诊断。"
			switch mode {
			case "checked-menu-field", "readonly-menu-field":
				mode, feedback = strings.TrimSuffix(mode, "-field"), "networkDiagnosis=true，还是看不到网络诊断。"
			case "readonly-menu-spoken":
				mode, feedback = "readonly-menu", "开关已经打开了，还是看不到网络诊断。"
			case "readonly-menu-label":
				mode, feedback = "readonly-menu", "“启用网络诊断工具”已经开启了，还是看不到网络诊断。"
			case "readonly-menu-plain-label":
				mode, feedback = "readonly-menu", "启用网络诊断工具已开启，还是看不到网络诊断。"
			}
			for i, question := range []string{first, display, tc.last} {
				turn = i + 1
				if mode == "direct" && turn == 2 {
					continue
				}
				m := message(tc.name+string(rune('a'+i)), tc.name, question, int64(1000+i*100))
				status := "sent"
				if turn == 2 && (mode == "undelivered" || mode == "checked-display-undelivered") {
					status = "unknown"
				}
				if turn == 3 && mode == "expired" {
					m.CreatedAt = 602000
				}
				if turn == 3 && mode == "image" {
					m.Images = []ingress.Image{{Number: 1, Code: "a"}}
				}
				receive(t, s, m)
				process(t, s)
				d := deliver(t, s, status)
				if (mode == "checked-menu" || mode == "readonly-menu") && turn != 2 {
					require.True(t, d.Composed, d.Text)
					require.NotContains(t, d.Text, "保存并发布")
					require.Contains(t, d.Text, "网络配置 → 网络诊断")
					if turn == 3 {
						require.Contains(t, d.Text, "已确认用 sys 登录")
						require.Contains(t, d.Text, "7.0.29.2")
						require.NotContains(t, d.Text, "唯一原因")
						require.NotContains(t, d.Text, "数据包捕获")
						require.NotContains(t, d.Text, "抓包采证卡")
						require.NotContains(t, d.Text, "核对当前会话的登录身份")
					} else {
						require.NotContains(t, d.Text, "7.0.29.2")
					}
					require.Contains(t, d.Text, "启用网络诊断工具")
					require.Contains(t, d.Text, "networkDiagnosis")
					require.Contains(t, d.Text, "读取失败")
					require.Contains(t, d.Text, "菜单权限矩阵.md")
					require.NotContains(t, d.Text, "错误的入口")
					require.NotContains(t, d.Text, "已关闭")
					continue
				}
				if mode == "patch-display" && turn == 2 {
					require.Contains(t, d.Text, "升级包完整名称")
					require.NotContains(t, d.Text, "只回传")
				}
				if strings.HasPrefix(mode, "checked-display") && turn == 2 {
					require.Contains(t, d.Text, "最近")
					require.Contains(t, d.Text, "升级后的版本")
					require.NotContains(t, d.Text, "升级包")
					require.Contains(t, d.Text, "现场版本核实.md")
					require.NotContains(t, d.Text, "伪造")
				}
				if mode == "repair-display" && turn == 2 {
					require.Contains(t, d.Text, "最近的成功记录")
					require.NotContains(t, d.Text, "9.8.7.6")
				}
				if turn < 3 && mode != "fallback" {
					require.True(t, d.Composed)
				}
				if turn == 3 && confirmed {
					require.True(t, d.Composed)
					require.Contains(t, d.Text, specific)
				}
			}
			if mode == "checked-menu" || mode == "readonly-menu" {
				turn = 4
				receive(t, s, message(tc.name+"d", tc.name, feedback, 1300))
				process(t, s)
				d := deliver(t, s, "sent")
				require.True(t, d.Composed, d.Text)
				if mode == "readonly-menu" {
					for _, want := range []string{"已开启", "7.0.29.2", "sys", "网络配置 → 网络诊断", "菜单权限", "脱敏", "菜单权限矩阵.md"} {
						require.Contains(t, d.Text, want)
					}
					for _, rejected := range []string{"修改权限", "支持启用", "保存", "发布", "实际状态", "若已开启", "customFunctions"} {
						require.NotContains(t, d.Text, rejected)
					}
					turn = 5
					denial := "刚才在同一登录会话里打开网络诊断，看到了 403。能确定是权限问题吗？我需要回传什么？"
					if tc.name == "readonly-menu-field" {
						denial = "刚才打开网络诊断，看到了 403。网络面板里 XHR 请求也返回了 403。能确定是权限问题吗？"
					}
					receive(t, s, message(tc.name+"e", tc.name, denial, 1400))
					process(t, s)
					denied := deliver(t, s, "sent")
					if tc.name == "readonly-menu-field" {
						require.Contains(t, denied.Text, "XHR")
					} else {
						require.True(t, denied.Composed)
						for _, want := range []string{"页面跳转", "具体请求", "时间", "脱敏", "状态码", "控制台路由.md"} {
							require.Contains(t, denied.Text, want)
						}
						require.NotContains(t, denied.Text, "菜单已出现")
					}
				}
			}
		})
	}
}
