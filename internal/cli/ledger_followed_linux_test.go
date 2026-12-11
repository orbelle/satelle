//go:build linux

package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/procgroup"
	"github.com/bobmcallan/satelle/internal/wire/fakeserver"
)

type followedFixture struct {
	srv   *fakeserver.Server
	a     machine
	f     *follower
	story string
}

func provenFollowedProject(t *testing.T) followedFixture {
	t.Helper()
	srv := fakeserver.Start(t, testToken)
	a, _ := boundPair(t, srv)
	a.use(t)
	wakeFixture(t, a.dir)
	approvedStory(t, "member")
	id := createID(t, "story", "create", "--title", "closed on a", "--criteria", "c")
	must(t, "story", "set", id, "--status", "approved")
	must(t, "story", "set", id, "--status", "done")
	machine, host := thisMachine(t)
	staleSeat(t, id, "s-a", machine, host)
	enableWake(t, a.dir)

	f, out := followerHere(t, binding{})
	for range 3 {
		if pass, _ := f.passOnce(context.Background()); pass.Reason != "" {
			t.Fatalf("follow's pass failed: %s\n%s", pass.Reason, out.String())
		}
		if syncStateOf(t).FollowProvenMarks != "" {
			break
		}
	}
	if syncStateOf(t).FollowProvenMarks == "" {
		t.Fatal("follow's quiescent pass recorded no proof")
	}
	seedFollow(t, procgroup.Self(), true, time.Now())
	return followedFixture{srv: srv, a: a, f: f, story: id}
}

func TestFollowedTimerReleasesOnFollowsProof(t *testing.T) {
	fx := provenFollowedProject(t)
	calls := len(fx.srv.Calls())
	out := autosync(t, fx.a)

	if n := len(fx.srv.Calls()); n != calls {
		t.Errorf("the followed pass made %d store call(s)", n-calls)
	}
	if !endsReleased(chain(t, fx.story), "s-a") {
		t.Errorf("%s's chain does not end in a release by %s:\n%s", fx.story, syncServiceName, out)
	}
	if !strings.Contains(out, "wake release: fired") {
		t.Fatalf("the followed pass did not fire the wake:\n%s", out)
	}
	fired := wakeFires(t)
	if len(fired) != 1 {
		t.Fatalf("%d queue.fired, want 1", len(fired))
	}
	var fire item.QueueFire
	if err := json.Unmarshal(fired[0].Payload, &fire); err != nil {
		t.Fatal(err)
	}
	if storeEndsReleased(fx.srv, fx.story) || len(fx.srv.Events("shared", fire.Run)) != 0 {
		t.Fatalf("the timer pushed the release or the fire")
	}

	if pass, _ := fx.f.passOnce(context.Background()); pass.Reason != "" {
		t.Fatalf("follow's next pass failed: %s", pass.Reason)
	}
	if !storeEndsReleased(fx.srv, fx.story) {
		t.Errorf("follow's next pass did not push the release of %s", fx.story)
	}
	if len(fx.srv.Events("shared", fire.Run)) == 0 {
		t.Errorf("follow's next pass did not push the woken run %s", fire.Run)
	}
}

func TestFollowedTimerHoldsAfterALocalWrite(t *testing.T) {
	fx := provenFollowedProject(t)
	other := createID(t, "story", "create", "--title", "written after follow's pass", "--criteria", "c")
	must(t, "story", "set", other, "--title", "rewritten after follow's pass")

	calls := len(fx.srv.Calls())
	out := autosync(t, fx.a)

	if n := len(fx.srv.Calls()); n != calls {
		t.Errorf("the followed pass made %d store call(s)", n-calls)
	}
	if s := seatsOn(t, fx.story); len(s) != 1 || s[0].Session != "s-a" {
		t.Errorf("%s: seats %+v, want s-a still bound", fx.story, s)
	}
	l, ok := leftSeat(syncStateOf(t).Unattended, fx.story, "s-a")
	if !ok || !strings.Contains(l.Why, followUnproven) {
		t.Errorf("record left %+v, want %s s-a with %q", syncStateOf(t).Unattended.Left, fx.story, followUnproven)
	}
	if !strings.Contains(out, "wake release: not fired: "+followUnproven) {
		t.Errorf("the held wake does not say why:\n%s", out)
	}
	if n := len(wakeFires(t)); n != 0 {
		t.Errorf("%d queue.fired after a local write, want 0", n)
	}
}

func TestFollowedTimerHoldsAfterAFailedFollowPass(t *testing.T) {
	fx := provenFollowedProject(t)
	fx.srv.SetDown(true)
	if pass, _ := fx.f.passOnce(context.Background()); pass.Reason == "" {
		t.Fatal("follow's pass against a down store did not fail")
	}
	fx.srv.SetDown(false)
	if st := syncStateOf(t); st.FollowProvenMarks != "" || !st.FollowProvenAt.IsZero() {
		t.Fatalf("a failed follow pass kept its proof: %q at %s", st.FollowProvenMarks, st.FollowProvenAt)
	}
	seedFollow(t, procgroup.Self(), true, time.Now())

	calls := len(fx.srv.Calls())
	out := autosync(t, fx.a)

	if n := len(fx.srv.Calls()); n != calls {
		t.Errorf("the followed pass made %d store call(s)", n-calls)
	}
	if s := seatsOn(t, fx.story); len(s) != 1 || s[0].Session != "s-a" {
		t.Errorf("%s: seats %+v, want s-a still bound", fx.story, s)
	}
	l, ok := leftSeat(syncStateOf(t).Unattended, fx.story, "s-a")
	if !ok || !strings.Contains(l.Why, followNoProof) {
		t.Errorf("record left %+v, want %s s-a with %q", syncStateOf(t).Unattended.Left, fx.story, followNoProof)
	}
	if !strings.Contains(out, "wake release: not fired: "+followNoProof) {
		t.Errorf("the held wake does not say why:\n%s", out)
	}
	if n := len(wakeFires(t)); n != 0 {
		t.Errorf("%d queue.fired after a failed follow pass, want 0", n)
	}
}

func TestTimerSyncsWhenFollowDoesNotCover(t *testing.T) {
	cases := []struct {
		name  string
		seed  func(t *testing.T)
		local bool
	}{
		{"no follow record", func(*testing.T) {}, false},
		{"not connected", func(t *testing.T) { seedFollow(t, procgroup.Self(), false, time.Now()) }, false},
		{"stale beat", func(t *testing.T) {
			seedFollow(t, procgroup.Self(), true, time.Now().Add(-mirror.FollowStale()-time.Second))
		}, false},
		{"follow process gone", func(t *testing.T) { seedFollow(t, killedProc(t), true, time.Now()) }, false},
		{"store set to local", func(t *testing.T) {
			appendLedger(t, mustWd(t), `store = "local"`)
			seedFollow(t, procgroup.Self(), true, time.Now())
		}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := fakeserver.Start(t, testToken)
			a, _ := boundPair(t, srv)
			a.use(t)
			id := createID(t, "story", "create", "--title", "pending on a", "--criteria", "c")
			c.seed(t)
			calls := len(srv.Calls())
			out := autosync(t, a)
			if strings.Contains(out, "skipped sync") {
				t.Fatalf("the pass skipped a project follow does not cover:\n%s", out)
			}
			if st := syncStateOf(t); st.TimerSkipped != "" || st.TimerPassAt.IsZero() {
				t.Errorf("timer record %q at %s, want a full pass", st.TimerSkipped, st.TimerPassAt)
			}
			if c.local {
				if !strings.Contains(out, "ledger store is local") {
					t.Errorf("a local-store project's pass:\n%s", out)
				}
				return
			}
			if len(srv.Calls()) == calls || !strings.Contains(out, "synced with") {
				t.Errorf("the pass made no store call:\n%s", out)
			}
			if _, _, ok := serverItem(t, srv, id); !ok {
				t.Errorf("the store lacks %s after the full pass", id)
			}
		})
	}
}

func mustWd(t *testing.T) string {
	t.Helper()
	r, _ := thisRepoRoot(t)
	return r.Tree
}
