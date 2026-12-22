package aftersales_test

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestSourceNodeSwitch(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	p := &c.Products[0]
	bindReleaseSource(p)
	p.Versions[0].Version = "7.0.29.1"
	p.Versions[0].Modules[0].ModuleID = "console"
	next := p.Versions[0]
	next.ID, next.Version = "r2", "7.0.29.2"
	next.Modules = []catalog.Module{next.Modules[0]}
	next.Modules[0].CommitSHA = strings.Repeat("b", 40)
	p.Versions = append(p.Versions, next)
	c.ReadSource = func(context.Context, catalog.Module, string) ([]source.Location, error) { return nil, nil }
	checkSourceNodes(t, c)
}

func TestPublishedNSAGSourceNodes(t *testing.T) {
	root := os.Getenv("WEKNORA_RELEASE_SOURCES_TEST_DIR")
	if root == "" {
		t.Skip("provide the local release mirrors for a read-only source test")
	}
	c := publishedPilot(t)(t)
	tenant, err := strconv.ParseUint(os.Getenv("WEKNORA_B10_TENANT"), 10, 64)
	require.NoError(t, err)
	require.NoError(t, c.BindReleaseSource(root, tenant))
	checkSourceNodes(t, c)
}

func checkSourceNodes(t *testing.T, c a.Config) {
	t.Helper()
	p, ok := catalog.Find(c.Products, "nsag")
	require.True(t, ok)
	pins := map[string]string{}
	for _, v := range p.Versions {
		for _, m := range v.Modules {
			if v.Status == "active" && m.ModuleID == "console" {
				pins[v.Version] = m.CommitSHA
			}
		}
	}
	versions := map[string]string{"nsag-1": "7.0.29.1", "nsag-2": "7.0.29.2"}
	require.NotEmpty(t, pins["7.0.29.1"])
	require.NotEmpty(t, pins["7.0.29.2"])
	require.NotEqual(t, pins["7.0.29.1"], pins["7.0.29.2"])
	var reads []string
	local, bound := c.ReadSource, c.ProductSource
	c.ReadSource = func(ctx context.Context, m catalog.Module, term string) ([]source.Location, error) {
		require.Equal(t, "LoginCheck", term)
		reads = append(reads, m.ModuleID+" "+m.CommitSHA)
		return local(ctx, m, term)
	}
	if bound != nil {
		c.ProductSource = func(ctx context.Context, id string, repo catalog.Resource, m catalog.Module, term string) (string, []source.Location, error) {
			require.Equal(t, "LoginCheck", term)
			reads = append(reads, m.ModuleID+" "+m.CommitSHA)
			return bound(ctx, id, repo, m, term)
		}
	}
	var selected string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		var info struct {
			Releases []struct {
				Version string   `json:"release_version"`
				Modules []string `json:"module_ids"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"})), &info))
		var offered []string
		for _, v := range info.Releases {
			for _, module := range v.Modules {
				offered = append(offered, v.Version+" "+module)
			}
		}
		require.Equal(t, []string{versions[selected] + " console"}, offered)
		query := func(ref, mod string) string {
			return toolResult(t, in, "query_source", map[string]any{"product_id": "nsag", "object_ref": ref, "version": versions[ref], "module_id": mod, "query": "LoginCheck"})
		}
		for ref := range versions {
			if ref != selected {
				require.Equal(t, "error", query(ref, "console"))
			}
		}
		require.Equal(t, "error", query(selected, "trp"))
		require.Empty(t, reads)
		var result struct {
			Status   string
			ID       string `json:"status_evidence_id"`
			Evidence []struct {
				ID string `json:"evidence_id"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(query(selected, "console")), &result))
		t.Logf("source node=%s version=%s status=%s hits=%d", selected, versions[selected], result.Status, len(result.Evidence))
		if len(result.Evidence) > 0 {
			return guide(result.Evidence[0].ID), nil
		}
		require.Equal(t, "no_match", result.Status)
		return guide(result.ID), nil
	})
	at := c.Clock
	if at == nil {
		at = time.Now
	}
	now := at()
	c.Clock = func() time.Time { return now }
	s := open(t, c)
	turns := fixtureQuestions(t, "SYN-20261220-SOURCE-NODE-001")
	require.Len(t, turns, 2)
	for i, text := range turns {
		reads = nil
		selected = []string{"nsag-2", "nsag-1"}[i]
		now = now.Add(time.Second)
		receive(t, s, message(strconv.Itoa(i), "me", text, now.UnixMilli()))
		process(t, s)
		reply := deliver(t, s, "sent")
		require.Empty(t, reply.AtUserIDs)
		require.Equal(t, []string{"console " + pins[versions[selected]]}, reads)
		require.Contains(t, reply.Text, versions[selected]+" · console")
		for node, v := range versions {
			if node != selected {
				require.NotContains(t, reply.Text, v)
			}
		}
	}
}
