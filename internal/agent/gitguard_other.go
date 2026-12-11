//go:build !linux

package agent

import (
	"errors"
	"runtime"
)

var gitGuardProbe = func([]string) error { return errors.ErrUnsupported }

func targetGitGuard(string) ([]string, string) {
	return nil, "not applied: no mount namespace on " + runtime.GOOS
}
