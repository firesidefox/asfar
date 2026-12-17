//go:build unix

package codex

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// SDK launches the CLI as its child. Killing only Node could leave an old
// turn invoking tools after /stop or /clear.
func ownProcessGroup(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}
