package wallclocktest

import (
	"fmt"
	"testing"
	"time"
)

type recordingTB struct {
	testing.TB
	fatals []string
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.fatals = append(r.fatals, fmt.Sprintf(format, args...))
}

func TestBoundReturnsTheDuration(t *testing.T) {
	if got := Bound(t, "r", 3*time.Second); got != 3*time.Second {
		t.Fatalf("Bound returned %s, want 3s", got)
	}
}

func TestBoundFailsWithoutAReason(t *testing.T) {
	for _, reason := range []string{"", " \t\n"} {
		rec := &recordingTB{}
		Bound(rec, reason, time.Second)
		if len(rec.fatals) != 1 {
			t.Fatalf("reason %q: Fatalf called %d times, want 1", reason, len(rec.fatals))
		}
	}
	rec := &recordingTB{}
	Bound(rec, "drain the queue", time.Second)
	if len(rec.fatals) != 0 {
		t.Fatalf("a reason was given and Fatalf was called: %v", rec.fatals)
	}
}
