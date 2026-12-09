//go:build !windows

package kernel

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
)

func TestStaleBaseNamesSeatBase(t *testing.T) {
	f := targetFixture(t, true)
	k, d := f.open(t)
	ctx := context.Background()
	tgtHead := revParse(t, f.tgt, "HEAD")

	releasedOn := func(t *testing.T, missing, seatBase string) item.Item {
		t.Helper()
		it := atB(t, k, "web")
		appends := []struct {
			kind string
			body any
		}{
			{item.KindUpdated, item.Fields{Base: ptr(missing)}},
			{item.KindSeatBound, item.Seat{Session: "s1", Location: "local:" + f.ctl, Checkout: f.tgt, Base: seatBase}},
			{item.KindSeatReleased, item.SeatRelease{Session: "s1"}},
		}
		for _, a := range appends {
			if _, err := k.Ledger.Append(it.ID, a.kind, "ada", a.body); err != nil {
				t.Fatal(err)
			}
		}
		return it
	}

	t.Run("seat base exists", func(t *testing.T) {
		missing := strings.Repeat("1", 40)
		it := releasedOn(t, missing, tgtHead)
		calls := len(d.calls)
		_, err := k.Transition(ctx, it.ID, "c", "ada")
		var stale *StaleBaseError
		if !errors.As(err, &stale) || !stale.Unknown || stale.Base != missing || stale.SeatBase != tgtHead {
			t.Fatalf("err = %v (%+v), want an unknown-base stop naming seat base %s", err, stale, tgtHead)
		}
		for _, want := range []string{"is not a commit in this repository", "satelle story seat " + it.ID + " --base " + tgtHead} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err %q does not contain %q", err, want)
			}
		}
		if len(d.calls) != calls {
			t.Fatalf("gates dispatched on a missing base: %v", d.calls[calls:])
		}
	})

	t.Run("no usable seat base", func(t *testing.T) {
		missing, seatMissing := strings.Repeat("2", 40), strings.Repeat("3", 40)
		it := releasedOn(t, missing, seatMissing)
		calls := len(d.calls)
		_, err := k.Transition(ctx, it.ID, "c", "ada")
		var stale *StaleBaseError
		if !errors.As(err, &stale) || !stale.Unknown || stale.SeatBase != "" {
			t.Fatalf("err = %v (%+v), want an unknown-base stop with no seat base", err, stale)
		}
		if !strings.Contains(err.Error(), "--base <ref>") || strings.Contains(err.Error(), seatMissing) {
			t.Fatalf("err %q, want today's --base <ref> text without the seat's missing base", err)
		}
		if len(d.calls) != calls {
			t.Fatalf("gates dispatched on a missing base: %v", d.calls[calls:])
		}
	})
}
