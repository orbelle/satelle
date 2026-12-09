package mirror_test

import (
	"testing"

	"github.com/bobmcallan/satelle/internal/mirror"
)

func TestLoopbackRemote(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:1":  true,
		"[::1]:1":      true,
		"192.0.2.1:1":  false,
		"0.0.0.0:1":    false,
		"garbage":      false,
		"":             false,
		"[::]:1":       false,
		"10.0.0.1:443": false,
	} {
		if got := mirror.LoopbackRemote(addr); got != want {
			t.Errorf("LoopbackRemote(%q) = %v, want %v", addr, got, want)
		}
	}
}
