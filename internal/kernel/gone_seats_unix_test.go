//go:build linux || darwin

package kernel

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/gate"
	"github.com/bobmcallan/satelle/internal/gittest"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/procgroup"
	"github.com/bobmcallan/satelle/internal/seatlife"
	"github.com/bobmcallan/satelle/internal/workflow"
)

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
	f    *targetFix
	k    *Kernel
	d    *fakeDispatcher
	w    string
	it   item.Item
	home string
}

func newGoneFix(t *testing.T) *goneFix {
	t.Helper()
	f, w, _ := linkedFix(t)
	f.extra = goneExtra
	k, d := f.open(t)
	f.pin(t, k)
	k.Machine = "m1"
	home := t.TempDir()
	k.Sessions = seatlife.Recorder{Home: home}
	return &goneFix{f: f, k: k, d: d, w: w, it: atB(t, k, "web"), home: home}
}

func (g *goneFix) seat(t *testing.T, session, at string, standing seatlife.Standing) {
	t.Helper()
	machine := g.k.Machine
	if standing == seatlife.Elsewhere {
		g.k.Machine = "m2"
	}
	_, err := g.k.Seat(g.it.ID, session, "local:"+at, "", "ada")
	g.k.Machine = machine
	if err != nil {
		t.Fatal(err)
	}
	g.own(t, session, standing)
}

func (g *goneFix) own(t *testing.T, session string, standing seatlife.Standing) {
	t.Helper()
	var err error
	switch standing {
	case seatlife.Gone:
		err = seatlife.Own(g.home, session, exitedProc(t))
	case seatlife.Unverified:
		err = seatlife.Forget(g.home, session)
	default:
		err = seatlife.Own(g.home, session, procgroup.Self())
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range item.FoldSeats(chainOf(t, g.k, g.it.ID)) {
		if s.Session != session {
			continue
		}
		if got, ev := (seatlife.Recorder{Home: g.home}).Standing(g.k.Machine, s); got != standing {
			t.Fatalf("%s classes %s (%s), want %s", session, got, ev, standing)
		}
	}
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
	if lastGate < 0 || moved <= lastGate || rel <= moved {
		t.Fatalf("gate %d, move %d, release %d: the release must follow the gates and the recorded move", lastGate, moved, rel)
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
		g.seat(t, "s-dead", g.f.ctl, seatlife.Gone)
		g.seat(t, "s-a", g.w, seatlife.Elsewhere)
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
		g.seat(t, "s-dead", g.w, seatlife.Gone)
		g.seat(t, "s-mover", g.f.ctl, seatlife.Unverified)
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
			g.seat(t, "s-dead", g.w, st)
			g.seat(t, "s-mover", g.f.ctl, seatlife.Here)
			res, err := g.k.TransitionAs(ctx, g.it.ID, "c", "ada", "s-mover")
			splitRefusal(t, err, "s-dead", "s-mover")
			if len(res.ReleasedGone) != 0 {
				t.Fatalf("released %v", res.ReleasedGone)
			}
			g.kept(t, "s-dead")
		})
	}
	t.Run("owner back before release", func(t *testing.T) {
		g := newGoneFix(t)
		g.mainSetup(t)
		c := g.candidates(t, "c")
		if len(c) != 1 || c[0].Session != "s-dead" {
			t.Fatalf("candidates %+v", c)
		}
		g.own(t, "s-dead", seatlife.Here)
		got, err := g.k.releaseGone(g.it.ID, c, "ada")
		if err != nil || len(got) != 0 {
			t.Fatalf("released %v %v", got, err)
		}
		g.kept(t, "s-dead")
		g.own(t, "s-dead", seatlife.Gone)
		if got, err := g.k.releaseGone(g.it.ID, c, "ada"); err != nil || !slices.Equal(got, []string{"s-dead"}) {
			t.Fatalf("released %v %v", got, err)
		}
	})
	t.Run("mover gone", func(t *testing.T) {
		g := newGoneFix(t)
		g.seat(t, "s-dead", g.w, seatlife.Gone)
		g.seat(t, "s-mover", g.f.ctl, seatlife.Gone)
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
	from := func(t *testing.T, state string) *goneFix {
		t.Helper()
		g := newGoneFix(t)
		if state != "b" {
			if _, err := g.k.Transition(ctx, g.it.ID, state, "ada"); err != nil {
				t.Fatal(err)
			}
		}
		g.mainSetup(t)
		return g
	}
	t.Run("gated", func(t *testing.T) {
		ctl := from(t, "b")
		res, err := ctl.k.TransitionAs(ctx, ctl.it.ID, "n", "ada", "s-mover")
		if err != nil || !res.Moved || !slices.Equal(res.ReleasedGone, []string{"s-dead"}) {
			t.Fatalf("control from b (no tree edit): %+v %v, want s-dead released", res, err)
		}
		g := from(t, "e")
		res, err = g.k.TransitionAs(ctx, g.it.ID, "n", "ada", "s-mover")
		splitRefusal(t, err, "s-dead", "s-mover")
		if len(res.ReleasedGone) != 0 {
			t.Fatalf("released %v", res.ReleasedGone)
		}
		g.kept(t, "s-dead")
	})
	t.Run("ungated", func(t *testing.T) {
		g := from(t, "e")
		res, err := g.k.TransitionAs(ctx, g.it.ID, "u", "ada", "s-mover")
		if err != nil || !res.Moved || len(res.ReleasedGone) != 0 {
			t.Fatalf("move %+v %v", res, err)
		}
		g.kept(t, "s-dead")
	})
}

func TestMoveKeepsGoneSeatThatIsOnlySeat(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T, anchor, removed bool) *goneFix {
		t.Helper()
		g := newGoneFix(t)
		g.seat(t, "s-dead", g.w, seatlife.Gone)
		if anchor {
			g.seat(t, "s-mover", g.f.ctl, seatlife.Here)
		}
		if removed {
			gittest.Git(t, g.f.tgt, "worktree", "remove", "--force", g.w)
		}
		return g
	}
	judged := func(t *testing.T, g *goneFix, want string) {
		t.Helper()
		if len(g.d.reqs) == 0 || g.d.reqs[0].Target == nil || g.d.reqs[0].Target.Worktree != want {
			t.Fatalf("judged %+v, want %s", g.d.reqs, want)
		}
	}
	for _, removed := range []bool{false, true} {
		name := "worktree present"
		if removed {
			name = "worktree removed"
		}
		t.Run(name, func(t *testing.T) {
			ctl := setup(t, true, removed)
			res, err := ctl.k.TransitionAs(ctx, ctl.it.ID, "n", "ada", "s-mover")
			if err != nil || !res.Moved || !slices.Equal(res.ReleasedGone, []string{"s-dead"}) {
				t.Fatalf("control with a live anchor: %+v %v, want s-dead released", res, err)
			}
			judged(t, ctl, ctl.f.tgt)

			g := setup(t, false, removed)
			res, err = g.k.TransitionAs(ctx, g.it.ID, "n", "ada", "s-mover")
			if removed {
				checkoutState(t, err, CheckoutMoved)
				if kindCount(t, g.k, g.it.ID, gate.KindRun) != 0 {
					t.Fatal("a refused move judged")
				}
			} else {
				if err != nil || !res.Moved {
					t.Fatalf("move %+v %v", res, err)
				}
				judged(t, g, g.w)
			}
			if len(res.ReleasedGone) != 0 {
				t.Fatalf("released %v", res.ReleasedGone)
			}
			g.kept(t, "s-dead")
		})
	}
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
