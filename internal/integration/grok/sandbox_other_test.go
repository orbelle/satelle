//go:build !linux

package grok

import "testing"

func TestForeignSandboxOther(t *testing.T) {
	if ForeignSandbox() {
		t.Fatal("ForeignSandbox() is true off Linux")
	}
}
