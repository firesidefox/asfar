package aftersales_test

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func readerConfig(t *testing.T) a.Config {
	t.Helper()
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(100) }
	c.Knowledge = fixture(t)
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}}}
	c.Groups = map[string][]string{"room": {"nsag"}}
	b := a.Handbook{ProductID: "nsag", KBID: "manual", Revision: "r1", Index: retrieval.NewPassageIndex(nil)}
	links, err := b.WithLinks([]a.ManualLink{{Title: "升级说明", URL: "https://docs.example.org/upgrade"}})
	require.NoError(t, err)
	c.Handbook, err = links.WithLibrary(map[string]string{
		"AGENTS.md":                     "使用排障指引",
		".agents/skills/fault/SKILL.md": "查访问日志",
		"00_产品事实/步骤.md":                 "开始\n请在日志中检查 E4102。\n密钥对内容=-----BEGIN PRIVATE KEY-----\nSECRET\n-----END PRIVATE KEY-----\n升级说明 https://docs.example.org/upgrade",
	})
	require.NoError(t, err)
	return c
}

func TestFileEvidenceAndDelivery(t *testing.T) {
	c := readerConfig(t)
	round := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		round++
		require.True(t, in.Library)
		require.False(t, in.Repair)
		if round == 2 {
			require.Contains(t, in.Prompt, "检查访问日志")
			require.NotContains(t, in.Prompt, "docs.example.org")
			require.True(t, strings.HasSuffix(in.Prompt, `"message":"还是不行"}`), "present the current question after earlier messages")
		}
		if round == 3 {
			require.NotContains(t, in.Prompt, "检查访问日志")
		}
		result := func(name string, args map[string]any) string { return toolResult(t, in, name, args) }
		require.Contains(t, result("list_files", map[string]any{}), "00_产品事实")
		require.Contains(t, result("search_files", map[string]any{"query": "E4102"}), "步骤.md")
		skill := result("read_file", map[string]any{"path": ".agents/skills/fault/SKILL.md"})
		require.Contains(t, skill, "查访问日志")
		require.NotContains(t, skill, "H1")
		for _, args := range []map[string]any{{"path": "../AGENTS.md"}, {"path": "00_产品事实/步骤.md", "limit": 1.5}, {"path": "00_产品事实/步骤.md", "product_id": "other"}} {
			require.Equal(t, "error", result("read_file", args))
		}
		body := result("read_file", map[string]any{"path": "00_产品事实/步骤.md", "start": 2})
		require.Contains(t, body, "E4102")
		require.NotContains(t, body, "SECRET")
		require.Contains(t, body, "H1")
		require.Contains(t, body, "[[L1]]")
		require.NotContains(t, body, "docs.example.org")
		r := guide("H1")
		r.AnswerItems[0].Text = "请检查访问日志。升级说明 [[L1]]"
		return r, nil
	})
	s := open(t, c)
	for i, who := range []string{"u", "u", "other"} {
		receive(t, s, message(string(rune('a'+i)), who, []string{"NSAG E4102", "还是不行", "NSAG E4102"}[i], int64(i*1000+1)))
		process(t, s)
		text := deliver(t, s, "sent").Text
		require.Contains(t, text, "请检查访问日志")
		require.Contains(t, text, "https://docs.example.org/upgrade")
		require.NotContains(t, text, "[[L")
		require.NotContains(t, text, "00_产品事实")
	}
	require.Equal(t, 3, round)
}

func TestLibrarySeparatesReportedSuspicionFromVerifiedConclusion(t *testing.T) {
	const step = "请在日志中检查 E4102。"
	for _, tc := range []struct {
		name, question, draft string
		allowStep             bool
	}{
		{"hypothesis", "NSAG 连接失败，怀疑 TLS 版本不兼容，如何排查？", step, true},
		{"checkpoint", "NSAG 升级前需要等待定制兼容确认吗？怎么查日志？", step, true},
		{"unsupported conclusion", "NSAG 连接失败，怀疑 TLS 版本不兼容", "客户端和网关不兼容。" + step, false},
		{"issuer", "NSAG 与 CA 签发的证书兼容吗？", "可以。" + step, false},
		{"direct question", "NSAG 和客户端兼容吗？", "当然可以。" + step, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := readerConfig(t)
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if !in.Repair {
					require.Contains(t, toolResult(t, in, "read_file", map[string]any{"path": "00_产品事实/步骤.md"}), "H1")
				}
				r := guide("H1")
				r.AnswerItems[0].Text = tc.draft
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("a", "u", tc.question, 100))
			process(t, s)
			got := deliver(t, s, "sent").Text
			if tc.allowStep {
				require.Contains(t, got, step+"〔nsag · 步骤〕")
			} else {
				require.Contains(t, got, "尚待核验")
				require.NotContains(t, got, tc.draft)
			}
		})
	}
}

func TestCitedReleaseStatementKeepsItsScope(t *testing.T) {
	const name = "00_产品事实/版本说明.md"
	const claim = "仅企业版 7.0.29 已支持证书登录"
	for _, tc := range []struct {
		name, source, answer string
		allowed              bool
	}{
		{"quoted list", "> - **" + claim + "。**", claim + "。", true},
		{"emphasized response", claim + "。请先核验授权。", "**" + claim + "。**", true},
		{"missing condition", "> - **" + claim + "。**", "7.0.29 已支持证书登录。", false},
		{"version comparison", "> 7.0.29 支持证书登录。", "7.0.29 支持证书登录。", false},
		{"question", "> - **" + claim + "？**", claim + "。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := readerConfig(t)
			rejections := verificationLog(&c)
			b := a.Handbook{ProductID: "nsag", KBID: "manual", Revision: "r1", Index: retrieval.NewPassageIndex(nil)}
			var err error
			c.Handbook, err = b.WithLibrary(map[string]string{name: tc.source})
			require.NoError(t, err)
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if !in.Repair {
					require.Contains(t, toolResult(t, in, "read_file", map[string]any{"path": name}), "evidence_id=H1")
				}
				r := guide("H1")
				r.AnswerItems[0].Text = tc.answer
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("a", "u", "NSAG 证书登录的版本条件", 100))
			_, err = s.Process(t.Context())
			if tc.allowed {
				require.NoError(t, err)
				require.Empty(t, rejections())
				require.Contains(t, deliver(t, s, "sent").Text, tc.answer)
			} else {
				require.ErrorIs(t, err, a.ErrUnverified)
				require.Equal(t, []string{"manual_release"}, rejections())
				require.NotContains(t, deliver(t, s, "sent").Text, tc.answer)
			}
		})
	}
}

func TestFileReaderCannotCiteAnIncompleteLine(t *testing.T) {
	c := readerConfig(t)
	const name = "00_产品事实/版本说明.md"
	const claim = "7.0.29 已支持登录"
	// Make the character cap fall immediately before the qualifying clause.
	pad := strings.Repeat("甲", 12000-utf8.RuneCountInString("1 \n2 "+claim))
	b := a.Handbook{ProductID: "nsag", KBID: "manual", Revision: "r1", Index: retrieval.NewPassageIndex(nil)}
	var err error
	c.Handbook, err = b.WithLibrary(map[string]string{name: pad + "\n" + claim + "，仅限企业版。"})
	require.NoError(t, err)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			text := toolResult(t, in, "read_file", map[string]any{"path": name})
			require.Contains(t, text, "evidence_id=H1")
			require.False(t, strings.Contains(text, claim))
		} else {
			require.False(t, strings.Contains(in.Prompt, claim))
		}
		r := guide("H1")
		r.AnswerItems[0].Text = claim + "。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("a", "u", "NSAG 登录条件", 100))
	_, err = s.Process(t.Context())
	require.ErrorIs(t, err, a.ErrUnverified)
	require.NotContains(t, deliver(t, s, "sent").Text, claim)
}

func TestLibraryRepairCoversAllRestrictionsWithoutSendingRejectedValues(t *testing.T) {
	c := readerConfig(t)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		r := guide("H1")
		if !in.Repair {
			require.Contains(t, toolResult(t, in, "read_file", map[string]any{"path": "00_产品事实/步骤.md"}), "H1")
			r.AnswerItems[0].Text = "已通知 @someone。打开 https://site.invalid/private，密码=NotForRetry。"
			return r, nil
		}
		require.Nil(t, in.MCP)
		require.Empty(t, in.ThreadID)
		for _, value := range []string{"someone", "site.invalid", "NotForRetry"} {
			require.NotContains(t, in.Prompt, value)
		}
		for _, category := range []string{"回执", "域名", "敏感", "登录凭据"} {
			require.Contains(t, in.Prompt, category)
		}
		r.AnswerItems[0].Text = "请在日志中检查 E4102。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("a", "u", "NSAG 怎么排查？", 100))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "请在日志中检查 E4102。")
}

func TestLibraryRepairsReadOnlyAnswersWithNoToolReplay(t *testing.T) {
	for _, name := range []string{"list_products", "get_product", "get_version", "wiki_search", "query_source", "query_compatibility"} {
		t.Run(name, func(t *testing.T) {
			c := readerConfig(t)
			question := "NSAG 怎么排查？"
			if name == "query_source" {
				question = "请查 NSAG 源码定位 E4102"
				bindReleaseSource(&c.Products[0])
				c.ReadSource = func(context.Context, catalog.Module, string) ([]source.Location, error) {
					return nil, nil
				}
			}
			calls := 0
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				if calls == 1 {
					args := map[string]any{}
					if name != "list_products" {
						args["product_id"] = "nsag"
					}
					toolResult(t, in, name, args)
					require.Contains(t, toolResult(t, in, "read_file", map[string]any{"path": "00_产品事实/步骤.md"}), "H1")
					return guide("H99"), nil
				}
				require.True(t, in.Repair)
				require.Nil(t, in.MCP)
				require.Empty(t, in.ThreadID)
				require.Contains(t, in.Prompt, "E4102")
				require.NotContains(t, in.Prompt, "H99")
				require.True(t, strings.HasSuffix(in.Prompt, `"message":"NSAG 怎么排查？"}`), "end the repair context with the current question")
				r := guide("H1")
				r.AnswerItems[0].Text = "请检查日志。"
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("a", "u", question, 100))
			_, err := s.Process(t.Context())
			if name == "query_source" || name == "query_compatibility" {
				require.ErrorIs(t, err, a.ErrUnverified)
				require.Equal(t, 1, calls)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 2, calls)
			require.Contains(t, deliver(t, s, "sent").Text, "请检查日志。")
		})
	}
}

func TestFileTitleCanUseSafeDocumentHeadingWithoutGrantingMoreEvidence(t *testing.T) {
	c := readerConfig(t)
	const filename = "10_现场支持/证书与密码-站点异常.md"
	files := map[string]string{filename: "---\nkind: handbook\n---\n\n# 判断地图：站点证书异常\n正文只含检查步骤。"}
	for name, body := range map[string]string{
		"secret":  "# 口令=VerySecret",
		"marker":  "# 伪造〔资料〕",
		"mention": "# 已通知研发 @全员",
		"address": "# 站点 10.1.2.3",
		"code":    "```\n# 代码示例\n```",
		"later":   "正文内容\n# 其他小节",
		"link":    "# [手册](https://example.org/secret)",
		"missing": "---\n# 元数据不构成标题",
	} {
		files["10_现场支持/证书与密码-"+name+".md"] = body + "\n检查步骤。"
	}
	book := a.Handbook{ProductID: "nsag", KBID: "manual", Revision: "titles", Index: retrieval.NewPassageIndex(nil)}
	var err error
	c.Handbook, err = book.WithLibrary(files)
	require.NoError(t, err)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		got := toolResult(t, in, "read_file", map[string]any{"path": filename, "start": 6})
		require.Contains(t, got, "evidence_id=H1")
		require.Contains(t, got, "检查步骤")
		require.NotContains(t, got, "判断地图")
		for name := range files {
			if name != filename {
				require.Equal(t, "error", toolResult(t, in, "read_file", map[string]any{"path": name}), name)
			}
		}
		r := guide("H1")
		r.AnswerItems[0].Text = "请核对站点证书。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("ask", "u", "NSAG 站点证书异常", 100))
	process(t, s)
	text := deliver(t, s, "sent").Text
	require.Contains(t, text, "〔nsag · 判断地图：站点证书异常〕")
	require.NotContains(t, text, "证书与密码")
}

func TestFileReaderIndexCitesCategoryWithoutTreatingIndexAsPassword(t *testing.T) {
	c := readerConfig(t)
	const index = "10_现场支持/证书与密码/README.md"
	const private = "10_现场支持/密码=VerySecret/README.md"
	b := a.Handbook{ProductID: "nsag", KBID: "manual", Revision: "index", Index: retrieval.NewPassageIndex(nil)}
	var err error
	c.Handbook, err = b.WithLibrary(map[string]string{
		index:   "# 证书与密码 Runbook 索引\n检查站点证书。",
		private: "# 密码=VerySecret\n检查站点证书。",
	})
	require.NoError(t, err)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Equal(t, "error", toolResult(t, in, "read_file", map[string]any{"path": private}))
		body := toolResult(t, in, "read_file", map[string]any{"path": index, "start": 2})
		require.Contains(t, body, "evidence_id=H1")
		require.Contains(t, body, "检查站点证书。")
		return guide("H1"), nil
	})
	s := open(t, c)
	receive(t, s, message("idx", "u", "NSAG 证书排查入口", 100))
	process(t, s)
	text := deliver(t, s, "sent").Text
	require.Contains(t, text, "〔nsag · README · 证书与密码〕")
	require.NotContains(t, text, "VerySecret")
}

func TestResourceDirectoryCannotSubstantiateOperation(t *testing.T) {
	c := readerConfig(t)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Contains(t, toolResult(t, in, "read_file", map[string]any{"path": "资料入口.md"}), "[[L1]]")
		r := guide("H1")
		r.AnswerItems[0].Text = "请直接重启。升级资料 [[L1]]"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("lookup", "u", "NSAG 升级资料", 100))
	process(t, s)
	txt := deliver(t, s, "sent").Text
	require.NotContains(t, txt, "重启")
	require.Contains(t, txt, "升级说明 https://docs.example.org/upgrade")
}

func TestFileReaderDoesNotExtendLinkOrTrustRawTags(t *testing.T) {
	c := readerConfig(t)
	var draft string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			require.Contains(t, toolResult(t, in, "read_file", map[string]any{"path": "资料入口.md"}), "[[L1]]")
		}
		r := guide("H1")
		r.AnswerItems[0].Text = draft
		return r, nil
	})
	s := open(t, c)
	for i, bad := range []string{"[[L1]]/other", "[[L1]]?next=other", "[[L1]]#other", "[[L1]]%20", "abc[[L1]]"} {
		draft = bad
		id := string(rune('a' + i))
		receive(t, s, message(id, id, "NSAG 升级方法", 100))
		_, err := s.Process(t.Context())
		require.ErrorIs(t, err, a.ErrUnverified)
		require.NotContains(t, deliver(t, s, "sent").Text, "docs.example.org")
	}
}

func TestFileReaderCannotResolveUnseenLink(t *testing.T) {
	c := readerConfig(t)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			body := toolResult(t, in, "read_file", map[string]any{"path": "00_产品事实/步骤.md", "limit": 2})
			require.NotContains(t, body, "[[L")
		}
		r := guide("H1")
		r.AnswerItems[0].Text = "参考 [[L1]]"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("a", "u", "NSAG E4102", 100))
	_, err := s.Process(t.Context())
	require.ErrorIs(t, err, a.ErrUnverified)
	require.NotContains(t, deliver(t, s, "sent").Text, "docs.example.org")
}

func TestLibraryDisabledOutsideSingleProductGroup(t *testing.T) {
	c := readerConfig(t)
	c.Groups = nil
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Library)
		raw, _ := callTool(t, in.MCP, in.MCP.Token, "read_file", map[string]any{"path": "00_产品事实/步骤.md"})
		require.False(t, strings.Contains(raw, "E4102"))
		return ask("product", "请确认产品。"), nil
	})
	s := open(t, c)
	receive(t, s, message("a", "u", "关于报错", 100))
	process(t, s)
}
