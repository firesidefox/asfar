package clientsource_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/clientsource"
	"github.com/stretchr/testify/require"
)

func TestCoverageSeparatesPrimaryProductAndSharedMirrors(t *testing.T) {
	root := t.TempDir()
	sha := strings.Repeat("a", 40)
	writeManifest(t, root, map[string]string{"PMEngine": sha, "nsag-client-desktop-v2": sha, "cmake-base": sha})
	reader, err := clientsource.New(root)
	require.NoError(t, err)
	report, err := reader.Coverage("SSLClient")
	require.NoError(t, err)
	data, err := json.Marshal(report)
	require.NoError(t, err)
	require.Equal(t, "companion", report.Scope("PMEngine"))
	require.Equal(t, "shared", report.Scope("cmake-base"))
	require.Empty(t, report.Scope("sslclient"))
	require.Empty(t, report.Scope("nsag-client-desktop-v2"))
	require.JSONEq(t, `{
		"primary":"sslclient", "primary_missing":true, "available":["PMEngine"],
		"missing":["sslclient","PM_USBkey","net_blocker"], "shared":["cmake-base"], "shared_only":false
	}`, string(data))
	report.Available[0], report.Missing[0], report.Shared[0] = "changed", "changed", "changed"
	again, err := reader.Coverage("sslclient")
	require.NoError(t, err)
	unchanged, err := json.Marshal(again)
	require.NoError(t, err)
	require.Equal(t, data, unchanged)

	one, err := reader.Coverage("oneconnect")
	require.NoError(t, err)
	require.Equal(t, "nsag-client-desktop-v2", one.Primary)
	require.Equal(t, "main", one.Scope(one.Primary))
	require.Equal(t, "shared", one.Scope("cmake-base"))
	require.False(t, one.PrimaryMissing)
	require.Equal(t, []string{"nsag-client-desktop-v2"}, one.Available)
}

func TestCoverageDistinguishesSharedOnlyFromNoCoverage(t *testing.T) {
	root := t.TempDir()
	sha := strings.Repeat("b", 40)
	writeManifest(t, root, map[string]string{"cmake-base": sha, "PMEngine": sha})
	reader, err := clientsource.New(root)
	require.NoError(t, err)
	for _, product := range []string{"sslproxy", "scp"} {
		c, err := reader.Coverage(product)
		require.NoError(t, err)
		require.True(t, c.SharedOnly)
		require.Empty(t, c.Scope("cmake-base"))
		require.Equal(t, "SSLProxy", c.Primary)
		require.True(t, c.PrimaryMissing)
		require.Equal(t, []string{}, c.Available)
		require.Contains(t, c.Missing, "scp_config")
		require.Equal(t, []string{"cmake-base"}, c.Shared)
		_, err = reader.Lookup(t.Context(), product, "common")
		require.Error(t, err)
	}
	writeManifest(t, root, map[string]string{"PMEngine": sha})
	next, err := clientsource.New(root)
	require.NoError(t, err)
	c, err := next.Coverage("scp")
	require.NoError(t, err)
	require.False(t, c.SharedOnly)
	require.True(t, c.PrimaryMissing)
	require.Empty(t, c.Shared)
	require.Empty(t, c.Available)
	for _, product := range []string{"all", "tbsg", "spa", "", "../sslclient"} {
		c, err = reader.Coverage(product)
		require.Error(t, err)
		require.Empty(t, c)
	}
}

func TestCoverageRespectsModuleRoles(t *testing.T) {
	root := t.TempDir()
	sha := strings.Repeat("c", 40)
	writeManifest(t, root, map[string]string{"gateway-portal": sha, "spa-fw-agent": sha})
	reader, err := clientsource.NewGateway(root)
	require.NoError(t, err)
	portal, err := reader.Coverage("pps")
	require.NoError(t, err)
	require.Equal(t, []string{"gateway-portal"}, portal.Available)
	require.Empty(t, portal.Primary)
	require.Empty(t, portal.Shared)
	spa, err := reader.Coverage("spa")
	require.NoError(t, err)
	require.Equal(t, "spa-firewall", spa.Primary)
	require.True(t, spa.PrimaryMissing)
	require.Equal(t, []string{"spa-fw-agent"}, spa.Available)
	_, err = reader.Coverage("oneconnect")
	require.Error(t, err)
}
