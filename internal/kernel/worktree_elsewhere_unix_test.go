//go:build !windows

package kernel

import (
	"context"
	"os"
	"strings"
	"testing"
)

func seatAtMachine(t *testing.T, k *Kernel, machine, host, w string) string {
	t.Helper()
	k.Machine, k.Host = machine, host
	it := atB(t, k, "web")
	if s, err := k.Seat(it.ID, "s1", "local:"+w, "", "ada"); err != nil || s.Checkout != w || s.Machine != machine {
		t.Fatalf("seat %+v %v", s, err)
	}
	return it.ID
}

func TestTargetSeatOnAnotherMachine(t *testing.T) {
	ctx := context.Background()
	f, w, _ := linkedFix(t)
	f.extra = "[[transition]]\nfrom = [\"b\"]\nto = \"a\"\n"
	k, d := f.open(t)
	id := seatAtMachine(t, k, "m-A", "host-A", w)
	k.Machine, k.Host = "m-B", "host-B"

	refused := func(t *testing.T) {
		t.Helper()
		_, err := k.Transition(ctx, id, "c", "ada")
		tce := checkoutState(t, err, CheckoutElsewhere)
		if tce.Path != w || tce.Machine != "m-A" || tce.Host != "host-A" || tce.Session != "s1" {
			t.Fatalf("tce %+v", tce)
		}
		msg := err.Error()
		for _, want := range []string{"m-A", "host-A", w, "present the move on host-A", "release that seat first", "satelle story release " + id + " --session s1", "a move with no gates runs on any machine"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("%q lacks %q", msg, want)
			}
		}
		for _, bad := range []string{"moved", "re-seat", "host-B", "m-B"} {
			if strings.Contains(msg, bad) {
				t.Fatalf("%q contains %q", msg, bad)
			}
		}
		if len(d.calls) != 0 || kindCount(t, k, id, "gate.run") != 0 || lastMove(t, k, id).To != "b" {
			t.Fatalf("a refused move judged: %v", d.calls)
		}
	}

	t.Run("worktree present", refused)

	if err := os.Rename(w, w+".away"); err != nil {
		t.Fatal(err)
	}
	t.Run("worktree absent", func(t *testing.T) {
		refused(t)
		_, err := dryInput(t, k, id, "code-ac")
		checkoutState(t, err, CheckoutElsewhere)
		_, _, err = k.ItemChange(id)
		checkoutState(t, err, CheckoutElsewhere)
		_, err = k.JudgedChanges(id)
		checkoutState(t, err, CheckoutElsewhere)
		_, err = k.Collect(id, "main", "", "ada")
		checkoutState(t, err, CheckoutElsewhere)
	})

	t.Run("no gates", func(t *testing.T) {
		if _, err := k.Transition(ctx, id, "a", "ada"); err != nil {
			t.Fatal(err)
		}
		if m := lastMove(t, k, id); m.To != "a" {
			t.Fatalf("move %+v", m)
		}
	})
}

func TestTargetCheckoutElsewhereText(t *testing.T) {
	e := &TargetCheckoutError{Item: "sto_1", Kind: "story", Target: "web", State: CheckoutElsewhere, Path: "/w", Session: "s1", Machine: "m-A"}
	msg := e.Error()
	for _, want := range []string{"on another machine, an unnamed host (machine m-A)", "present the move on an unnamed host", "satelle story release sto_1 --session s1"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("%q lacks %q", msg, want)
		}
	}
	if strings.Contains(msg, "moved") || strings.Contains(msg, "re-seat") || strings.Contains(msg, "satelle doctor") {
		t.Fatalf("%q", msg)
	}
}

func TestTargetSeatSameMachineStillMoved(t *testing.T) {
	f, w, _ := linkedFix(t)
	k, _ := f.open(t)
	id := seatAtMachine(t, k, "m-A", "host-A", w)
	if err := os.Rename(w, w+".away"); err != nil {
		t.Fatal(err)
	}
	_, err := k.Transition(context.Background(), id, "c", "ada")
	if tce := checkoutState(t, err, CheckoutMoved); tce.Seated != w {
		t.Fatalf("tce %+v", tce)
	}
}

func TestTargetSeatUnrecordedMachineStillMoved(t *testing.T) {
	f, w, _ := linkedFix(t)
	k, _ := f.open(t)
	id := seatAtMachine(t, k, "", "", w)
	k.Machine, k.Host = "m-B", "host-B"
	if err := os.Rename(w, w+".away"); err != nil {
		t.Fatal(err)
	}
	_, err := k.Transition(context.Background(), id, "c", "ada")
	if tce := checkoutState(t, err, CheckoutMoved); tce.Seated != w {
		t.Fatalf("tce %+v", tce)
	}
}

func TestTargetSeatSameMachineSwapped(t *testing.T) {
	f, w, _ := linkedFix(t)
	k, _ := f.open(t)
	id := seatAtMachine(t, k, "m-A", "host-A", w)
	if err := os.Rename(w, w+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.tgt, w); err != nil {
		t.Fatal(err)
	}
	_, err := k.Transition(context.Background(), id, "c", "ada")
	checkoutState(t, err, CheckoutSwapped)
}
