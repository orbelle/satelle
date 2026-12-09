package mirror

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestStateDigestArithmetic(t *testing.T) {
	r1 := rowHash("story", "a", `{"id":"a"}`)
	r2 := rowHash("story", "b", `{"id":"b"}`)
	r3 := rowHash("task", "a", `{"id":"a"}`)

	var x, y digestSum
	x.add(r1)
	x.add(r2)
	x.add(r3)
	y.add(r3)
	y.add(r1)
	y.add(r2)
	if x != y {
		t.Fatal("the sum depends on row order")
	}
	if rowHash("story", "a", "b") == rowHash("story", "ab", "") {
		t.Fatal("the row hash must separate its fields")
	}

	before := x
	x.add(r1)
	x.sub(r1)
	if x != before {
		t.Fatal("subtracting a row does not restore the prior sum")
	}

	var carry, one, want digestSum
	for i := range carry {
		carry[i] = 0xff
	}
	carry[0] = 0x00
	one[31] = 1
	want[0] = 0x01
	got := carry
	got.add(one)
	if got != want {
		t.Fatalf("carry: %s, want %s", got, want)
	}
	got.sub(one)
	if got != carry {
		t.Fatalf("borrow: %s, want %s", got, carry)
	}
	var zero, max digestSum
	for i := range max {
		max[i] = 0xff
	}
	wrap := zero
	wrap.sub(one)
	if wrap != max {
		t.Fatalf("0 - 1 = %s, want 2^256-1", wrap)
	}
	wrap.add(one)
	if wrap != zero {
		t.Fatalf("2^256-1 + 1 = %s, want 0", wrap)
	}
	if zero.finalise() == "" || zero.finalise() == zero.String() {
		t.Fatal("an empty state must not finalise to all zeros")
	}
}

func TestStateDigestReplaceThenMergeEqualsFullApply(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	open := func() *Store {
		s, err := Open(filepath.Join(t.TempDir(), "m.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		if _, err := s.TouchPush(ctx, "rk", "p", now, false); err != nil {
			t.Fatal(err)
		}
		return s
	}
	a := ItemRow{ID: "a", Payload: `{"id":"a","v":1}`}
	a2 := ItemRow{ID: "a", Payload: `{"id":"a","v":2}`}
	b := ItemRow{ID: "b", Payload: `{"id":"b"}`}

	stepwise := open()
	if err := stepwise.ReplaceKind(ctx, "rk", "story", []ItemRow{a}, now); err != nil {
		t.Fatal(err)
	}
	if err := stepwise.UpsertItems(ctx, "rk", "story", []ItemRow{a2, b, b}, now); err != nil {
		t.Fatal(err)
	}
	direct := open()
	if err := direct.ReplaceKind(ctx, "rk", "story", []ItemRow{b, a2}, now); err != nil {
		t.Fatal(err)
	}
	h1, _ := stepwise.SnapshotHash(ctx, "rk")
	h2, _ := direct.SnapshotHash(ctx, "rk")
	if h1 == "" || h1 != h2 {
		t.Fatalf("replace-then-merge %q, direct replace %q; want equal and non-empty", h1, h2)
	}
}
