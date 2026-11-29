package kernel

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

func seatEvent(t *testing.T, kind string, v any) ledger.Event {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return ledger.Event{Item: "sto_1", Kind: kind, Payload: b}
}

func boundAt(t *testing.T, session, location, checkout string) ledger.Event {
	return seatEvent(t, item.KindSeatBound, item.Seat{Session: session, Location: location, Checkout: checkout})
}

func releasedBy(t *testing.T, session string) ledger.Event {
	return seatEvent(t, item.KindSeatReleased, item.SeatRelease{Session: session})
}

func TestLiveCheckout(t *testing.T) {
	const ck, w = "/src/web", "/src/web-w1"
	it := item.Item{ID: "sto_1", Repo: "web"}
	cases := []struct {
		name   string
		events []ledger.Event
		want   string
		state  string
		found  []string
	}{
		{name: "no seat"},
		{name: "one live seat", events: []ledger.Event{boundAt(t, "s1", "local:"+w, w)}, want: w},
		{name: "one live seat at the checkout", events: []ledger.Event{boundAt(t, "s1", "local:"+ck, ck)}, want: ck},
		{name: "two live seats on one checkout", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
			boundAt(t, "s2", "remote:n1", w),
		}, want: w},
		{name: "two live seats on different checkouts", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
			boundAt(t, "s2", "remote:n1", ck),
		}, state: CheckoutSplit, found: []string{"s1", w, "s2", ck}},
		{name: "a released seat and a later live one", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
			releasedBy(t, "s1"),
			boundAt(t, "s2", "local:"+ck, ck),
		}, want: ck},
		{name: "a live seat after a later released one", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
			boundAt(t, "s2", "local:"+ck, ck),
			releasedBy(t, "s2"),
		}, want: w},
		{name: "a session re-seated elsewhere", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
			boundAt(t, "s1", "local:"+ck, ck),
		}, want: ck},
		{name: "all released and none re-seated", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
			boundAt(t, "s2", "local:"+ck, ck),
			releasedBy(t, "s1"),
			releasedBy(t, "s2"),
		}},
		{name: "an unrecorded seat beside a recorded one", events: []ledger.Event{
			boundAt(t, "s1", "local:/elsewhere", ""),
			boundAt(t, "s2", "local:"+w, w),
		}, want: w},
		{name: "only unrecorded seats", events: []ledger.Event{
			boundAt(t, "s1", "local:/elsewhere", ""),
			boundAt(t, "s2", "remote:n1", ""),
		}, state: CheckoutNotRecorded},
		{name: "an unrecorded seat released", events: []ledger.Event{
			boundAt(t, "s1", "local:/elsewhere", ""),
			releasedBy(t, "s1"),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LiveCheckout(it, tc.events)
			if tc.state == "" {
				if err != nil || got != tc.want {
					t.Fatalf("LiveCheckout = %q, %v; want %q, nil", got, err, tc.want)
				}
				return
			}
			var tce *TargetCheckoutError
			if !errors.As(err, &tce) || tce.State != tc.state {
				t.Fatalf("LiveCheckout = %q, %v; want state %q", got, err, tc.state)
			}
			if got != "" || tce.Item != it.ID || tce.Target != "web" {
				t.Fatalf("LiveCheckout = %q, %+v; want no checkout, item %s, target web", got, tce, it.ID)
			}
			msg := err.Error()
			for _, f := range tc.found {
				if !strings.Contains(tce.Found, f) || !strings.Contains(msg, f) {
					t.Errorf("found %q, message %q: want %q named", tce.Found, msg, f)
				}
			}
		})
	}
}

func TestWorktreeSeat(t *testing.T) {
	const ck, w = "/src/web", "/src/web-w1"
	target := item.Item{ID: "sto_1", Repo: "web"}
	cases := []struct {
		name    string
		it      item.Item
		events  []ledger.Event
		session string
		want    string
		ok      bool
	}{
		{name: "a seat at a linked worktree", it: target, session: "s1", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
		}, want: w, ok: true},
		{name: "a seat at the checkout", it: target, session: "s1", events: []ledger.Event{
			boundAt(t, "s1", "local:"+ck, ck),
		}, want: ck, ok: true},
		{name: "the session's own seat beside another's", it: target, session: "s2", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
			boundAt(t, "s2", "local:"+ck, ck),
		}, want: ck, ok: true},
		{name: "a released seat", it: target, session: "s1", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
			releasedBy(t, "s1"),
		}},
		{name: "another session's seat", it: target, session: "s2", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
		}},
		{name: "a location other than the checkout", it: target, session: "s1", events: []ledger.Event{
			boundAt(t, "s1", "local:/control", ck),
		}},
		{name: "a remote seat", it: target, session: "s1", events: []ledger.Event{
			boundAt(t, "s1", "remote:n1", ck),
		}},
		{name: "no recorded checkout", it: target, session: "s1", events: []ledger.Event{
			boundAt(t, "s1", "local:", ""),
		}},
		{name: "a self item", it: item.Item{ID: "sto_1"}, session: "s1", events: []ledger.Event{
			boundAt(t, "s1", "local:"+w, w),
		}},
		{name: "no seat", it: target, session: "s1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := WorktreeSeat(tc.it, tc.events, tc.session)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("WorktreeSeat = %q, %v; want %q, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}
