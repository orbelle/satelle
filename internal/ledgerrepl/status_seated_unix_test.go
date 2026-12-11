//go:build !windows

package ledgerrepl

import (
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

func boundBy(session, harness, machine string, seatMachine bool) step {
	return func(t *testing.T, s *ledger.Store) {
		t.Helper()
		if harness != "" || machine != "" {
			s.Origin = &ledger.Origin{Machine: machine, Role: ledger.RoleSession, Harness: harness, Worktree: "/w"}
			defer func() { s.Origin = nil }()
		}
		seat := item.Seat{Session: session, Location: "local:/x"}
		if seatMachine {
			seat.Machine = machine
		}
		app(item.KindSeatBound, seat)(t, s)
	}
}

func TestStatusNamesBothSeatedSessions(t *testing.T) {
	prefix := []step{storyCreated("plan")}
	_, b, o := forkWith(t, prefix,
		[]step{boundBy("s-store", "codex", "m-store", false)},
		[]step{boundBy("s-local", "claude", "m-local", true), moveStep("plan", "in_progress")})
	want := "diverged at 1: both seated: this runtime's session s-local (harness claude, machine m-local, last event item.transitioned at 2), " +
		"the store's session s-store (harness codex, machine m-store, last event seat.bound at 1)"
	if got := statusOf(t, b, o); got != want {
		t.Errorf("status\n%q, want\n%q", got, want)
	}

	title := "t"
	for name, tc := range map[string]struct {
		store, local []step
		want         string
		prefix       bool
	}{
		"same session":    {[]step{boundBy("s", "codex", "m", true)}, []step{boundBy("s", "claude", "m", true)}, "diverged at 1", false},
		"one side seated": {[]step{moveStep("plan", "in_progress")}, []step{boundBy("s", "claude", "m", true)}, "diverged at 1", false},
		"seated and both set": {
			[]step{app(item.KindUpdated, item.Fields{Title: &title}), boundBy("s-store", "codex", "m", true)},
			[]step{app(item.KindUpdated, item.Fields{Title: &title}), boundBy("s-local", "claude", "m", true)},
			"diverged at 1: both set title; both seated: this runtime's session s-local", true,
		},
		"no origin": {
			[]step{boundBy("s-store", "", "", false)},
			[]step{boundBy("s-local", "", "", false)},
			"diverged at 1: both seated: this runtime's session s-local (harness unknown, machine unknown, last event seat.bound at 1), " +
				"the store's session s-store (harness unknown, machine unknown, last event seat.bound at 1)", false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, b, o := forkWith(t, prefix, tc.store, tc.local)
			got := statusOf(t, b, o)
			if tc.prefix && !strings.HasPrefix(got, tc.want) || !tc.prefix && got != tc.want {
				t.Errorf("status %q, want %q", got, tc.want)
			}
		})
	}
}
