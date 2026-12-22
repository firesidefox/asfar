//go:build unix

package codex_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestStopTerminatesSDKAndOwnedCLI(t *testing.T) {
	cfg := fixture(t)
	rt, err := codex.New(cfg)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	exited := make(chan error, 1)
	go func() {
		_, err := rt.Run(ctx, codex.Input{Prompt: "hang"})
		exited <- err
	}()
	path := filepath.Join(cfg.HomeDir, "tmp-20261217-child-pid")
	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(string(b))
		return err == nil && pid > 0
	}, 2*time.Second, 10*time.Millisecond)
	cancel()
	select {
	case err := <-exited:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("worker still running")
	}
	require.Eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH }, time.Second, 20*time.Millisecond)
	remaining, err := filepath.Glob(filepath.Join(cfg.HomeDir, "tmp-*-codex-turn-*"))
	require.NoError(t, err)
	require.Empty(t, remaining)
}
