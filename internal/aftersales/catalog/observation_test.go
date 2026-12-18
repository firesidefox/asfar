package catalog_test

import (
	"encoding/json"
	"strings"
	"testing"

	c "github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/stretchr/testify/require"
)

func TestObserveRepeatedProductMentions(t *testing.T) {
	products := []c.Product{{ID: "edge", Name: "边缘网关", Enabled: true}, {ID: "hub", Enabled: true}}
	for _, text := range []string{
		"EDGE 3.2 安装 EDGE-3.2-3.4-fix.zip",
		"EDGE-3.2-3.4-fix.zip，现场边缘网关 3.2",
	} {
		site := c.Observe(products, text, "msg", 1)
		require.Len(t, site, 1, text)
		site.Annotate(products)
		current, err := site.Resolve(c.Selection{ProductID: "edge"})
		require.NoError(t, err)
		require.Equal(t, "3.2", current.Version)
		require.Equal(t, "confirmed", current.VersionStatus)
	}

	site := c.Observe(products, "EDGE 安装 EDGE-3.2-3.4-fix.zip，计划升级到 EDGE 3.4，HUB", "msg", 1)
	require.Len(t, site, 3)
	for _, id := range []string{"edge", "hub"} {
		current, err := site.Resolve(c.Selection{ProductID: id})
		require.NoError(t, err)
		require.Empty(t, current.Version)
		require.Equal(t, "msg", current.Source)
	}
	target, err := site.Resolve(c.Selection{ProductID: "edge", Role: "target"})
	require.NoError(t, err)
	require.Equal(t, "3.4", target.Version)

	site = c.Observe(products, "EDGE 主机 3.2，EDGE 3.3，EDGE 备机 3.1，EDGE 补丁", "msg", 1)
	require.Len(t, site, 3)
	_, err = site.Resolve(c.Selection{ProductID: "edge", ObjectRef: "edge-1"})
	require.ErrorIs(t, err, c.ErrSelection)
	standby, err := site.Resolve(c.Selection{ProductID: "edge", ObjectRef: "edge-2"})
	require.NoError(t, err)
	require.Equal(t, "3.1", standby.Version)

	site = c.Observe(products, "EDGE 主机 3.2，EDGE 备机版本不明", "msg", 1)
	_, err = site.Resolve(c.Selection{ProductID: "edge"})
	require.ErrorIs(t, err, c.ErrSelection)
	standby, err = site.Resolve(c.Selection{ProductID: "edge", ObjectRef: "edge-2"})
	require.NoError(t, err)
	require.Empty(t, standby.Version)
}

func TestT53AnnotateKeepsVersionsSeparateAndClearsStaleIDs(t *testing.T) {
	p := gateway()
	require.NoError(t, c.Normalize(&p))
	products := []c.Product{p}
	site := c.Observe(products, "NSAG 当前 7.x，计划升级到 7.0.28", "msg", 1)
	require.Len(t, site, 2)
	site.Annotate(products)
	require.Equal(t, "confirmed", site[0].VersionStatus)
	require.Equal(t, "series", site[0].VersionGranularity)
	require.Empty(t, site[0].ResolvedVersionID)
	require.Equal(t, "exact", site[1].VersionGranularity)
	require.Equal(t, p.Versions[0].ID, site[1].ResolvedVersionID)
	raw, err := json.Marshal(site[1])
	require.NoError(t, err)
	for _, key := range []string{"version_status", "version_granularity", "resolved_version_id", "release_version"} {
		require.Contains(t, string(raw), key)
	}
	_, err = site.Source(p, c.Selection{ProductID: p.ID}, "admin")
	require.Error(t, err)
	site[1].Version = ""
	site.Annotate(products)
	require.Equal(t, "unknown", site[1].VersionStatus)
	require.Empty(t, site[1].ResolvedVersionID)
	require.Empty(t, site[1].ReleaseVersion)
}

func TestT63BuildsBelongToAnExplicitDeviceAndRole(t *testing.T) {
	p := gateway()
	p.Versions[0].Build = "A"
	b := gateway().Versions[0]
	b.Build = "B"
	b.Modules[0].CommitSHA = strings.Repeat("b", 40)
	p.Versions = append(p.Versions, b)
	require.NoError(t, c.Normalize(&p))
	products := []c.Product{p}
	site := c.Observe(products, "NSAG 主机 7.0.28 构建 A，备机 7.0.28 构建 B，目标 7.0.28", "msg", 1)
	require.Len(t, site, 3)
	site.Annotate(products)
	for i := range 2 {
		require.Equal(t, p.Versions[i].ID, site[i].ResolvedVersionID)
		require.Equal(t, p.Versions[i].Version, site[i].ReleaseVersion)
		m, err := site.Source(p, c.Selection{ProductID: p.ID, ObjectRef: site[i].ObjectRef, Refs: []string{"msg"}}, "admin")
		require.NoError(t, err)
		require.Equal(t, p.Versions[i].Modules[0].CommitSHA, m.CommitSHA)
	}
	require.Equal(t, site[1].ObjectRef, site[2].ObjectRef)
	require.Empty(t, site[2].ResolvedVersionID)
	_, err := site.Source(p, c.Selection{ProductID: p.ID, Refs: []string{"msg"}}, "admin")
	require.Error(t, err)
	site[0].Source = "primary"
	_, err = site.Source(p, c.Selection{ProductID: p.ID, ObjectRef: site[1].ObjectRef, Refs: []string{"primary"}}, "admin")
	require.Error(t, err)
	p.Versions = p.Versions[:1]
	_, ok := site[2].Release(p)
	require.False(t, ok, "missing build must not default to the only available build")
	conflict := site[:1].Merge(c.Observe(products, "NSAG 主机 7.0.28 构建 B", "msg2", 1))
	require.Len(t, conflict, 2)
	conflict.Annotate(products)
	for _, o := range conflict {
		require.Equal(t, "conflict", o.VersionStatus)
		require.Empty(t, o.ResolvedVersionID)
	}
}
