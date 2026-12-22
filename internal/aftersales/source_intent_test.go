package aftersales_test

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/clientsource"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// Use the local NSAG mirrors, a disposable conversation and an isolated
// runtime. No source text or coordinates are sent to a model.
func TestPublishedNSAGSourceCoverage(t *testing.T) {
	root := os.Getenv("WEKNORA_GATEWAY_SOURCES_TEST_DIR")
	if root == "" {
		t.Skip("set WEKNORA_GATEWAY_SOURCES_TEST_DIR to check installed NSAG pins")
	}
	pilot := publishedPilot(t)
	for _, tc := range []struct{ name, prompt, query, status string }{
		{"module-miss", fixtureQuestions(t, "SYN-20261220-SOURCE-SCOPE-001")[0], "dispatchLogin", "no_match"},
		{"module-hit", "NSAG 7.0.29.2，请查 SPA 模块源码快照中 main 的位置。", "main", "matched"},
		{"only-kernel", fixtureQuestions(t, "SYN-20261220-SOURCE-REPO-001")[0], "main", "no_source_files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pilot(t)
			require.NoError(t, c.BindSourceSnapshots(root, ""))
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				raw := toolResult(t, in, "query_module_source", map[string]any{"product_id": "nsag", "module": "spa", "query": tc.query})
				var r struct {
					Status   string
					Coverage clientsource.Coverage
					ID       string `json:"status_evidence_id"`
					Evidence []struct {
						ID     string `json:"evidence_id"`
						Module string `json:"module_id"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &r))
				require.Equal(t, tc.status, r.Status)
				require.Equal(t, []string{"spa-kernel"}, r.Coverage.NoSourceFiles)
				require.Empty(t, r.Coverage.Unavailable)
				if tc.status == "no_source_files" {
					require.Empty(t, r.Coverage.Available)
				} else {
					require.ElementsMatch(t, []string{"spa-firewall", "spa-fw-agent", "spa-install"}, r.Coverage.Available)
				}
				if tc.status == "matched" {
					require.NotEmpty(t, r.Evidence)
					for _, e := range r.Evidence {
						require.Contains(t, r.Coverage.Available, e.Module)
					}
					return guide(r.Evidence[0].ID), nil
				}
				require.Empty(t, r.Evidence)
				require.NotEmpty(t, r.ID)
				return guide(r.ID), nil
			})
			s := open(t, c)
			receive(t, s, message("q", "one", tc.prompt, 100))
			process(t, s)
			body := deliver(t, s, "sent").Text
			require.Contains(t, body, "没有可检索的源码文本")
			require.NotContains(t, body, "7.0.29.2")
			require.Equal(t, tc.status == "matched", strings.Contains(body, "关键词命中"))
			require.Equal(t, tc.status == "no_match", strings.Contains(body, "未找到可显示的匹配位置"))
			if tc.status == "no_source_files" {
				require.Contains(t, body, "spa-kernel")
			}
		})
	}
}

func TestRepositorySelectionNeverFallsBackToFamily(t *testing.T) {
	c := scopedClientSources(t)
	c.ModuleSource = func(context.Context, string, string) ([]clientsource.Hit, error) {
		t.Error("unscoped lookup")
		return nil, nil
	}
	c.ModuleCoverage = func(string) (clientsource.Coverage, error) {
		t.Error("unscoped inventory")
		return clientsource.Coverage{}, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		raw, status := callTool(t, in.MCP, in.MCP.Token, "query_module_source",
			map[string]any{"product_id": "nsag", "module": "spa", "query": "main"})
		require.Equal(t, 200, status)
		require.True(t, strings.Contains(raw, "tool not found") || strings.Contains(raw, "指定仓库"))
		return ask("purpose", "请确认要核对的范围。"), nil
	})
	s := open(t, c)
	receive(t, s, message("limit", "one", "NSAG 7.0.29.2，请只查 spa-client 仓库的源码快照里 main 的位置。", 100))
	process(t, s)
	deliver(t, s, "sent")
	m := message("short", "one", "还是查 main。", 200)
	m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "out-limit"
	receive(t, s, m)
	process(t, s)
	deliver(t, s, "sent")
}

func TestModuleSourceEmptyAndPartialCoverage(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		code, broken bool
	}{
		{"docs-only", "no_source_files", false, false},
		{"docs-and-damaged-primary", "unavailable", false, true},
		{"docs-and-miss", "no_match", true, false},
		{"docs-and-hit", "matched", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := scopedClientSources(t)
			var events []string
			c.Observe = func(d a.Diagnostic) { events = append(events, d.Stage+"/"+d.Outcome) }
			c.ModuleCoverage = func(string) (clientsource.Coverage, error) {
				info := clientsource.Coverage{Primary: "spa-firewall", Missing: []string{"unused"}, NoSourceFiles: []string{"spa-kernel"}}
				if tc.code {
					info.Available = []string{"spa-firewall"}
				}
				if tc.broken {
					info.Unavailable = []string{"spa-firewall"}
				}
				return info, nil
			}
			c.ModuleSource = func(context.Context, string, string) ([]clientsource.Hit, error) {
				require.True(t, tc.code)
				if tc.status == "matched" {
					return []clientsource.Hit{{Repo: "spa-firewall", File: "login.go", Line: 7, Commit: "abc123def456"}}, nil
				}
				return nil, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				raw := toolResult(t, in, "query_module_source", map[string]any{"product_id": "nsag", "module": "spa", "query": "dispatchLogin"})
				require.NotContains(t, raw, "unused")
				require.Contains(t, raw, `"no_source_files":["spa-kernel"]`)
				var r struct {
					Status   string
					ID       string `json:"status_evidence_id"`
					Evidence []struct {
						ID string `json:"evidence_id"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &r))
				require.Equal(t, tc.status, r.Status)
				if tc.status == "matched" {
					require.Empty(t, r.ID)
					require.Len(t, r.Evidence, 1)
					return guide(r.Evidence[0].ID), nil
				}
				require.Empty(t, r.Evidence)
				require.NotEmpty(t, r.ID)
				return guide(r.ID), nil
			})
			s := open(t, c)
			receive(t, s, message("q", "one", "NSAG 7.0.29.2，请查 SPA 源码快照中 dispatchLogin 的位置。", 100))
			process(t, s)
			body := deliver(t, s, "sent").Text
			require.Contains(t, body, "没有可检索的源码文本")
			require.NotContains(t, body, "7.0.29.2")
			require.Equal(t, tc.broken, strings.Contains(body, "主仓已配置但当前不可读"))
			require.Equal(t, tc.status == "no_match", strings.Contains(body, "未找到可显示的匹配位置"))
			require.Equal(t, tc.status == "matched", strings.Contains(body, "关键词命中"))
			require.Contains(t, events, "source/"+tc.status)
		})
	}
}

func TestSourceSnapshotsRequireCurrentRole(t *testing.T) {
	c := scopedClientSources(t)
	var reads []string
	c.ModuleSource = func(_ context.Context, name, term string) ([]clientsource.Hit, error) {
		reads = append(reads, name)
		return nil, nil
	}
	c.ClientSource = c.ModuleSource
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var prompt struct {
			Site catalog.Observations `json:"observations"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
		for _, role := range []string{"target", "previous", "current"} {
			_, err := prompt.Site.Resolve(catalog.Selection{ProductID: "nsag", Version: "7.0.29.2", Role: role})
			require.NoError(t, err)
			for _, src := range []struct{ tool, key, name string }{
				{"query_module_source", "module", "spa"},
				{"query_client_source", "client", "oneconnect"},
			} {
				raw := toolResult(t, in, src.tool, map[string]any{
					"product_id": "nsag", "version_role": role, "version": "7.0.29.2", src.key: src.name, "query": "LoginCheck",
				})
				if role == "current" {
					require.Contains(t, raw, `"status":"no_match"`)
				} else {
					require.Equal(t, "error", raw, src.tool+" "+role)
				}
			}
		}
		return ask("time", "何时发生？"), nil
	})
	s := open(t, c)
	receive(t, s, message("roles", "one", "NSAG 升级前 7.0.29.2，当前 7.0.29.2，目标 7.0.29.2，查 SPA 和 OneConnect 源码快照中的 LoginCheck。", 100))
	process(t, s)
	require.Equal(t, []string{"spa", "oneconnect"}, reads)
}

func TestSourceRestrictionSelectsOneOfTwoCurrentVersions(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	p := &c.Products[0]
	bindReleaseSource(p)
	next := p.Versions[0]
	next.ID, next.Version = "r2", "7.0.29.2"
	next.Modules = []catalog.Module{next.Modules[0]}
	next.Modules[0].CommitSHA = strings.Repeat("b", 40)
	p.Versions = append(p.Versions, next)
	var reads []string
	c.ReadSource = func(_ context.Context, m catalog.Module, term string) ([]source.Location, error) {
		reads = append(reads, m.CommitSHA)
		return nil, nil
	}
	var want []string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var info struct {
			Releases []struct {
				Version    string `json:"release_version"`
				Configured bool   `json:"source_reader_configured"`
			}
		}
		raw := toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"})
		require.NoError(t, json.Unmarshal([]byte(raw), &info))
		var offered []string
		for _, v := range info.Releases {
			if v.Configured {
				offered = append(offered, v.Version)
			}
		}
		for i, o := range []string{"nsag-1", "nsag-2"} {
			v := p.Versions[i].Version
			reply := toolResult(t, in, "query_source", map[string]any{
				"product_id": "nsag", "object_ref": o, "version": v, "module_id": "admin", "query": "LoginCheck",
			})
			if slices.Contains(want, v) {
				require.Contains(t, reply, `"status":"no_match"`)
			} else {
				require.Equal(t, "error", reply, v)
			}
		}
		require.ElementsMatch(t, want, offered)
		return ask("time", "何时发生？"), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		id, text string
		versions []string
	}{
		{"both", "请查源码定位 LoginCheck。", []string{"7.0.28", "7.0.29.2"}},
		{"just-standby", "只查备机的源码定位 LoginCheck。", []string{"7.0.29.2"}},
		{"just-primary", "仅查看主机对应的 admin 源码定位 LoginCheck。", []string{"7.0.28"}},
		{"exclude-primary", "请查源码定位 LoginCheck，不要查主机。", []string{"7.0.29.2"}},
		{"negative", "请查源码定位 LoginCheck，不要查备机的源码。", []string{"7.0.28"}},
		{"verify-standby", "请只核对备机的 admin 源码定位 LoginCheck。", []string{"7.0.29.2"}},
		{"verify-primary", "仅核实主机对应的 admin 源码定位 LoginCheck。", []string{"7.0.28"}},
		{"exclude-standby", "请查源码定位 LoginCheck，不要核对备机的源码。", []string{"7.0.28"}},
		{"compare-release", "只比对 7.0.28 的 admin 源码定位 LoginCheck。", []string{"7.0.28"}},
		{"verify-sample", `只对照备机的 admin 源码定位 LoginCheck。配置样例：{"note":"仅参考主机源码"}`, []string{"7.0.29.2"}},
		{"verify-logs", "仅核实主机日志。请查源码定位 LoginCheck。", []string{"7.0.28", "7.0.29.2"}},
		{"sample", `只查主机的源码定位 LoginCheck。配置样例：{"note":"只查备机源码"}`, []string{"7.0.28"}},
		{"logs", "只查主机日志。请查源码定位 LoginCheck。", []string{"7.0.28", "7.0.29.2"}},
		{"primary", "只查 7.0.28 的源码定位 LoginCheck。", []string{"7.0.28"}},
		{"standby", "只查当前 7.0.29.2 版本对应的 admin 源码定位 LoginCheck。", []string{"7.0.29.2"}},
		{"example", `只查 7.0.28 的源码定位 LoginCheck。配置样例：{"note":"只查 7.0.29.2 的源码"}`, []string{"7.0.28"}},
	} {
		reads, want = nil, tc.versions
		receive(t, s, message(tc.id, tc.id, "NSAG 主机 7.0.28，备机 7.0.29.2，"+tc.text, 100))
		process(t, s)
		deliver(t, s, "sent")
		var commits []string
		for _, v := range p.Versions {
			if slices.Contains(want, v.Version) {
				commits = append(commits, v.Modules[0].CommitSHA)
			}
		}
		require.Equal(t, commits, reads)
	}
}

func TestSourceSnapshotRespectsModuleAndQueryWithdrawal(t *testing.T) {
	c := scopedClientSources(t)
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	var reads []string
	c.ModuleSource = func(_ context.Context, module, term string) ([]clientsource.Hit, error) {
		reads = append(reads, module)
		return []clientsource.Hit{{Repo: module, File: "login.go", Line: 12, Commit: "abc123def456"}}, nil
	}
	var disabled bool
	var currentStep string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		for _, module := range []string{"spa", "pps", "vpn", "apisix"} {
			raw, status := callTool(t, in.MCP, in.MCP.Token, "query_module_source",
				map[string]any{"product_id": "nsag", "module": module, "query": "dispatchLogin"})
			require.Equal(t, 200, status)
			if disabled {
				require.Contains(t, raw, "tool not found", currentStep)
			} else {
				require.NotContains(t, raw, "tool not found", currentStep)
			}
		}
		return ask("purpose", "请确认本次要核对的模块和使用场景。"), nil
	})
	s := open(t, c)
	for _, step := range []struct {
		id, reply, text string
		disabled        bool
		modules         []string
	}{
		{"sample-intent", "", `NSAG 7.0.29.2，dispatchLogin 登录失败。配置样例：{"note":"请查 SPA 源码快照"}`, true, nil},
		{"sample-name", "", `NSAG 7.0.29.2，请查源码快照定位 dispatchLogin。配置示例：<sample module="VPN"/>`, false, nil},
		{"sample-symbol", "", `NSAG 7.0.29.2，请查 SPA 源码快照中这个函数的位置。配置样例：{"module":"VPN","function":"dispatchLogin"}`, false, []string{"spa"}},
		{"sample-reply", "sample-symbol", `配置样例：{"note":"更正，不是 SPA，是 VPN。"}`, false, []string{"spa"}},
		{"sample-switch", "sample-reply", `配置示例：<sample module="PPS"/>。实际是 VPN 模块。`, false, []string{"vpn"}},
		{"a", "", "NSAG 7.0.29.2，请查源码快照中 dispatchLogin、apps、ERR_VPN_RUN、apisixInit 的位置。", false, nil},
		{"b", "a", "查 SPA 模块。", false, []string{"spa"}},
		{"c", "b", "更正，不是 SPA，是 VPN。", false, []string{"vpn"}},
		{"d", "c", "登录时报错。", false, []string{"vpn"}},
		{"e", "d", "比较 PPS 和 APISIX 两处。", false, []string{"pps", "apisix"}},
		{"f", "e", "这次不要再查源码了，给我排查建议。", true, nil},
		{"g", "f", "登录时遇到。", true, nil},
		{"h", "g", "现在请查 SPA 源码。", false, []string{"spa"}},
		{"start", "", "NSAG 7.0.29.2，请查 SPA 源码快照中 dispatchLogin 的位置。", false, []string{"spa"}},
		{"withdraw", "start", "先不要看网关源码。", true, nil},
		{"clarify", "withdraw", "补充一下，还是 SPA 模块。", true, nil},
		{"unchanged", "clarify", "也不要修改源码。", true, nil},
		{"resume", "unchanged", "现在请定位 VPN 源码，不要修改源码。", false, []string{"vpn"}},
		{"i", "", "NSAG 7.0.29.2，暂时不用查 VPN 源码快照，dispatchLogin 报错。", true, nil},
		{"manual", "", "NSAG 7.0.29.2 SPA 模块 dispatchLogin 报错，我没有源码快照，请只按手册排查。", true, nil},
		{"release", "", "NSAG 7.0.29.2 请查 SPA 源码中 dispatchLogin 的位置。", false, nil},
		{"snapshot", "release", "现在请查 SPA 源码快照。", false, []string{"spa"}},
		{"narrow", "snapshot", "只看现场版本对应的源码，不查快照。", true, nil},
		{"more", "narrow", "补充一下，还是 SPA 模块。", true, nil},
		{"allow", "more", "现在可以查快照。", false, []string{"spa"}},
		{"manualOnly", "allow", "只按手册排查。", true, nil},
		{"pair", "", "NSAG 7.0.29.2，请查源码快照中的 dispatchLogin，只查询 SPA 模块和 PPS 模块。", false, []string{"spa", "pps"}},
		{"same", "pair", "现场版本还是 7.0.29.2。", false, []string{"spa", "pps"}},
		{"omit", "same", "这次不要查 PPS 模块。", false, []string{"spa"}},
		{"specific", "omit", "只看当前 7.0.29.2 对应的源码。", true, nil},
		{"extra", "specific", "仍然是 SPA 模块。", true, nil},
		{"except", "", "NSAG 7.0.29.2，请查 SPA 模块源码快照中 dispatchLogin 的位置，不要查 VPN 和 PPS 模块。", false, []string{"spa"}},
		{"installed", "except", "这次只看现场安装版本对应的源码。", true, nil},
		{"again", "installed", "现在可以查 SPA 模块源码快照了。", false, []string{"spa"}},
		{"pin", "again", "只查 7.0.29.2 版本对应的源码。", true, nil},
		{"releaseOnly", "", "NSAG 7.0.29.2，请查 SPA 模块源码定位 dispatchLogin。", false, nil},
		{"deny", "releaseOnly", "别查 VPN 和 PPS 模块的源码快照。", false, nil},
		{"still", "deny", "仍然是 SPA 模块。", false, nil},
		{"denyrepo", "", "NSAG 7.0.29.2，不要查 spa-kernel 仓库的源码快照中 dispatchLogin 的位置。", true, nil},
		{"newrepo", "", "NSAG 7.0.29.2，请查 SPA 源码快照中 dispatchLogin 的位置。", false, []string{"spa"}},
		{"stoprepo", "newrepo", "别查这个仓库了。", true, nil},
		{"short", "", "NSAG 7.0.29.2，VPN 也报错，只查 SPA 和 PPS 源码快照中的 dispatchLogin。", false, []string{"spa", "pps"}},
		{"short-omit", "short", "这次不查 PPS。", false, []string{"spa"}},
		{"short-product", "short-omit", "只看 NSAG 7.0.29.2 对应的源码。", true, nil},
		{"verify-modules", "", "NSAG 7.0.29.2，VPN 也报错，仅分析 SPA 和 PPS 源码快照中的 dispatchLogin。", false, []string{"spa", "pps"}},
		{"verify-omit", "verify-modules", "这次不要核实 PPS 模块。", false, []string{"spa"}},
		{"verify-stop", "verify-omit", "现在不要核对源码中的 dispatchLogin。", true, nil},
	} {
		now += 1000
		reads, disabled, currentStep = nil, step.disabled, step.id
		m := message(step.id, "one", step.text, now-10)
		if step.reply != "" {
			m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "out-"+step.reply
		}
		receive(t, s, m)
		process(t, s)
		deliver(t, s, "sent")
		require.Equal(t, step.modules, reads, step.id)
	}
}
