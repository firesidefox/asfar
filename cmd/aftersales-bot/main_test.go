package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClientSourceWithoutClientKnowledge(t *testing.T) {
	t.Setenv("WEKNORA_SUPPORT_KEY", strings.Repeat("af", 32))
	t.Setenv("WEKNORA_DINGTALK_SECRET", "secret-local")
	root := t.TempDir()
	args := []string{"-mode", "serve", "-db", "test.sqlite", "-tenant", "42", "-agent", "agent", "-bot", "app", "-corp", "org", "-channel", "test",
		"-max-bytes", "4096", "-max-mentions", "1", "-sdk", filepath.Join(root, "sdk"), "-home", root}
	require.NoError(t, os.WriteFile(filepath.Join(root, "manifest.json"), []byte(`{"sslclient":"`+strings.Repeat("a", 40)+`"}`), 0600))

	var o options
	require.NoError(t, o.parse(append(args, "-nsag-client-sources", root)))
	cfg, closeSources, err := o.supplements()
	require.NoError(t, err)
	defer closeSources()
	require.NotNil(t, cfg.ClientSource)
	require.NotNil(t, cfg.ClientCoverage)
	require.Nil(t, cfg.ClientKnowledge)
	require.Contains(t, cfg.Snapshot, "/client-source/")
	inventory, err := cfg.ClientCoverage("sslclient")
	require.NoError(t, err)
	require.Empty(t, inventory.Available)
	require.Equal(t, []string{"sslclient"}, inventory.Unavailable)

	require.Error(t, new(options).parse(append(args, "-nsag-client-sources", "relative")))
	require.Error(t, new(options).parse(append(args, "-nsag-kws", filepath.Join(root, "kws"))))
}
