//go:build !unix

package codex

import (
	"errors"
	"os/exec"
)

// Fail closed until the host can terminate an entire SDK/CLI process tree.
func ownProcessGroup(*exec.Cmd) error {
	return errors.New("codex: process group management requires Unix")
}
