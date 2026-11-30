package judgequota

import (
	"errors"
	"io/fs"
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

func TestClearActive(t *testing.T) {
	path := Path(t.TempDir())
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	b := Book{Path: path, Now: func() time.Time { return now }}
	quota, ok := b.Refused("agy", "Individual quota reached. Resets in 1h")
	if !ok {
		t.Fatal("quota not recorded")
	}
	capacity, ok := b.Refused("agy-cap", "503 Service Unavailable: No capacity available for model x")
	if !ok {
		t.Fatal("capacity not recorded")
	}
	if _, ok := b.Refused("other", "Individual quota reached. Resets in 2h"); !ok {
		t.Fatal("other not recorded")
	}
	got, ok := b.ClearActive("agy")
	if !ok || got.Binding != "agy" || !got.Until.Equal(quota.Until) || got.Cause != "" {
		t.Fatalf("quota clear %+v %v", got, ok)
	}
	if _, ok := b.Until("agy"); ok {
		t.Fatal("cleared quota entry still skips")
	}
	got, ok = b.ClearActive("agy-cap")
	if !ok || got.Cause != CauseCapacity || !got.Until.Equal(capacity.Until) {
		t.Fatalf("capacity clear %+v %v", got, ok)
	}
	if _, ok := b.Until("agy-cap"); ok {
		t.Fatal("cleared capacity entry still skips")
	}
	if es := Load(path); len(es) != 1 || es[0].Binding != "other" {
		t.Fatalf("another binding's entry did not survive: %+v", es)
	}
}

func TestClearActiveWritesNothingWithoutAnActiveEntry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	b := Book{Path: filepath.Join(dir, FileName)}
	if _, ok := b.ClearActive("agy"); ok {
		t.Fatal("cleared an absent entry")
	}
	for _, p := range []string{b.Path, dir} {
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s exists after clearing nothing: %v", p, err)
		}
	}

	path := Path(t.TempDir())
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	b = Book{Path: path, Now: func() time.Time { return now }}
	e, ok := b.Refused("agy", "Individual quota reached. Resets in 1h")
	if !ok {
		t.Fatal("not recorded")
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	now = e.Until
	if _, ok := b.ClearActive("agy"); ok {
		t.Fatal("cleared an expired entry")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("file changed:\n%s\n->\n%s", before, after)
	}
	if es := Load(path); len(es) != 1 || es[0].Binding != "agy" {
		t.Fatalf("expired entry not kept: %+v", es)
	}
}
