package judgequota

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	at := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		text string
		want time.Duration
		ok   bool
	}{
		{"dispatch failed: agy: run ended with ERROR: Individual quota reached for model x. Resets in 41m25s", 41*time.Minute + 25*time.Second, true},
		{"quota reached; resets in 2d3h", 51 * time.Hour, true},
		{"Quota exhausted. RESETS IN 5h 2m", 5*time.Hour + 2*time.Minute, true},
		{"quota exceeded", 0, false},
		{"signed out", 0, false},
		{"resets in 41m before the quota", 0, false},
		{"quota reached, resets in soon", 0, false},
	} {
		got, ok := Parse(c.text, at)
		if ok != c.ok || (ok && !got.Equal(at.Add(c.want))) {
			t.Errorf("%q: got %v %v, want %v %v", c.text, got, ok, at.Add(c.want), c.ok)
		}
	}
}

func TestBook(t *testing.T) {
	path := Path(t.TempDir())
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	b := Book{Path: path, Now: func() time.Time { return now }}
	if _, ok := b.Until("agy"); ok {
		t.Fatal("missing file skips")
	}
	if _, ok := b.Refused("agy", "signed out"); ok {
		t.Fatal("not a quota refusal was recorded")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file written for a non-quota refusal: %v", err)
	}
	refused, ok := b.Refused("agy", "Individual quota reached. Resets in 1h")
	until := refused.Until
	if !ok || !until.Equal(now.Add(time.Hour)) || refused.Cause != "" {
		t.Fatalf("refused %+v %v", refused, ok)
	}
	now = now.Add(59 * time.Minute)
	if got, ok := b.Until("agy"); !ok || !got.Until.Equal(until) || got.Binding != "agy" {
		t.Fatalf("before reset %v %v", got, ok)
	}
	if es := Load(path); len(es) != 1 || es[0].Binding != "agy" || !es[0].Until.Equal(until) || es[0].Reason == "" {
		t.Fatalf("load %+v", es)
	}
	now = until
	if _, ok := b.Until("agy"); ok {
		t.Fatal("skips at the reset time")
	}
	b.Answered("agy")
	if es := Load(path); len(es) != 0 {
		t.Fatalf("answered left %+v", es)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Until("agy"); ok || len(Load(path)) != 0 {
		t.Fatal("corrupt file skips")
	}
	if len(Load(filepath.Join(t.TempDir(), "none.json"))) != 0 {
		t.Fatal("missing file has entries")
	}
}

func TestRefusedCapacity(t *testing.T) {
	const capacity = "agy: run ended with ERROR: 503 Service Unavailable: No capacity available for model x"
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	path := Path(t.TempDir())
	b := Book{Path: path, Now: clock}
	e, ok := b.Refused("agy", capacity)
	if !ok || e.Cause != CauseCapacity || !e.Until.Equal(now.Add(DefaultCapacityCooldown)) || !e.RefusedAt.Equal(now) {
		t.Fatalf("capacity refusal %+v %v", e, ok)
	}
	if DefaultCapacityCooldown != 10*time.Minute {
		t.Fatalf("default cooldown %v", DefaultCapacityCooldown)
	}
	if got, ok := b.Until("agy"); !ok || got.Cause != CauseCapacity || !got.Until.Equal(e.Until) {
		t.Fatalf("until %+v %v", got, ok)
	}
	if es := Load(path); len(es) != 1 || es[0].Cause != CauseCapacity || es[0].Reason != capacity {
		t.Fatalf("load %+v", es)
	}

	set := Book{Path: Path(t.TempDir()), Now: clock, Cooldown: 25 * time.Minute}
	if e, ok := set.Refused("agy", "NO CAPACITY AVAILABLE"); !ok || !e.Until.Equal(now.Add(25*time.Minute)) {
		t.Fatalf("configured cooldown %+v %v", e, ok)
	}

	both := Book{Path: Path(t.TempDir()), Now: clock}
	if e, ok := both.Refused("agy", "No capacity available; quota reached. Resets in 5m"); !ok || e.Cause != "" || !e.Until.Equal(now.Add(5*time.Minute)) {
		t.Fatalf("quota with a reset time did not win: %+v %v", e, ok)
	}

	neither := Book{Path: Path(t.TempDir()), Now: clock}
	if _, ok := neither.Refused("agy", "agy: run ended with ERROR: 500 internal"); ok {
		t.Fatal("a refusal neither for quota nor capacity was remembered")
	}
	if len(Load(neither.Path)) != 0 {
		t.Fatal("neither refusal wrote an entry")
	}
}
