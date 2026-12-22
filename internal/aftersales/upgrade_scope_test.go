package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// Use the published version scopes and release pins, with no repository I/O.
func TestPublishedNSAGUpgradeVersionScopes(t *testing.T) {
	pilot := publishedPilot(t)
	t.Run("paired-probe", func(t *testing.T) {
		c := pilot(t)
		turns := fixtureQuestions(t, "SYN-20261220-HA-UPGRADE-001")
		require.Len(t, turns, 1)
		site := catalog.Observe(c.Products, turns[0], "first", 100)
		site.Annotate(c.Products)
		require.Len(t, site, 2)
		roles := map[string]string{}
		for _, o := range site {
			require.Equal(t, "nsag", o.ProductID)
			require.Equal(t, "confirmed", o.VersionStatus)
			roles[o.Role] = o.Version
		}
		require.Equal(t, map[string]string{"previous": "7.0.29.1", "current": "7.0.29.2"}, roles)
	})
	for _, tc := range []struct {
		name, upgrade string
	}{
		{"completed", "NSAG 从 7.0.29.1 已升级至 7.0.29.2"},
		{"short", "NSAG 7.0.29.1 升级到 7.0.29.2 后"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pilot(t)
			p, ok := catalog.Find(c.Products, "nsag")
			require.True(t, ok)
			commits := map[string]string{}
			for _, v := range p.Versions {
				for _, m := range v.Modules {
					if v.Status == "active" && m.ModuleID == "console" {
						commits[v.Version] = m.CommitSHA
					}
				}
			}
			const previous, current = "7.0.29.1", "7.0.29.2"
			require.NotEmpty(t, commits[current])
			require.NotEmpty(t, commits[previous])
			require.NotEqual(t, commits[previous], commits[current])
			var pins []string
			c.ReadSource = func(_ context.Context, m catalog.Module, _ string) ([]source.Location, error) {
				pins = append(pins, m.CommitSHA)
				return nil, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				search := func(role string) retrieval.Result {
					raw := toolResult(t, in, "search_product_knowledge", map[string]any{
						"product_id": "nsag", "version_role": role, "query": "HTTP 反向代理 自定义 Host 保存 发布 目标节点",
					})
					var result retrieval.Result
					require.NoError(t, json.Unmarshal([]byte(raw), &result))
					return result
				}
				now := search("current")
				require.Equal(t, current, now.Version)
				old := search("previous")
				require.Equal(t, previous, old.Version)
				const title = "反向代理请求头配置与发布"
				var doc string
				for _, hit := range now.Evidence {
					if strings.Contains(hit.Title, title) {
						doc = hit.DocumentID
					}
				}
				require.NotEmpty(t, doc)
				for _, hit := range old.Evidence {
					require.NotContains(t, hit.Title, title)
				}
				read := func(role string) string {
					return toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "version_role": role, "document_id": doc})
				}
				require.Contains(t, read("current"), "自定义 Host 字段")
				require.Equal(t, "error", read("previous"))
				locate := func(version string) string {
					return toolResult(t, in, "query_source", map[string]any{"product_id": "nsag", "module_id": "console", "version": version, "query": "Host"})
				}
				require.Equal(t, "error", locate(previous))
				require.NotEqual(t, "error", locate(current))
				return ask("time", "请补充操作时间。"), nil
			})
			s := open(t, c)
			receive(t, s, message(tc.name, "me", tc.upgrade+"，HTTP 反向代理自定义 Host 保存后怎么核实发布？请查 console 模块源码定位 Host。", 100))
			process(t, s)
			require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			require.Equal(t, []string{commits[current]}, pins)
		})
	}
}
