package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

func TestOrdinaryMarkdownKeepsVerifiedContentAndFooter(t *testing.T) {
	const guide = "在标准 7.0.29.2 的 HTTP 反向代理资源中，进入目标资源的“后端 HTTP 参数 → HTTP 请求 → 自定义 Host 字段”。"
	const note = "联调测试，无需实际处理。"
	o := options{maxBytes: 4096, maxMentions: 3}
	d := aftersales.Delivery{Text: guide + "〔nsag · 反向代理请求头配置与发布.md〕", Footer: note}
	req := o.request(d)
	require.Equal(t, "**结论** “自定义 Host 字段”位于标准 7.0.29.2 的 HTTP 反向代理资源中。\n\n"+
		"**操作步骤**\n\n1. 进入目标资源。\n\n2. 依次选择“后端 HTTP 参数 → HTTP 请求 → 自定义 Host 字段”。\n\n"+
		"**来源** NSAG · 反向代理请求头配置与发布\n\n**提示** "+note, req.Text)
	require.Empty(t, req.AtUserIDs)
	require.NoError(t, o.validateDelivery(d))
	// Count the final escaped Markdown and JSON envelope before handoff.
	o.maxBytes = len(req.Text)
	require.Error(t, o.validateDelivery(d))
	d.Footer = ""
	d.Text = "先检查网络。再核实终端版本。〔aisg · 运维说明.MD〕"
	req = o.request(d)
	require.Contains(t, req.Text, "AISG · 运维说明")
	require.NotContains(t, req.Text, "**结论**")
	require.Equal(t, 1, strings.Count(req.Text, "检查网络"))
	require.Equal(t, 1, strings.Count(req.Text, "核实终端版本"))
	d.Text = "NSAG 现场 7.0.28 → CA 现场 5.1.0，HTTPS，已验证兼容〔check · 2026-02-01〕"
	require.Equal(t, d.Text, o.request(d).Text)
}

func TestApprovedOperationsPreserveOrderContextAndInlineTerms(t *testing.T) {
	o := options{}
	const steps = "在 NSAG 网关管理页面以管理员身份登录，进入「日志审计」→「用户访问日志」，从页面导出用户访问日志。"
	d := aftersales.Delivery{Text: steps + "〔nsag · 用户访问日志.md〕"}
	require.Equal(t, "**操作步骤**\n\n1. 在 NSAG 网关管理页面以管理员身份登录。\n\n2. 进入「日志审计」→「用户访问日志」。\n\n3. 从页面导出用户访问日志。\n\n**来源** NSAG · 用户访问日志", o.request(d).Text)
	d.Text = "适用版本为 \x607.0.29.2\x60。\n进入系统设置，选择\x60日志导出\x60。〔nsag · 配置说明.md〕"
	require.Equal(t, "**结论** 适用版本为 7.0.29.2。\n\n**操作步骤**\n\n1. 进入系统设置。\n\n2. 选择日志导出。\n\n**来源** NSAG · 配置说明", o.request(d).Text)
	d.Text = "如果尚未备份，请先导出配置。〔nsag · 备份.md〕"
	require.Contains(t, o.request(d).Text, "如果尚未备份，请先导出配置。")
}

func TestComposedMarkdownSeparatesDenseProseWithoutRewriting(t *testing.T) {
	const intro = "**先核对两台设备的接线。**"
	const footer = "〔nsag · 热备.md〕"
	const quote = "界面上有“未同步。请检查心跳。”的提示。"
	long := strings.Repeat("核对两端业务口、管理口和心跳口的用途，再复测同一项业务。", 10)
	body := intro + long + quote + long
	render := func(text string) string {
		return groupMarkdown(aftersales.Delivery{Composed: true, Text: text + footer})
	}
	got := render(body)
	require.True(t, strings.HasPrefix(got, intro+"\n\n"))
	require.Greater(t, strings.Count(got, "\n\n"), 4)
	require.Contains(t, got, quote)
	require.Equal(t, body+"**来源** NSAG · 热备", strings.ReplaceAll(got, "\n", ""))
	// Optional paragraph breaks must not block a previously fitting reply.
	original := body + "\n\n**来源** NSAG · 热备"
	payload, err := json.Marshal(map[string]any{"msgtype": "markdown", "markdown": map[string]string{"title": groupTitle(original), "text": original}})
	require.NoError(t, err)
	small := options{maxBytes: len(payload), maxMentions: 1}
	req := small.request(aftersales.Delivery{Composed: true, Text: body + footer})
	require.NoError(t, req.ValidatePayload())
	require.Equal(t, original, req.Text)
	for _, text := range []string{intro + " 简短说明。", intro + "\n\n1. " + long, intro + "\n\n```text\n" + long + "\n```"} {
		require.Equal(t, text+"\n\n**来源** NSAG · 热备", render(text))
	}
}

func TestComposedMarkdownSeparatesAdjacentChineseSentences(t *testing.T) {
	const lead = "**本机优先评估受控管理通道。**请限定维护时段。"
	const other = "**访问另一台管理台不必预设反代。**先核对实际需求。"
	const block = "\n\n```text\n**示例。**请原样保留\n```"
	d := aftersales.Delivery{Composed: true, Text: lead + "\n\n" + other + block + "〔nsag · 运维.md〕"}
	rendered := groupMarkdown(d)
	var html bytes.Buffer
	require.NoError(t, goldmark.Convert([]byte(rendered), &html))
	require.Contains(t, html.String(), "<strong>本机优先评估受控管理通道。</strong>")
	require.Contains(t, html.String(), "<strong>访问另一台管理台不必预设反代。</strong>")
	require.Contains(t, rendered, block)
	require.Equal(t, lead+"\n\n"+other+block+"\n\n**来源** NSAG · 运维", composedMarkdown(d, true))
}

func TestComposedMarkdownPreservesDiagnosisAndOneSource(t *testing.T) {
	const lead = "有一条回复的投递状态未知，以下是上次确认已送达的步骤。"
	const answer = "**先核对响应内容。状态码 `200` 并不能说明返回的是图片。**\n\n" +
		"1. 查看 `Content-Type` 和重定向记录。\n2. 核对同一次请求的响应开头。\n\n" +
		"```text\nContent-Type: text/html\n  Cache-Control: no-cache\n\nX-Trace: A_B\n```\n\n" +
		"**影响与回退** 只验证目标资源，无效时恢复原值。"
	const source = "〔nsag · 代理排查.md、日志说明.MD〕"
	o := options{maxBytes: 4096}
	for _, prefix := range []string{"", lead + "\n"} {
		d := aftersales.Delivery{Composed: true, Text: strings.ReplaceAll(prefix+answer+source, "\n", "\r\n"), Footer: "仅供核对"}
		want := answer + "\n\n**来源** NSAG · 代理排查、日志说明\n\n**提示** 仅供核对"
		if prefix != "" {
			want = lead + "\n\n" + want
		}
		req := o.request(d)
		require.Equal(t, want, req.Text)
		require.Empty(t, req.AtUserIDs)
		require.NoError(t, o.validateDelivery(d))
		limited := options{maxBytes: len(req.Text)}
		require.Error(t, limited.validateDelivery(d))
	}
}

func TestComposedClientComparisonKeepsOneSourceBlock(t *testing.T) {
	const answer = "**OneConnect** 记录连接提示。\n\n**SSLClient** 记录主日志。"
	const docs = "oneconnect · Windows与Linux运行日志、sslclient · Windows日志与组件证据"
	d := aftersales.Delivery{Composed: true, Text: answer + "〔nsag · " + docs + "〕"}
	o := options{maxBytes: 4096}
	require.NoError(t, o.validateDelivery(d))
	req := o.request(d)
	require.Equal(t, answer+"\n\n**来源** NSAG · "+docs, req.Text)
	require.Empty(t, req.AtUserIDs)
}

func TestComposedMarkdownOnlyEnablesSupportedFormatting(t *testing.T) {
	const source = "〔nsag · 排查手册.md〕"
	for _, fence := range []string{"```", "```text", "```plaintext", "```shell", "```sh", "```bash"} {
		body := "1. **检查** `proxy_set_header`\n\n" + fence + "\n  location /app {\n    proxy_buffering off;\n  }\n```"
		got := groupMarkdown(aftersales.Delivery{Composed: true, Text: body + "\n" + source})
		require.Equal(t, body+"\n\n**来源** NSAG · 排查手册", got)
	}
	for _, unsafe := range []string{
		"**检查 @all** [外站](https://example.org) ![图片](https://example.org/x) <img src=x> &#64;all",
		"`@all <img> https://example.org`",
		"```text\n@all <img> https://example.org\n```",
		"```ruby\n@all <img> https://example.org\n```",
		"```text\n@all <img> https://example.org",
	} {
		d := aftersales.Delivery{Composed: true, Text: unsafe + source, Footer: "@all"}
		got := groupMarkdown(d)
		for _, forbidden := range []string{"@", "&#64;", "<img", "](", "https://", "```ruby"} {
			require.NotContains(t, got, forbidden)
		}
		require.Equal(t, 0, strings.Count(got, "```")%2)
		require.True(t, strings.HasSuffix(got, "**来源** NSAG · 排查手册\n\n**提示** ＠all"))
	}
}

func TestComposedMarkdownPreservesVerifiedComparisonTable(t *testing.T) {
	const lead = "**结论** 核对以下四项。"
	const follow = "继续按实际结果复测。"
	const table = "| 检查项 | 当前状态 | 操作 | 验证 |\n" +
		"| --- | :---: | ---: | --- |\n" +
		"| **代理地址** | `host_name` | 核对 A\\|B | `x\\|y` |\n" +
		"| 响应 | **未确认** | @all [资料](https://example.org) | <img src=x> |"
	d := aftersales.Delivery{Composed: true, Text: lead + "\n" + table + "\n" + follow + "〔nsag · 排查手册.md〕"}
	for _, rendered := range []string{groupMarkdown(d), composedMarkdown(d, true)} {
		require.Contains(t, rendered, lead+"\n\n| 检查项 | 当前状态 | 操作 | 验证 |\n| --- | :---: | ---: | --- |\n")
		require.Contains(t, rendered, "| **代理地址** | `host_name` | 核对 A\\|B | `x\\|y` |\n")
		require.NotContains(t, rendered, "｜")
		require.Contains(t, rendered, "\n\n"+follow+"\n\n**来源** NSAG · 排查手册")
		require.NotContains(t, rendered, "@all")
		require.NotContains(t, rendered, "https://")
		require.NotContains(t, rendered, "<img")
		var html bytes.Buffer
		require.NoError(t, goldmark.New(goldmark.WithExtensions(extension.Table)).Convert([]byte(rendered), &html))
		require.Contains(t, html.String(), "<table>")
		require.Contains(t, html.String(), "<strong>代理地址</strong>")
		require.Contains(t, html.String(), "<strong>未确认</strong>")
		require.Contains(t, html.String(), "<code>host_name</code>")
		require.Contains(t, html.String(), "<code>x|y</code>")
		require.Contains(t, html.String(), "核对 A|B")
		require.NotContains(t, html.String(), "<img")
		require.NotContains(t, html.String(), "<a ")
	}
}

func TestComposedMarkdownPreservesCommonVerifiedFormats(t *testing.T) {
	body := "## **现场检查** ##\n" +
		"核对 **代理策略** 和 __响应状态__。\n" +
		"### 验证步骤\n" +
		"1. 查看 `Content-Type`。\n" +
		"   - 核对主机。\n" +
		"     继续记录主机日志。\n" +
		"   + 核对备机。\n" +
		"2. 复测目标资源。\n" +
		"以下是补充项目。\n" +
		"* 核对证书。\n" +
		"  1. 查看编号。\n" +
		"  2. 核对到期时间。\n" +
		"\n```powershell\nGet-Item test.txt\n```\n" +
		"### 当前状态\n" +
		"| 检查项 | 结果 |\n| --- | --- |\n| **代理** | __已核对__ |"
	d := aftersales.Delivery{Composed: true, Text: body + "〔nsag · 排查手册.md〕"}
	for _, rendered := range []string{groupMarkdown(d), composedMarkdown(d, true)} {
		require.Contains(t, rendered, "## **现场检查**\n\n核对 **代理策略** 和 **响应状态**。\n\n### 验证步骤\n\n")
		require.Contains(t, rendered, "1. 查看 `Content-Type`。\n   - 核对主机。\n     继续记录主机日志。\n   - 核对备机。\n2. 复测目标资源。\n\n以下是补充项目。\n\n- 核对证书。\n  1. 查看编号。\n  2. 核对到期时间。")
		require.Contains(t, rendered, "```powershell\nGet-Item test.txt\n```\n\n### 当前状态\n\n| 检查项 | 结果 |")
		require.Equal(t, "现场检查", groupTitle(rendered))
		var html bytes.Buffer
		require.NoError(t, goldmark.New(goldmark.WithExtensions(extension.Table)).Convert([]byte(rendered), &html))
		require.Contains(t, html.String(), "<h2><strong>现场检查</strong></h2>")
		require.Contains(t, html.String(), "<h3>验证步骤</h3>")
		require.Contains(t, html.String(), "<strong>代理策略</strong>")
		require.Contains(t, html.String(), "<strong>响应状态</strong>")
		require.Contains(t, html.String(), "<code>Content-Type</code>")
		require.Contains(t, html.String(), "<ol>\n<li>查看 <code>Content-Type</code>。\n<ul>")
		require.Contains(t, html.String(), "<li>核对证书。\n<ol>")
		require.Contains(t, html.String(), "继续记录主机日志。")
		require.Contains(t, html.String(), "<pre><code class=\"language-powershell\">Get-Item test.txt")
		require.Contains(t, html.String(), "<table>")
		require.Contains(t, html.String(), "<strong>已核对</strong>")
	}
}

func TestComposedMarkdownValidHeadingLevelsAndLiteralMarkers(t *testing.T) {
	for i, heading := range []string{"#", "##", "###", "####", "#####", "######"} {
		d := aftersales.Delivery{Composed: true, Text: heading + " 标题 **内容** " + heading + "〔nsag · 手册.md〕"}
		rendered := groupMarkdown(d)
		require.True(t, strings.HasPrefix(rendered, heading+" 标题 **内容**\n\n"))
		require.Equal(t, "标题 内容", groupTitle(rendered))
		var html bytes.Buffer
		require.NoError(t, goldmark.Convert([]byte(rendered), &html))
		level := string(rune('1' + i))
		require.Contains(t, html.String(), "<h"+level+">标题 <strong>内容</strong></h"+level+">")
	}
	body := "####### 不是标题\n#缺少间隔\n普通字段 proxy__set_header__value；__ 空白 __；未闭合 __片段。\n" +
		"## 检查 @all [外站](https://example.org) <img src=x>\n- @all [外站](https://example.org) <img src=x>"
	d := aftersales.Delivery{Composed: true, Text: body + "〔nsag · 手册.md〕"}
	rendered := groupMarkdown(d)
	require.Contains(t, rendered, `\#\#\#\#\#\#\# 不是标题`)
	require.Contains(t, rendered, `\#缺少间隔`)
	require.Contains(t, rendered, `proxy\_\_set\_header\_\_value`)
	for _, forbidden := range []string{"@all", "https://", "<img", "**set_header**", "** 空白 **"} {
		require.NotContains(t, rendered, forbidden)
	}
	var html bytes.Buffer
	require.NoError(t, goldmark.Convert([]byte(rendered), &html))
	require.NotContains(t, html.String(), "<h7>")
	require.NotContains(t, html.String(), "<h1>")
	require.Contains(t, html.String(), "proxy__set_header__value")
	require.Contains(t, html.String(), "<h2>检查 ＠all 外站")
	require.NotContains(t, html.String(), "<a ")
	require.NotContains(t, html.String(), "<img")
}

func TestComposedMarkdownNormalizesStandaloneListIndentOnly(t *testing.T) {
	body := "先检查以下项目。\n    - 主项\n      - 子项\n        补充说明\n    - 第二项"
	rendered := groupMarkdown(aftersales.Delivery{Composed: true, Text: body + "〔nsag · 手册.md〕"})
	require.Contains(t, rendered, "先检查以下项目。\n\n- 主项\n  - 子项\n    补充说明\n- 第二项")
	var html bytes.Buffer
	require.NoError(t, goldmark.Convert([]byte(rendered), &html))
	require.Contains(t, html.String(), "<li>主项\n<ul>")
	require.Contains(t, html.String(), "补充说明")
	require.Contains(t, html.String(), "<li>第二项</li>")
	require.NotContains(t, html.String(), "<pre>")
}

func TestComposedMarkdownTableDetectionKeepsOtherPipesLiteral(t *testing.T) {
	const valid = "| A | B |\n| --- | --- |\n| 1 | 2 |"
	for _, body := range []string{
		"普通描述 A|B",
		"| A | B | C |\n| --- | --- |\n| 1 | 2 |",
		"| A | B |\n| --- | --- |\n| 1 | 2 | 3 |",
		"| A | B |\n| --- | --- |\n| `x|y` | 2 |",
		"| A | B |\n| --- | --- |\n| `x|y` |",
		"| A | B |\n| --- | --- |",
		"```ruby\n" + valid + "\n```",
		"~~~\n" + valid + "\n~~~",
		"```text\n" + valid,
	} {
		rendered := groupMarkdown(aftersales.Delivery{Composed: true, Text: body + "〔nsag · 排查手册.md〕"})
		require.Contains(t, rendered, "\\|")
		var html bytes.Buffer
		require.NoError(t, goldmark.New(goldmark.WithExtensions(extension.Table)).Convert([]byte(rendered), &html))
		require.NotContains(t, html.String(), "<table>", body)
	}
	body := "```text\n" + valid + "\n```\n\nA|B"
	rendered := groupMarkdown(aftersales.Delivery{Composed: true, Text: body + "〔nsag · 排查手册.md〕"})
	require.Contains(t, rendered, "```text\n"+valid+"\n```")
	require.Contains(t, rendered, "A\\|B")
	var html bytes.Buffer
	require.NoError(t, goldmark.New(goldmark.WithExtensions(extension.Table)).Convert([]byte(rendered), &html))
	require.NotContains(t, html.String(), "<table>")
}

func TestDingTalkDemoReplyStyleAndRecipients(t *testing.T) {
	o := options{maxBytes: 4096, maxMentions: 3}
	body := "**先核对两端。**\n\n- 核对主机。\n- 核对备机。\n\n```shell\nip rule show\n```"
	d := aftersales.Delivery{Composed: true, Text: body + "〔nsag · 路由说明〕", ReplyToUserID: "asker"}
	req := o.request(d)
	require.Equal(t, "先核对两端。", req.Title)
	require.Equal(t, body+"\n\n**来源** NSAG · 路由说明", req.Text)
	require.Equal(t, []string{"asker"}, req.AtUserIDs)
	require.False(t, req.MentionAfterText)
	require.NoError(t, o.validateDelivery(d))
	d.Composed, d.ComposedBody = false, d.Text
	d.Text += "\n\nnsag 需要研发协助\n现象　主备异常\n请协助　核对路由。"
	d.ProductID, d.AtUserIDs = "nsag", []string{"dev"}
	req = o.request(d)
	require.Contains(t, req.Text, body+"\n\n**来源** NSAG · 路由说明")
	require.Equal(t, []string{"dev"}, req.AtUserIDs)
	require.Equal(t, "asker", req.ReplyToUserID)
	require.True(t, req.MentionAfterText)
	require.NoError(t, o.validateDelivery(d))
	o.maxMentions = 1
	req = o.request(d)
	require.Equal(t, "asker", req.ReplyToUserID, "never silently omit the requester")
	require.Equal(t, []string{"dev"}, req.AtUserIDs)
	require.Error(t, o.validateDelivery(d), "the domain must budget both required recipients before handoff")
}

func TestComposedMarkdownNeedsOneVerifiedSource(t *testing.T) {
	for _, body := range []string{"**未核实**", "**未核实**〔nsag · 未核实〕〔nsag · 手册.md〕"} {
		got := groupMarkdown(aftersales.Delivery{Composed: true, Text: body})
		require.NotContains(t, got, "**未核实**")
		require.NotContains(t, got, "**来源**")
	}
	got := groupMarkdown(aftersales.Delivery{Text: "**普通文字**\n`参数`"})
	require.Equal(t, "\\*\\*普通文字\\*\\*\n\n\\`参数\\`", got)
}

func TestMissingReleaseSourceStatusIsDeliverable(t *testing.T) {
	const body = "**NSAG 7.0.28.4 已确认版本，但该版本尚未配置对应的已核实源码快照。**\n\n无法给出该安装版本的准确源码文件和行号。可按该版本已发布的资料核对功能入口，或补齐实际安装构建对应的源码提交后再查证。〔nsag · 产品中心版本及源码绑定〕"
	o := options{maxBytes: 4096, maxMentions: 3}
	d := aftersales.Delivery{Composed: true, Text: body}
	require.NoError(t, o.validateDelivery(d))
	require.Contains(t, o.request(d).Text, "尚未配置对应的已核实源码快照")
	require.Contains(t, o.request(d).Text, "**来源** NSAG · 产品中心版本及源码绑定")
	require.Empty(t, o.request(d).AtUserIDs)
	withoutSource := d
	withoutSource.Text = strings.Split(body, "〔")[0]
	require.Error(t, o.validateDelivery(withoutSource))
}

func TestComposedIndependentProductsDelivery(t *testing.T) {
	const retry = "有一条回复的投递状态未知，以下是上次确认已送达的步骤。"
	const nsag = "**NSAG 登录超时。**请核对响应时间。\n\n1. 记录 `状态码`。"
	const aisg = "**AISG：转发异常。**\n\n请核对上游响应。"
	const first = nsag + "〔nsag · 登录.md〕"
	const second = aisg + "〔aisg · 转发.md、日志.TXT〕"
	const nsagSource = "\n\n**来源** NSAG · 登录"
	const aisgSource = "\n\n**来源** AISG · 转发、日志"
	o := options{maxBytes: 4096}
	for _, prefix := range []string{"", retry + "\n"} {
		d := aftersales.Delivery{Composed: true, Text: strings.ReplaceAll(prefix+first+"\n\n"+second, "\n", "\r\n"), Footer: "仅供核对"}
		require.NoError(t, o.validateDelivery(d))
		want := strings.ReplaceAll(prefix, "\n", "\n\n") + strings.Replace(nsag, "**请", "**\n\n请", 1) + nsagSource + "\n\n" + aisg + aisgSource + "\n\n**提示** 仅供核对"
		require.Equal(t, want, o.request(d).Text)
		compact := strings.Replace(want, "**\n\n请核对响应", "**请核对响应", 1)
		encoded, err := json.Marshal(map[string]any{"msgtype": "markdown", "markdown": map[string]string{"title": groupTitle(compact), "text": compact}})
		require.NoError(t, err)
		small := options{maxBytes: len(encoded)}
		require.NoError(t, small.validateDelivery(d))
		require.Equal(t, compact, small.request(d).Text)
		small.maxBytes--
		require.Error(t, small.validateDelivery(d))
	}
	d := aftersales.Delivery{Composed: true, Text: second + "\n\n" + first}
	require.True(t, strings.HasPrefix(o.request(d).Text, aisg+aisgSource+"\n\n**NSAG "))
}

func TestComposedUnavailableProductDelivery(t *testing.T) {
	const answer = "**请核对管理页面的访问时间和浏览器响应状态，确认实际请求是否到达网关。**"
	const gap = "\n\nAISG 资料暂不可用，尚未核实对应问题。请稍后单独重试。"
	o := options{maxBytes: 4096}
	for _, question := range []string{"", "\n\n请补充 AISG 的完整错误提示。"} {
		d := aftersales.Delivery{Composed: true, Text: answer + "〔nsag · 访问核对〕" + gap + question, Footer: "仅供核对"}
		require.NoError(t, o.validateDelivery(d))
		want := answer + "\n\n**来源** NSAG · 访问核对" + gap + question + "\n\n**提示** 仅供核对"
		require.Equal(t, want, o.request(d).Text)
		require.Equal(t, want, composedMarkdown(d, true))
	}
	d := aftersales.Delivery{Composed: true, Text: answer + "〔nsag · 访问核对〕" + gap + "\n\n请补充 **提示** [详情](https://example.org) @all"}
	require.True(t, strings.HasSuffix(o.request(d).Text, "\n\n请补充 \\*\\*提示\\*\\* 详情 ＠all"))
	link := fixtureLink()
	d.Link = &link
	require.Contains(t, o.request(d).Text, "("+link.URL+")\n\n**来源** NSAG · 访问核对"+gap)
}

func TestComposedUnansweredProduct(t *testing.T) {
	const answer = "**NSAG 登录超时**\n\n请记录发生时间。"
	const source = "〔nsag · 登录核对〕"
	const missing = "\n\nAISG 的问题本轮尚未核实，请单独追问。"
	o := options{maxBytes: 4096}
	d := aftersales.Delivery{Composed: true, Text: answer + source + missing}
	require.NoError(t, o.validateDelivery(d))
	require.Equal(t, answer+"\n\n**来源** NSAG · 登录核对"+missing, o.request(d).Text)
	for _, invalid := range []string{
		answer + source + missing + "\n\n另发通知",
		answer + source + strings.Replace(missing, "AISG", "NSAG", 1),
		"**AISG 现场**" + source + missing,
		"**未注明产品**" + source + missing,
	} {
		d.Text = invalid
		require.Error(t, o.validateDelivery(d))
	}
}

func TestComposedProductSectionsRejectInvalidBoundaries(t *testing.T) {
	const first = "**NSAG 登录异常。**〔nsag · 登录〕"
	const second = "**AISG 转发异常。**〔aisg · 转发〕"
	const gap = "AISG 资料暂不可用，尚未核实对应问题。请稍后单独重试。"
	o := options{maxBytes: 4096, maxMentions: 1, publishedImages: "/approved.json"}
	for _, body := range []string{
		first + second, first + "\n" + second, first + "\n\n" + first,
		"**登录异常。**〔nsag · 登录〕\n\n" + second,
		first + "\n\n**NSAG 转发异常。**〔aisg · 转发〕",
		first + "\n\n**AISG706 转发异常。**〔aisg · 转发〕",
		first + "\n\n**AISG 转发异常。**\n\n**来源** 其他手册〔aisg · 转发〕",
		first + "\n\n**AISG 转发异常。**〔aisg · 2026-12-20〕",
		first + "\n\n" + second + "\n\n**X 问题。**〔x · 手册〕",
		first + "\n\n请补充完整错误提示。", first + "\n\n" + gap + "追加。",
		first + "\n\n" + strings.Replace(gap, "AISG", "NSAG", 1),
		first + "\n\n" + gap + "\n\n" + second,
		first + "\n\n" + gap + "\n\n" + gap,
	} {
		d := aftersales.Delivery{Composed: true, Text: body, Footer: "仅供核对"}
		require.Empty(t, o.request(d).Text, body)
		require.Error(t, o.validateDelivery(d), body)
	}
	const valid = first + "\n\n" + second
	link := fixtureLink()
	for _, d := range []aftersales.Delivery{
		{Composed: true, Text: valid, Link: &link},
		{Composed: true, Text: valid, Images: [][]byte{{1}}},
		{Composed: true, Text: valid, ProductID: "nsag", AtUserIDs: []string{"staff"}},
	} {
		require.Error(t, o.validateDelivery(d))
	}
}

func TestLocationAndProgressKeepTheExactIdentifiers(t *testing.T) {
	o := options{maxBytes: 4096}
	location := "NSAG 7.0.29.2 · console · 提交 e6322dc576d0 · format.ts 第 246 行"
	warning := "以上仅为关键词命中的源码位置，无法据此确认功能或故障原因。"
	d := aftersales.Delivery{Text: location + "\n" + warning}
	require.Equal(t, "**源码定位** NSAG 7.0.29.2 · console\n\n**位置** format.ts 第 246 行\n\n"+
		"**提交** e6322dc576d0\n\n**说明** "+warning, o.request(d).Text)
	const id = "7cdd3a00-2293-43fb-a0fe-961ef1cac525"
	d.Text = "NSAG nsag-1 · 钉钉已受理，尚未登记解决〔" + id + "〕"
	req := o.request(d)
	require.Equal(t, "**NSAG · 转研进度**\n\n**状态** 钉钉已受理，尚未登记解决\n\n**关联记录**\n\n"+id, req.Text)
	require.NotContains(t, req.Text, "nsag-1")
}

func TestDingTalkProgressKeepsVerifiedLabels(t *testing.T) {
	const first = "7cdd3a00-2293-43fb-a0fe-961ef1cac525"
	const second = "8cdd3a00-2293-43fb-a0fe-961ef1cac526"
	const accepted = "钉钉已受理，尚未登记解决"
	o := options{maxBytes: 4096, maxMentions: 1}
	for _, labels := range [][2]string{{"", ""}, {" 主机", " 备机"}, {" 事项 1", " 事项 2"}} {
		body := "NSAG" + labels[0] + " · " + accepted + "〔" + first + "〕"
		want := "**NSAG" + labels[0] + " · 转研进度**\n\n**状态** " + accepted + "\n\n**关联记录**\n\n" + first
		if labels[1] != "" {
			body += "\nNSAG" + labels[1] + " · 等待发送〔" + second + "〕"
			want += "\n\n**NSAG" + labels[1] + " · 转研进度**\n\n**状态** 等待发送\n\n**关联记录**\n\n" + second
		}
		d := aftersales.Delivery{Text: body}
		req := o.request(d)
		require.Equal(t, want, req.Text, labels)
		require.Empty(t, req.AtUserIDs)
		require.NoError(t, o.validateDelivery(d))
	}
}

func TestFormattingNeverCreatesRecipients(t *testing.T) {
	o := options{maxBytes: 4096, maxMentions: 2}
	d := aftersales.Delivery{ProductID: "nsag", AtUserIDs: []string{"a", "b"},
		Text: "nsag 需要研发协助\n现象　@all 核对 &#64;everyone\n已查　**已经解决**\n请协助　@bad\n关联记录　record", Footer: "仅供测试 @all"}
	req := o.request(d)
	require.Equal(t, d.AtUserIDs, req.AtUserIDs)
	require.True(t, strings.HasPrefix(req.Text, "**NSAG · 需要研发协助**\n\n"))
	require.NotContains(t, req.Text, "@")
	require.NotContains(t, req.Text, "&#64;")
	require.NotContains(t, req.Text, "**已经解决**")
	require.Contains(t, req.Text, "**现象** ＠all")
	require.Contains(t, req.Text, "\n\n**请协助** ＠bad")
	require.True(t, strings.HasSuffix(req.Text, "\n\n**提示** 仅供测试 ＠all"))
	d = aftersales.Delivery{Text: "请补充现场版本号。@abc"}
	require.Empty(t, o.request(d).AtUserIDs)
	require.NotContains(t, o.request(d).Text, "@")
}

func TestOriginalGroupDispatch(t *testing.T) {
	o := options{maxBytes: 512, maxMentions: 2}
	d := aftersales.Delivery{ProductID: "nsag", ChatID: "room", Webhook: "secret-url", Text: "请核对策略", AtUserIDs: []string{"a", "b"}}
	var calls int
	var receipt dingtalk.SupportReceipt
	send := o.sender(func(_ context.Context, req dingtalk.SupportDelivery) (dingtalk.SupportReceipt, error) {
		calls++
		require.Equal(t, d.Webhook, req.Webhook)
		require.Equal(t, d.Text, req.Text)
		require.ElementsMatch(t, d.AtUserIDs, req.AtUserIDs)
		if receipt.Status == "sent" {
			return receipt, nil
		}
		return receipt, errors.New("secret-upstream-error")
	})
	for _, status := range []string{"sent", "failed", "unknown"} {
		receipt = dingtalk.SupportReceipt{Status: status, MessageID: "m"}
		got := send(t.Context(), d)
		require.Equal(t, status, got.Status)
		require.NotContains(t, got.Reason, "secret")
	}
	require.Equal(t, 3, calls)
	for _, bad := range []aftersales.Delivery{
		{Text: "消息", ProductID: "nsag"},
		{Text: "消息", AtUserIDs: []string{"someone"}},
		{Text: "消息", ProductID: "nsag", AtUserIDs: []string{"a", "b", "c"}},
	} {
		require.Error(t, o.validateDelivery(bad))
		require.Equal(t, "blocked", send(t.Context(), bad).Status)
	}
	require.Equal(t, 3, calls)
	actual := o.sender(dingtalk.SendSupportReply)
	got := actual(t.Context(), d)
	require.Equal(t, "blocked", got.Status)
	require.Equal(t, "invalid_webhook", got.Reason)
}

func TestGroupDispatchDistinguishesUnsupportedImagesFromOversizedText(t *testing.T) {
	o := options{maxBytes: 512, maxMentions: 2}
	send := o.sender(func(context.Context, dingtalk.SupportDelivery) (dingtalk.SupportReceipt, error) {
		t.Fatal("blocked payload reached the channel")
		return dingtalk.SupportReceipt{}, nil
	})
	withImage := aftersales.Delivery{Text: "消息", Images: [][]byte{{42}}}
	require.EqualError(t, o.validateDelivery(withImage), "image_unsupported")
	require.Equal(t, aftersales.Confirmation{Status: "blocked", Reason: "image_unsupported"}, send(t.Context(), withImage))
	tooLong := aftersales.Delivery{Text: strings.Repeat("a", 513)}
	require.Equal(t, aftersales.Confirmation{Status: "blocked", Reason: "message_limit"}, send(t.Context(), tooLong))
}

func TestGroupDispatchApprovedImages(t *testing.T) {
	o := options{maxBytes: 512, maxMentions: 2, publishedImages: "/approved.json"}
	d := aftersales.Delivery{
		Text: "已核实", Images: [][]byte{{1}, {2}}, ProductID: "nsag", AtUserIDs: []string{"staff"},
		Webhook: "https://oapi.dingtalk.com/robot/sendBySession?session=test", Expiry: time.Now().Add(time.Minute).UnixMilli(),
	}
	uploads, posts := 0, 0
	prepare := o.prepareImages(func(_ context.Context, images [][]byte) ([]string, error) {
		uploads++
		require.Equal(t, d.Images, images)
		return []string{"@first", "@second"}, nil
	})
	send := o.sender(func(_ context.Context, req dingtalk.SupportDelivery) (dingtalk.SupportReceipt, error) {
		posts++
		require.Equal(t, []string{"@first", "@second"}, req.MediaIDs)
		require.Equal(t, d.AtUserIDs, req.AtUserIDs)
		require.Equal(t, d.Text, req.Text)
		return dingtalk.SupportReceipt{Status: "sent"}, nil
	})
	bad := d
	bad.Webhook = "https://example.invalid/other"
	_, err := prepare(t.Context(), bad)
	require.ErrorIs(t, err, aftersales.ErrInvalidWebhook)
	require.Zero(t, uploads)
	require.Equal(t, "blocked", send(t.Context(), d).Status)
	require.NoError(t, o.validateDelivery(d))
	d.MediaIDs, err = prepare(t.Context(), d)
	require.NoError(t, err)
	require.Equal(t, 1, uploads)
	require.Equal(t, "sent", send(t.Context(), d).Status)
	bad = d
	bad.Images = nil
	require.Equal(t, "blocked", send(t.Context(), bad).Status)
	d.MediaIDs = []string{"@first"}
	require.Equal(t, "blocked", send(t.Context(), d).Status)
	require.Equal(t, 1, posts)
}
