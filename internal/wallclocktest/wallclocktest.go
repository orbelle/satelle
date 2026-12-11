package wallclocktest

import (
	"strings"
	"testing"
	"time"
)

func Bound(t testing.TB, reason string, d time.Duration) time.Duration {
	t.Helper()
	if strings.TrimSpace(reason) == "" {
		t.Fatalf("wallclocktest.Bound(%s) needs the reason for its wall-clock bound", d)
	}
	return d
}
