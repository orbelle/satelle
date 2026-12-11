//go:build !windows

package kernel

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/seatlife"
	"github.com/bobmcallan/satelle/internal/workflow"
)

type standings map[string]seatlife.Standing

func (standings) Own(string) error    { return nil }
func (standings) Forget(string) error { return nil }
func (s standings) Standing(_ string, seat item.Seat) (seatlife.Standing, seatlife.Evidence) {
	if st, ok := s[seat.Session]; ok {
		return st, "fake"
	}
	return seatlife.Unverified, "fake"
}

const goneExtra = `
[states.n]
[states.u]
[states.s]
[states.e]
performer = { agent = "r1", skill = "review" }
[gates.docs-only]
skill = "review"
agent = "r1"
paths = ["nomatch/**"]
[[transition]]
from = ["b"]
to = "n"
groups = [{ gates = ["code-ac"] }]
[[transition]]
from = ["b"]
to = "u"
[[transition]]
from = ["b"]
to = "s"
groups = [{ gates = ["docs-only"] }]
[[transition]]
from = ["b"]
to = "e"
[[transition]]
from = ["e"]
to = "n"
groups = [{ gates = ["code-ac"] }]
[[transition]]
from = ["e"]
to = "u"
`

type goneFix struct {
	f  *targetFix
	k  *Kernel
	d  *fakeDispatcher
	w  string
	it item.Item
	st standings
}

func newGoneFix(t *testing.T) *goneFix {
	t.Helper()
	f, w, _ := linkedFix(t)
	f.extra = goneExtra
	k, d := f.open(t)
	k.Machine = "m1"
	st := standings{}
	k.Sessions = st
	return &goneFix{f: f, k: k, d: d, w: w, it: atB(t, k, "web"), st: st}
}

func (g *goneFix) seat(t *testing.T, session, at string, standing seatlife.Standing) {
	t.Helper()
	if _, err := g.k.Seat(g.it.ID, session, "local:"+at, "", "ada"); err != nil {
		t.Fatal(err)
	}
	g.st[session] = standing
}

func (g *goneFix) mainSetup(t *testing.T) {
	t.Helper()
	g.seat(t, "s-dead", g.w, seatlife.Gone)
	g.seat(t, "s-mover", g.f.ctl, seatlife.Here)
}

func (g *goneFix) folded(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, s := range item.FoldSeats(chainOf(t, g.k, g.it.ID)) {
		out = append(out, s.Session)
	}
	return out
}

func (g *goneFix) goneReleases(t *testing.T, session string) []item.SeatRelease {
	t.Helper()
	var out []item.SeatRelease
	for _, e := range chainOf(t, g.k, g.it.ID) {
		var r item.SeatRelease
		if e.Kind == item.KindSeatReleased && e.Decode(&r) == nil && r.Session == session {
			out = append(out, r)
		}
	}
	return out
}

func (g *goneFix) kept(t *testing.T, session string) {
	t.Helper()
	if rs := g.goneReleases(t, session); len(rs) != 0 {
		t.Fatalf("%s was released: %+v", session, rs)
	}
	if !slices.Contains(g.folded(t), session) {
		t.Fatalf("%s is no longer seated: %v", session, g.folded(t))
	}
}

func (g *goneFix) releasedInOrder(t *testing.T, session string) {
	t.Helper()
	lastGate, rel, moved := -1, -1, -1
	for i, e := range chainOf(t, g.k, g.it.ID) {
		switch e.Kind {
		case gate.KindRun:
			lastGate = i
		case item.KindSeatReleased:
			var r item.SeatRelease
			if e.Decode(&r) == nil && r.Session == session {
				if r.Reason != item.ReleaseSessionGone {
					t.Fatalf("release reason %q", r.Reason)
				}
				rel = i
			}
		case item.KindTransitioned:
			moved = i
		}
	}
	if lastGate < 0 || rel <= lastGate || moved <= rel {
		t.Fatalf("gate %d, release %d, move %d: the release must follow the last gate finish and precede the move", lastGate, rel, moved)
	}
}

func (g *goneFix) candidates(t *testing.T, to string) []item.Seat {
	t.Helper()
	cur, err := g.k.Get(g.it.ID)
	if err != nil {
		t.Fatal(err)
	}
	return g.k.goneCandidates(cur, chainOf(t, g.k, g.it.ID), mustWorkflow(t, g.k, cur), mustFind(t, g.k, cur, to), "s-mover")
}

func splitRefusal(t *testing.T, err error, want ...string) {
	t.Helper()
	msg := checkoutState(t, err, CheckoutSplit).Error()
	for _, w := range want {
		if !strings.Contains(msg, w) {
			t.Fatalf("%q lacks %q", msg, w)
		}
	}
}

func TestMoveReleasesAnchoredGoneSeatAtNonTreeState(t *testing.T) {
	ctx := context.Background()
	positive := func(t *testing.T, g *goneFix, to string) {
		t.Helper()
		res, err := g.k.TransitionAs(ctx, g.it.ID, to, "ada", "s-mover")
		if err != nil || !res.Moved {
			t.Fatalf("move %+v %v", res, err)
		}
		if !slices.Equal(res.ReleasedGone, []string{"s-dead"}) {
			t.Fatalf("released gone %v", res.ReleasedGone)
		}
		g.releasedInOrder(t, "s-dead")
		if len(g.d.reqs) == 0 || g.d.reqs[0].Target == nil || g.d.reqs[0].Target.Worktree != g.f.tgt {
			t.Fatalf("judged %+v, want the anchor's checkout %s", g.d.reqs, g.f.tgt)
		}
	}
	t.Run("terminal", func(t *testing.T) {
		g := newGoneFix(t)
		g.mainSetup(t)
		positive(t, g, "c")
	})
	t.Run("non-terminal", func(t *testing.T) {
		g := newGoneFix(t)
		g.mainSetup(t)
		positive(t, g, "n")
		if got := g.folded(t); !slices.Equal(got, []string{"s-mover"}) {
			t.Fatalf("seats %v", got)
		}
	})
	t.Run("gone worktree removed", func(t *testing.T) {
		g := newGoneFix(t)
		g.mainSetup(t)
		gittest.Git(t, g.f.tgt, "worktree", "remove", "--force", g.w)
		positive(t, g, "n")
	})
	t.Run("rejecting gate", func(t *testing.T) {
		g := newGoneFix(t)
		g.mainSetup(t)
		g.d.set("r1", reject)
		res, err := g.k.TransitionAs(ctx, g.it.ID, "c", "ada", "s-mover")
		if err != nil || res.Moved || len(res.Rejects()) == 0 || len(res.ReleasedGone) != 0 {
			t.Fatalf("move %+v %v", res, err)
		}
		if lastMove(t, g.k, g.it.ID).To != "b" {
			t.Fatal("a rejected move moved")
		}
		g.kept(t, "s-dead")
		t.Run("retry", func(t *testing.T) {
			if c := g.candidates(t, "c"); len(c) != 1 || c[0].Session != "s-dead" {
				t.Fatalf("candidates %+v", c)
			}
			g.d.set("r1", accept)
			res, err := g.k.TransitionAs(ctx, g.it.ID, "c", "ada", "s-mover")
			if err != nil || !res.Moved || !slices.Equal(res.ReleasedGone, []string{"s-dead"}) {
				t.Fatalf("retry %+v %v", res, err)
			}
			g.releasedInOrder(t, "s-dead")
		})
	})
	t.Run("anchor elsewhere", func(t *testing.T) {
		g := newGoneFix(t)
		g.k.Machine = "m2"
		g.seat(t, "s-dead", g.f.ctl, seatlife.Gone)
		g.seat(t, "s-a", g.w, seatlife.Elsewhere)
		g.k.Machine = "m1"
		_, err := g.k.TransitionAs(ctx, g.it.ID, "c", "ada", "s-mover")
		splitRefusal(t, err, "s-dead", "s-a", g.w, g.f.tgt)
		if kindCount(t, g.k, g.it.ID, gate.KindRun) != 0 {
			t.Fatal("a refused move judged")
		}
		g.kept(t, "s-dead")
	})
	t.Run("anchor worktree removed", func(t *testing.T) {
		g := newGoneFix(t)
		g.seat(t, "s-dead", g.f.ctl, seatlife.Gone)
		g.seat(t, "s-mover", g.w, seatlife.Here)
		gittest.Git(t, g.f.tgt, "worktree", "remove", "--force", g.w)
		_, err := g.k.TransitionAs(ctx, g.it.ID, "c", "ada", "s-mover")
		splitRefusal(t, err, "s-dead", "s-mover", g.w, g.f.tgt)
		if kindCount(t, g.k, g.it.ID, gate.KindRun) != 0 {
			t.Fatal("a refused move judged")
		}
		g.kept(t, "s-dead")
	})
	t.Run("anchor not here", func(t *testing.T) {
		g := newGoneFix(t)
		g.mainSetup(t)
		g.st["s-mover"] = seatlife.Unverified
		_, err := g.k.TransitionAs(ctx, g.it.ID, "c", "ada", "s-mover")
		splitRefusal(t, err, "s-dead", "s-mover")
		g.kept(t, "s-dead")
	})
	t.Run("ungated", func(t *testing.T) {
		g := newGoneFix(t)
		g.mainSetup(t)
		res, err := g.k.TransitionAs(ctx, g.it.ID, "u", "ada", "s-mover")
		if err != nil || !res.Moved || len(res.ReleasedGone) != 0 {
			t.Fatalf("move %+v %v", res, err)
		}
		if kindCount(t, g.k, g.it.ID, gate.KindRun) != 0 {
			t.Fatal("an ungated move judged")
		}
		g.kept(t, "s-dead")
	})
	t.Run("gates only skip", func(t *testing.T) {
		g := newGoneFix(t)
		g.mainSetup(t)
		res, err := g.k.TransitionAs(ctx, g.it.ID, "s", "ada", "s-mover")
		if err != nil || !res.Moved || len(res.ReleasedGone) != 0 {
			t.Fatalf("move %+v %v", res, err)
		}
		if len(res.Gates) != 1 || res.Gates[0].Result != gate.Skipped {
			t.Fatalf("gates %+v", res.Gates)
		}
		g.kept(t, "s-dead")
	})
	for _, st := range []seatlife.Standing{seatlife.Elsewhere, seatlife.Here, seatlife.Unverified} {
		t.Run("dead seat "+string(st), func(t *testing.T) {
			g := newGoneFix(t)
			g.mainSetup(t)
			g.st["s-dead"] = st
			res, err := g.k.TransitionAs(ctx, g.it.ID, "c", "ada", "s-mover")
			splitRefusal(t, err, "s-dead", "s-mover")
			if len(res.ReleasedGone) != 0 {
				t.Fatalf("released %v", res.ReleasedGone)
			}
			g.kept(t, "s-dead")
		})
	}
	t.Run("mover gone", func(t *testing.T) {
		g := newGoneFix(t)
		g.mainSetup(t)
		g.st["s-mover"] = seatlife.Gone
		if c := g.candidates(t, "c"); len(c) != 1 || c[0].Session != "s-dead" {
			t.Fatalf("candidates %+v", c)
		}
		_, err := g.k.TransitionAs(ctx, g.it.ID, "c", "ada", "s-mover")
		splitRefusal(t, err, "s-dead", "s-mover")
		g.kept(t, "s-mover")
		g.kept(t, "s-dead")
	})
}

func TestMoveKeepsGoneSeatAtTreeState(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, to string
		gated    bool
	}{{"gated", "n", true}, {"ungated", "u", false}} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGoneFix(t)
			if _, err := g.k.Transition(ctx, g.it.ID, "e", "ada"); err != nil {
				t.Fatal(err)
			}
			g.mainSetup(t)
			res, err := g.k.TransitionAs(ctx, g.it.ID, tc.to, "ada", "s-mover")
			if tc.gated {
				splitRefusal(t, err, "s-dead", "s-mover")
			} else if err != nil || !res.Moved {
				t.Fatalf("move %+v %v", res, err)
			}
			if len(res.ReleasedGone) != 0 {
				t.Fatalf("released %v", res.ReleasedGone)
			}
			g.kept(t, "s-dead")
		})
	}
}

func TestMoveKeepsGoneSeatThatIsOnlySeat(t *testing.T) {
	ctx := context.Background()
	t.Run("worktree present", func(t *testing.T) {
		g := newGoneFix(t)
		g.seat(t, "s-dead", g.w, seatlife.Gone)
		res, err := g.k.TransitionAs(ctx, g.it.ID, "n", "ada", "s-mover")
		if err != nil || !res.Moved || len(res.ReleasedGone) != 0 {
			t.Fatalf("move %+v %v", res, err)
		}
		if len(g.d.reqs) == 0 || g.d.reqs[0].Target == nil || g.d.reqs[0].Target.Worktree != g.w {
			t.Fatalf("judged %+v, want the gone seat's worktree %s", g.d.reqs, g.w)
		}
		g.kept(t, "s-dead")
	})
	t.Run("worktree removed", func(t *testing.T) {
		g := newGoneFix(t)
		g.seat(t, "s-dead", g.w, seatlife.Gone)
		gittest.Git(t, g.f.tgt, "worktree", "remove", "--force", g.w)
		_, err := g.k.TransitionAs(ctx, g.it.ID, "n", "ada", "s-mover")
		checkoutState(t, err, CheckoutMoved)
		if kindCount(t, g.k, g.it.ID, gate.KindRun) != 0 {
			t.Fatal("a refused move judged")
		}
		g.kept(t, "s-dead")
	})
}

func mustWorkflow(t *testing.T, k *Kernel, it item.Item) *workflow.Workflow {
	t.Helper()
	w, err := k.workflowOf(it)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func mustFind(t *testing.T, k *Kernel, it item.Item, to string) *workflow.Transition {
	t.Helper()
	tr, err := mustWorkflow(t, k, it).Find(it.Status, to, "")
	if err != nil {
		t.Fatal(err)
	}
	return tr
}
