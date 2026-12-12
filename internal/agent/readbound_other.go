//go:build !linux

package agent

import "runtime"

func readBound(Adapter, Request, string) ([]string, string) {
	return nil, "not applied: no mount namespace on " + runtime.GOOS
}
