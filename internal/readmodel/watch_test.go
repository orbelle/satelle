package readmodel

import (
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/wire/localpb"
)

func TestNotifierHoldsBurstWhileApplying(t *testing.T) {
	n := newNotifier(func(p string) *localpb.WatchResponse { return &localpb.WatchResponse{Project: p} })
	w := n.subscribe(nil)
	defer n.unsubscribe(w)
	release := n.Hold("p")
	n.Changed("p")
	time.Sleep(2 * BurstQuiet)
	n.Changed("p")
	select {
	case <-w.ch:
		t.Fatal("notified while an apply was in flight and before BurstMax")
	case <-time.After(BurstQuiet / 2):
	}
	release()
	select {
	case <-w.ch:
	case <-time.After(BurstMax):
		t.Fatal("no notification after the apply ended")
	}
	select {
	case <-w.ch:
		t.Fatal("a second notification for one burst")
	case <-time.After(2 * BurstQuiet):
	}
}

func TestNotifierHoldStillFiresAtBurstMax(t *testing.T) {
	n := newNotifier(func(p string) *localpb.WatchResponse { return &localpb.WatchResponse{Project: p} })
	w := n.subscribe(nil)
	defer n.unsubscribe(w)
	release := n.Hold("p")
	defer release()
	start := time.Now()
	n.Changed("p")
	select {
	case <-w.ch:
		if d := time.Since(start); d < BurstMax-50*time.Millisecond {
			t.Fatalf("notified after %s while held, want about %s", d, BurstMax)
		}
	case <-time.After(3 * BurstMax):
		t.Fatal("a held burst never notified")
	}
}
