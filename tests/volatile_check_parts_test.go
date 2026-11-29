//go:build integration

package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/substratetest"
)

func TestVolatileCheckSkipsAPartsVolatileToml(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(substratetest.Root(t), "skills", "satelle-volatile-literal-check.md"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	skips := []string{
		"\"$root\"/.satelle/volatile.toml) continue ;;",
		"\"$root\"/.satelle/repos/*/volatile.toml) continue ;;",
	}
	scan := "\"$root\"/.satelle/*) ;;"
	at := strings.Index(s, scan)
	if at < 0 {
		t.Fatalf("the check no longer scans the rest of .satelle/ for the exempt marker")
	}
	for _, line := range skips {
		i := strings.Index(s, line)
		if i < 0 || i > at {
			t.Errorf("the check does not skip %q before it scans the rest of .satelle/", line)
		}
	}
}
