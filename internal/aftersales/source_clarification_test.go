package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestSourceClarificationRequiresEvidence(t *testing.T) {
	const followUp = "请提供现场报错原文？"
	for _, tc := range []struct {
		name, lookup, claim string
	}{
		{"skipped", "none", "已查过 main 分支最新源码。"},
		{"wrong-branch", "hidden", "已查过 main 分支最新源码。"},
		{"right-branch", "matched", "已查过 main 分支最新源码。"},
		{"not-pulled", "unavailable", "已在线拉取并核对最新源码。"},
		{"snapshot-is-not-live", "matched", "已查过 main 分支最新源码。"},
		{"invented-location", "matched", "LoginCheck 位于 forged.ts 第 93 行。"},
		{"normal-question", "none", ""},
		{"normal-question-with-hit", "matched", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance, c.Knowledge = pair(t), true, fixture(t)
			c.Products[0].Resources = []catalog.Resource{{
				Kind: "repository", Ref: "console", Scope: catalog.Scope{All: true},
				GitURL: "https://git.example.test/product/console.git", GitRef: "refs/heads/dev",
			}}
			// A saved binding can be offered before its first successful pull.
			require.NoError(t, c.BindReleaseSource(t.TempDir(), 1))
			question := "NSAG 请查 console 仓库源码定位 LoginCheck。"
			if tc.name == "right-branch" || tc.name == "wrong-branch" {
				question = fixtureQuestions(t, "SYN-20261220-SOURCE-BRANCH-001")[0]
			}
			if tc.name == "right-branch" {
				c.Products[0].Resources[0].GitRef = "refs/heads/main"
			}
			if tc.lookup == "matched" {
				c.ProductSource = func(_ context.Context, _ string, r catalog.Resource, _ catalog.Module, term string) (string, []source.Location, error) {
					require.Equal(t, c.Products[0].Resources[0].GitRef, r.GitRef)
					require.Equal(t, "LoginCheck", term)
					return strings.Repeat("a", 40), []source.Location{{File: "session.ts", Line: 24}}, nil
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				draft := ask("affected_object", tc.claim+followUp)
				if tc.lookup == "none" {
					return draft, nil
				}
				if tc.lookup == "hidden" {
					raw, _ := callTool(t, in.MCP, in.MCP.Token, "query_repository", map[string]any{
						"product_id": "nsag", "repository_ref": "console", "query": "LoginCheck",
					})
					require.Contains(t, raw, "tool not found")
					return draft, nil
				}
				raw := toolResult(t, in, "query_repository", map[string]any{
					"product_id": "nsag", "repository_ref": "console", "query": "LoginCheck",
				})
				if tc.lookup == "unavailable" {
					require.Equal(t, "error", raw)
					return draft, nil
				}
				var result struct {
					Evidence []struct {
						ID string `json:"evidence_id"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &result))
				require.Len(t, result.Evidence, 1)
				reply := guide(result.Evidence[0].ID)
				reply.AnswerItems = append(reply.AnswerItems, draft.AnswerItems...)
				return reply, nil
			})
			s := open(t, c)
			receive(t, s, message("source", "alice", question, 100))
			process(t, s)
			body := deliver(t, s, "sent").Text
			if tc.lookup == "matched" {
				require.Contains(t, body, "console · 提交 aaaaaaaaaaaa · session.ts 第 24 行")
				require.Contains(t, body, "未在线核实")
			} else {
				require.NotContains(t, body, " · 提交 ")
			}
			if tc.lookup == "hidden" {
				require.Contains(t, body, "分支")
				require.NotContains(t, body, "报错原文")
			}
			if tc.claim == "" {
				require.Contains(t, body, followUp)
				return
			}
			require.NotContains(t, body, tc.claim)
			require.NotContains(t, body, "forged.ts")
			if tc.lookup != "matched" {
				require.Regexp(t, "报错原文|未核实|未能|无法|未查询|没有可核实", body)
			}
		})
	}
}
