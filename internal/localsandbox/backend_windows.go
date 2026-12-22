//go:build windows

package localsandbox

import (
	"github.com/firesidefox/asfar/internal/localsandbox/core"
	"github.com/firesidefox/asfar/internal/localsandbox/winhost"
)

func NewBackend() (core.Backend, error) { return winhost.New() }
