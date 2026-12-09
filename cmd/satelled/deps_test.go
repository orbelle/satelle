package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestServeBinaryImportIsolation(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	forbidden := []string{
		"github.com/bobmcallan/satelle/internal/verb",
		"github.com/bobmcallan/satelle/internal/app",
		"github.com/bobmcallan/satelle/internal/store",
		"github.com/bobmcallan/satelle/internal/agentstep",
		"github.com/bobmcallan/satelle/internal/cli",
		"github.com/bobmcallan/satelle/internal/uipush",
		"github.com/bobmcallan/satelle/internal/capacity",
		"github.com/bobmcallan/satelle/internal/ledgerrepl",
		"github.com/bobmcallan/satelle/internal/remotenode",
	}
	deps := string(out)
	for _, f := range forbidden {
		if strings.Contains(deps, f) {
			t.Errorf("serve binary must not depend on %s", f)
		}
	}
}
