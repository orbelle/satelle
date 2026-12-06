//go:build !windows

package ledgerrepl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

type step func(t *testing.T, s *ledger.Store)

func app(kind string, payload any) step {
	return func(t *testing.T, s *ledger.Store) {
		t.Helper()
		if _, err := s.Append("it", kind, "me", payload); err != nil {
			t.Fatal(err)
		}
	}
}

func createdAs(status string, inputs *item.Selection) step {
	kind, title := item.QueueKind, "q"
	return app(item.KindCreated, item.Fields{Kind: &kind, Title: &title, Status: &status, Trigger: &item.Trigger{Workflow: "triage"}, Inputs: inputs})
}

func bindStep(session string) step {
	return app(item.KindSeatBound, item.Seat{Session: session, Location: "local:/x"})
}

func releaseStep(session string) step {
	return app(item.KindSeatReleased, item.SeatRelease{Session: session})
}

func addStep(id, cause string) step {
	return app(item.KindQueueAdded, item.QueueEntry{Item: id, Cause: cause})
}

func fireStep(kept ...string) step {
	return app(item.KindQueueFired, item.QueueFire{Run: "exe_1", Workflow: "triage", Kept: kept})
}

func moveStep(from, to string) step {
	return app(item.KindTransitioned, item.Move{From: from, To: to})
}

func attachStep(operator bool) step {
	return attachNamed("n", operator)
}

func attachNamed(name string, operator bool) step {
	return func(t *testing.T, s *ledger.Store) {
		t.Helper()
		sha, err := s.PutBlob([]byte("body"))
		if err != nil {
			t.Fatal(err)
		}
		app(item.KindAttachmentAdd, item.Attachment{Name: name, SHA256: sha, Size: 4, MediaType: "text/plain", Operator: operator})(t, s)
	}
}

func run(t *testing.T, s *ledger.Store, steps []step) {
	t.Helper()
	for _, st := range steps {
		st(t, s)
	}
}

var sharedQueue = []step{createdAs("plan", nil), bindStep("x"), addStep("s1", "c")}

func forkWith(t *testing.T, prefix, store, local []step) (a, b *ledger.Store, o Objects) {
	t.Helper()
	o = newMem()
	a, b = newStore(t), newStore(t)
	run(t, a, prefix)
	push(t, a, o)
	copyChain(t, a, b, "it")
	run(t, a, store)
	push(t, a, o)
	run(t, b, local)
	return a, b, o
}

func syncOut(t *testing.T, s *ledger.Store, o Objects) (SyncResult, string) {
	t.Helper()
	var out bytes.Buffer
	res, err := repl(s, o, &out).Sync(ctx)
	if err != nil {
		t.Fatalf("sync: %v\n%s", err, out.String())
	}
	return res, out.String()
}

func sameContent(t *testing.T, got, want []ledger.Event) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%d events, want %d", len(got), len(want))
	}
	for i := range got {
		g, w := got[i], want[i]
		if g.ID != w.ID || g.Kind != w.Kind || g.Actor != w.Actor || !g.At.Equal(w.At) || string(g.Payload) != string(w.Payload) {
			t.Errorf("event %d is %+v, want the content of %+v", i, g, w)
		}
	}
}

func rebasedTail(t *testing.T) (a, b *ledger.Store, o Objects, tail []ledger.Event, res SyncResult, out string) {
	t.Helper()
	a, b, o = forkWith(t, sharedQueue,
		[]step{fireStep(), releaseStep("x")},
		[]step{addStep("s2", "c"), releaseStep("x")})
	tail = slices.Clone(chain(t, b, "it")[len(sharedQueue):])
	res, out = syncOut(t, b, o)
	return a, b, o, tail, res, out
}

func TestSyncRebasesCommutingAppends(t *testing.T) {
	a, b, o, tail, res, out := rebasedTail(t)
	if res.Failed() || !slices.Equal(res.Pull.Rebased, []string{"it"}) {
		t.Fatalf("sync %+v\n%s", res, out)
	}
	if got := forksDir(t, b); len(got) != 0 {
		t.Errorf("set aside %v", got)
	}
	theirs, mine := chain(t, a, "it"), chain(t, b, "it")
	if !slices.Equal(hashesOf(mine[:len(theirs)]), hashesOf(theirs)) {
		t.Error("B's chain does not start with the store's")
	}
	sameContent(t, mine[len(theirs):], tail)
	if err := ledger.VerifyChain("it", mine); err != nil {
		t.Fatal(err)
	}
	sameAsStore(t, "B", b, o)
	if !strings.Contains(out, "rebased: it:") {
		t.Errorf("output lacks the rebase:\n%s", out)
	}
}

func TestRebasedChainFoldsAlikeOnBothLocations(t *testing.T) {
	a, b, o, _, res, out := rebasedTail(t)
	if res.Failed() {
		t.Fatalf("B's sync %+v\n%s", res, out)
	}
	if res, out := syncOut(t, a, o); res.Failed() {
		t.Fatalf("A's sync %+v\n%s", res, out)
	}
	if !bytes.Equal(chainFile(t, a, "it"), chainFile(t, b, "it")) {
		t.Fatal("A and B hold different chains")
	}
	ca, cb := chain(t, a, "it"), chain(t, b, "it")
	ia, err := item.Fold(ca)
	if err != nil {
		t.Fatal(err)
	}
	ib, err := item.Fold(cb)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ia, ib) {
		t.Errorf("A folds %+v, B %+v", ia, ib)
	}
	if !reflect.DeepEqual(item.FoldSeats(ca), item.FoldSeats(cb)) {
		t.Error("A and B fold different seats")
	}
	qa, qb := item.FoldQueue(ca), item.FoldQueue(cb)
	if !slices.Equal(qa.Explicit, []string{"s2"}) || !slices.Equal(qb.Explicit, []string{"s2"}) || !maps.Equal(qa.Causes, qb.Causes) {
		t.Errorf("queues %+v and %+v, want s2 alone", qa, qb)
	}
	if qa.LastFire == nil || len(qa.LastFire.Kept) != 0 || len(qa.Fires) != 1 {
		t.Errorf("the fire changed: %+v", qa.LastFire)
	}
	for name, s := range map[string]*ledger.Store{"A": a, "B": b} {
		if res, out := syncOut(t, s, o); res.Failed() || res.Push.Events != 0 || res.Pull.Events != 0 {
			t.Errorf("%s's idle pass %+v\n%s", name, res, out)
		}
	}
}

type untouched struct {
	file    []byte
	objects map[string][]byte
}

func snapshot(t *testing.T, b *ledger.Store, o Objects) untouched {
	return untouched{file: chainFile(t, b, "it"), objects: objectsOf(t, o)}
}

func (u untouched) check(t *testing.T, b *ledger.Store, o Objects, res SyncResult) {
	t.Helper()
	if !bytes.Equal(u.file, chainFile(t, b, "it")) {
		t.Error("B's chain changed")
	}
	if !maps.EqualFunc(u.objects, objectsOf(t, o), bytes.Equal) {
		t.Error("the store changed")
	}
	if got := forksDir(t, b); len(got) != 0 {
		t.Errorf("set aside %v", got)
	}
	if len(res.Pull.Rebased) != 0 {
		t.Errorf("rebased %v", res.Pull.Rebased)
	}
	if !res.Failed() {
		t.Error("a conflict did not fail the pass")
	}
}

func TestSyncRefusesAQueueAddOfAClaimedMember(t *testing.T) {
	a, b, o := forkWith(t, sharedQueue, []step{fireStep()}, []step{addStep("s1", "c2")})
	before := snapshot(t, b, o)
	res, out := syncOut(t, b, o)
	before.check(t, b, o, res)
	if want := "conflict: it at event 3: this runtime's queue.added does not commute with the store's queue.fired (event 3)"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	if q := item.FoldQueue(chain(t, a, "it")); slices.Contains(q.Explicit, "s1") {
		t.Errorf("the store's queue holds s1 again: %+v", q)
	}
}

func TestSyncRebasesASeatReleasePastATransition(t *testing.T) {
	a, b, o := forkWith(t, []step{createdAs("backlog", nil), bindStep("x")}, []step{moveStep("backlog", "plan")}, []step{releaseStep("x")})
	res, out := syncOut(t, b, o)
	if res.Failed() || !slices.Equal(res.Pull.Rebased, []string{"it"}) {
		t.Fatalf("sync %+v\n%s", res, out)
	}
	sameAsStore(t, "B", b, o)
	mine := chain(t, b, "it")
	if len(mine) != len(chain(t, a, "it"))+1 {
		t.Fatalf("B holds %d events", len(mine))
	}
	if seats := item.FoldSeats(mine); len(seats) != 0 {
		t.Errorf("seats %+v", seats)
	}
	if it, err := item.Fold(mine); err != nil || it.Status != "plan" {
		t.Errorf("fold %+v %v", it, err)
	}
}

func TestPullRebasesWithoutSync(t *testing.T) {
	_, b, o := forkWith(t, sharedQueue, []step{releaseStep("x")}, []step{addStep("s2", "c")})
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	sts, err := repl(b, o, &bytes.Buffer{}).Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sts) != 1 || sts[0].State != Ahead {
		t.Fatalf("status %+v", sts)
	}
	if res, out := push(t, b, o); res.Failed() || res.Events != 1 {
		t.Fatalf("push %+v\n%s", res, out)
	}
	sameAsStore(t, "B", b, o)
}

func TestSyncReportsATransitionConflict(t *testing.T) {
	_, b, o := forkWith(t, []step{createdAs("plan", nil), bindStep("x")}, []step{moveStep("plan", "in_progress")}, []step{releaseStep("x"), moveStep("plan", "blocked")})
	before := snapshot(t, b, o)
	mine := slices.Clone(chain(t, b, "it")[2:])
	res, out := syncOut(t, b, o)
	before.check(t, b, o, res)
	want := "conflict at 2: this runtime's transition plan → blocked, the store's transition plan → in_progress"
	if len(res.Unsynced) != 1 || res.Unsynced[0].State != want {
		t.Fatalf("unsynced %+v", res.Unsynced)
	}
	if line := "conflict: it at event 3: this runtime's transition plan → blocked does not commute with the store's transition plan → in_progress (event 2)"; !strings.Contains(out, line) {
		t.Errorf("output lacks %q:\n%s", line, out)
	}
	if len(res.Pull.Diverged) != 1 {
		t.Fatalf("diverged %+v", res.Pull.Diverged)
	}
	c := res.Pull.Diverged[0].Conflict
	if c == nil || c.Local == nil || c.Store == nil || *c.Local != (item.Move{From: "plan", To: "blocked"}) || *c.Store != (item.Move{From: "plan", To: "in_progress"}) {
		t.Fatalf("conflict %+v", c)
	}
	done, _, err := repl(b, o, &bytes.Buffer{}).Adopt(ctx, []string{"it"})
	if err != nil || len(done) != 1 {
		t.Fatalf("adopt %+v %v", done, err)
	}
	if got := readSetAside(t, done[0].Path); !slices.Equal(hashesOf(got), hashesOf(mine)) {
		t.Errorf("set aside %v, want B's %v", idsOf(got), idsOf(mine))
	}
}

func TestSyncReportsEveryNonAllowlistedTailAsAConflict(t *testing.T) {
	gate := func(verdict string) step { return app("gate.run", map[string]string{"gate": "g", "verdict": verdict}) }
	workflow := "triage"
	for _, tc := range []struct {
		name         string
		prefix       []step
		store, local step
		lk, sk       string
	}{
		{"gate.run past a reject", sharedQueue, gate("reject"), gate("accept"), "gate.run", "gate.run"},
		{"bind past a release", sharedQueue, releaseStep("x"), bindStep("y"), "seat.bound", "seat.released"},
		{"update past a gate", sharedQueue, gate("accept"), app(item.KindUpdated, item.Fields{Workflow: &workflow}), "item.updated", "gate.run"},
		{"operator attachment past a transition", sharedQueue, moveStep("plan", "in_progress"), attachStep(true), "attachment.added", "transition plan → in_progress"},
		{"matching transition past an update", sharedQueue, app(item.KindUpdated, item.Fields{Workflow: &workflow}), moveStep("plan", "in_progress"), "transition plan → in_progress", "item.updated"},
		{"matching transition past an attachment of a name on the prefix", slices.Concat(sharedQueue, []step{attachStep(false)}), attachStep(false), moveStep("plan", "in_progress"), "transition plan → in_progress", "attachment.added"},
		{"matching transition past a collect", sharedQueue, app("branch.collected", map[string]string{}), moveStep("plan", "in_progress"), "transition plan → in_progress", "branch.collected"},
		{"matching transition past a gate", sharedQueue, gate("accept"), moveStep("plan", "in_progress"), "transition plan → in_progress", "gate.run"},
		{"release past a bind of the session", sharedQueue, bindStep("x"), releaseStep("x"), "seat.released", "seat.bound"},
		{"add of a claimed member", sharedQueue, fireStep(), addStep("s1", "c"), "queue.added", "queue.fired"},
		{"add of a kept member", sharedQueue, fireStep("s1"), addStep("s1", "c2"), "queue.added", "queue.fired"},
		{"add on a filtered queue", []step{createdAs("plan", &item.Selection{Kind: "story"})}, fireStep(), addStep("s9", "c"), "queue.added", "queue.fired"},
		{"undecodable local release", sharedQueue, releaseStep("y"), app(item.KindSeatReleased, json.RawMessage(`{"session":1}`)), "seat.released", "seat.released"},
		{"undecodable store add", sharedQueue, app(item.KindQueueAdded, json.RawMessage(`{"item":1}`)), addStep("s2", "c"), "queue.added", "queue.added"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, b, o := forkWith(t, tc.prefix, []step{tc.store}, []step{tc.local})
			before := snapshot(t, b, o)
			res, out := syncOut(t, b, o)
			before.check(t, b, o, res)
			at := len(tc.prefix)
			want := fmt.Sprintf("conflict: it at event %d: this runtime's %s does not commute with the store's %s (event %d)", at, tc.lk, tc.sk, at)
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		})
	}
}

type settings struct {
	title string
	in    item.Selection
	tr    item.Trigger
}

var (
	settingsS1 = settings{"q1", item.Selection{}, item.Trigger{Workflow: "triage"}}
	settingsS2 = settings{"q2", item.Selection{Kind: "story"}, item.Trigger{Workflow: "triage", MinSize: 2}}
	settingsS3 = settings{"q3", item.Selection{}, item.Trigger{Workflow: "triage"}}
)

func mirrorStep(st settings) step {
	return func(t *testing.T, s *ledger.Store) {
		t.Helper()
		title, in, tr := st.title, st.in, st.tr
		p := struct {
			item.Fields
			Cause string `json:"cause"`
		}{item.Fields{Title: &title, Inputs: &in, Trigger: &tr}, item.QueueFileCause + ".satelle/queues/service-api-release.toml"}
		if _, err := s.Append("it", item.KindUpdated, item.QueueFileActor, p); err != nil {
			t.Fatal(err)
		}
	}
}

var rewritePrefix = []step{createdAs("plan", nil), mirrorStep(settingsS1), mirrorStep(settingsS2)}

func rewriteFork(t *testing.T, store ...step) (a, b *ledger.Store, o Objects, tail []ledger.Event) {
	t.Helper()
	a, b, o = forkWith(t, rewritePrefix, store,
		[]step{addStep("s2", "c"), fireStep(), addStep("s3", "c"), mirrorStep(settingsS2)})
	return a, b, o, slices.Clone(chain(t, b, "it")[len(rewritePrefix):])
}

func keptQueueWork(t *testing.T, a, b *ledger.Store, tail []ledger.Event) {
	t.Helper()
	theirs, mine := chain(t, a, "it"), chain(t, b, "it")
	if !slices.Equal(hashesOf(mine[:len(theirs)]), hashesOf(theirs)) {
		t.Error("B's chain does not start with the store's")
	}
	sameContent(t, mine[len(theirs):], tail)
	if err := ledger.VerifyChain("it", mine); err != nil {
		t.Fatal(err)
	}
	if q := item.FoldQueue(mine); !slices.Equal(q.Explicit, []string{"s3"}) || len(q.Fires) != 1 {
		t.Errorf("queue %+v, want s3 alone after one fire", q)
	}
}

func TestPullRebasesOverStoreSettingsRewrites(t *testing.T) {
	a, b, o, tail := rewriteFork(t, mirrorStep(settingsS1), mirrorStep(settingsS2), mirrorStep(settingsS1))
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	if !strings.Contains(out, "rebased: it:") {
		t.Errorf("output lacks the rebase:\n%s", out)
	}
	keptQueueWork(t, a, b, tail)
	r := repl(b, o, &bytes.Buffer{})
	if sts, err := r.Status(ctx); err != nil || len(sts) != 1 || sts[0].State != Ahead {
		t.Fatalf("status %+v %v", sts, err)
	}
	if res, out := push(t, b, o); res.Failed() || res.Events != len(tail) {
		t.Fatalf("push %+v\n%s", res, out)
	}
	if sts, err := r.Status(ctx); err != nil || len(sts) != 1 || sts[0].State != InSync {
		t.Fatalf("status after push %+v %v", sts, err)
	}
	sameAsStore(t, "B", b, o)
}

func TestSyncRebasesOverStoreSettingsRewrites(t *testing.T) {
	a, b, o, tail := rewriteFork(t, mirrorStep(settingsS1), mirrorStep(settingsS2), mirrorStep(settingsS1))
	res, out := syncOut(t, b, o)
	if res.Failed() || !slices.Equal(res.Pull.Rebased, []string{"it"}) {
		t.Fatalf("sync %+v\n%s", res, out)
	}
	if got := forksDir(t, b); len(got) != 0 {
		t.Errorf("set aside %v", got)
	}
	keptQueueWork(t, a, b, tail)
	sameAsStore(t, "B", b, o)
}

func TestPullRefusesARewriteNotOnTheLocalChain(t *testing.T) {
	_, b, o, _ := rewriteFork(t, mirrorStep(settingsS1), mirrorStep(settingsS2), mirrorStep(settingsS3))
	before := snapshot(t, b, o)
	res, out := syncOut(t, b, o)
	before.check(t, b, o, res)
	if want := "conflict: it at event 3: this runtime's queue.added does not commute with the store's item.updated (event 3)"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	pres, pout := pull(t, b, o)
	if !pres.Failed() || len(pres.Rebased) != 0 || !strings.Contains(pout, "conflict: it at event 3") {
		t.Errorf("pull %+v\n%s", pres, pout)
	}
	before.check(t, b, o, res)
}

func TestRewriteForkWithOtherStoreKindsKeepsTheExistingRules(t *testing.T) {
	t.Run("a rewrite and a release", func(t *testing.T) {
		_, b, o := forkWith(t, rewritePrefix, []step{mirrorStep(settingsS1), releaseStep("x")}, []step{addStep("s2", "c")})
		before := snapshot(t, b, o)
		res, out := syncOut(t, b, o)
		before.check(t, b, o, res)
		if want := "this runtime's queue.added does not commute with the store's item.updated"; !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	})
	t.Run("a release alone", func(t *testing.T) {
		_, b, o := forkWith(t, rewritePrefix, []step{releaseStep("x")}, []step{addStep("s2", "c")})
		res, out := syncOut(t, b, o)
		if res.Failed() || !slices.Equal(res.Pull.Rebased, []string{"it"}) {
			t.Fatalf("sync %+v\n%s", res, out)
		}
	})
	t.Run("rewrites past a local transition", func(t *testing.T) {
		_, b, o := forkWith(t, rewritePrefix, []step{mirrorStep(settingsS1)}, []step{addStep("s2", "c"), moveStep("plan", "in_progress")})
		before := snapshot(t, b, o)
		res, out := syncOut(t, b, o)
		before.check(t, b, o, res)
		if !strings.Contains(out, "conflict: it at event") {
			t.Errorf("output lacks the conflict:\n%s", out)
		}
	})
}

func storyCreated(status string) step {
	kind, title := "story", "s"
	return app(item.KindCreated, item.Fields{Kind: &kind, Title: &title, Status: &status})
}

type recorded struct {
	Kind    string          `json:"kind"`
	Actor   string          `json:"actor"`
	Payload json.RawMessage `json:"payload"`
}

func fixtureSteps(t *testing.T) []step {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "forked-request-events.json"))
	if err != nil {
		t.Fatal(err)
	}
	var evs []recorded
	if err := json.Unmarshal(b, &evs); err != nil {
		t.Fatal(err)
	}
	steps := make([]step, 0, len(evs))
	for _, e := range evs {
		steps = append(steps, func(t *testing.T, s *ledger.Store) {
			t.Helper()
			if _, err := s.Append("it", e.Kind, e.Actor, e.Payload); err != nil {
				t.Fatal(err)
			}
		})
	}
	return steps
}

func requestsOf(events []ledger.Event) []item.Request {
	by := map[string][]ledger.Event{}
	for _, e := range events {
		by[e.Kind] = append(by[e.Kind], e)
	}
	rows := item.FoldRequests(by[item.KindRequestOpened], by[item.KindRequestWithdrawn], by[item.KindRequestNoted])
	return item.FoldAnswers(item.FoldAmendments(rows, by[item.KindRequestAmended]), by[item.KindRequestAnswered])
}

func gateStep(verdict string) step {
	return app("gate.run", map[string]string{"gate": "g", "verdict": verdict})
}

var storeWork = []step{moveStep("plan", "in_progress"), gateStep("accept"), moveStep("in_progress", "blocked"), moveStep("blocked", "in_progress")}

func checkRequestRebase(t *testing.T, a, b *ledger.Store, tail []ledger.Event) {
	t.Helper()
	theirs, mine := chain(t, a, "it"), chain(t, b, "it")
	if !slices.Equal(hashesOf(mine[:len(theirs)]), hashesOf(theirs)) {
		t.Error("B's chain does not start with the store's")
	}
	sameContent(t, mine[len(theirs):], tail)
	if err := ledger.VerifyChain("it", mine); err != nil {
		t.Fatal(err)
	}
	it, err := item.Fold(mine)
	if err != nil || it.Status != "in_progress" {
		t.Errorf("item folds to %q (%v), want the store's in_progress", it.Status, err)
	}
	answers := map[string]string{}
	for _, r := range requestsOf(mine) {
		answers[r.ID] = r.Status + " " + r.AnswerOption
	}
	if want := map[string]string{"req_c431173b": "answered a", "req_ff209b78": "answered a"}; !maps.Equal(answers, want) {
		t.Errorf("requests %v, want %v", answers, want)
	}
}

func TestPullRebasesLocalRequestEventsPastTransitionsAndGates(t *testing.T) {
	prefix := []step{storyCreated("plan"), bindStep("x")}
	a, b, o := forkWith(t, prefix, storeWork, fixtureSteps(t))
	tail := slices.Clone(chain(t, b, "it")[len(prefix):])
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	if !strings.Contains(out, "rebased: it:") {
		t.Errorf("output lacks the rebase:\n%s", out)
	}
	checkRequestRebase(t, a, b, tail)
	if res, out := push(t, b, o); res.Failed() || res.Events != len(tail) {
		t.Fatalf("push %+v\n%s", res, out)
	}
	sameAsStore(t, "B", b, o)
}

func TestSyncRebasesLocalRequestEventsPastTransitionsAndGates(t *testing.T) {
	prefix := []step{storyCreated("plan"), bindStep("x")}
	a, b, o := forkWith(t, prefix, storeWork, fixtureSteps(t))
	tail := slices.Clone(chain(t, b, "it")[len(prefix):])
	res, out := syncOut(t, b, o)
	if res.Failed() || !slices.Equal(res.Pull.Rebased, []string{"it"}) {
		t.Fatalf("sync %+v\n%s", res, out)
	}
	if got := forksDir(t, b); len(got) != 0 {
		t.Errorf("set aside %v", got)
	}
	checkRequestRebase(t, a, b, tail)
	sameAsStore(t, "B", b, o)
}

func requestStep(kind, id string) step {
	switch kind {
	case item.KindRequestOpened:
		return app(kind, item.RequestOpened{Request: id, Class: "decision", Body: "b", Addressee: item.RoleAddressee("operator")})
	case item.KindRequestAmended:
		return app(kind, item.RequestAmended{Request: id, Body: "b2", Version: 1})
	case item.KindRequestNoted:
		return app(kind, item.RequestNoted{Request: id, Body: "n"})
	case item.KindRequestWithdrawn:
		return app(kind, item.RequestWithdrawn{Request: id})
	}
	return app(kind, item.RequestAnswered{Request: id, Option: "a", Proof: item.AnswerProofUnverified})
}

func TestPullKeepsAConflictForARequestBesideAnotherLocalEvent(t *testing.T) {
	prefix := []step{storyCreated("plan"), bindStep("x")}
	workflow := "triage"
	at := len(prefix)
	for _, tc := range []struct {
		name   string
		store  step
		local  []step
		lseq   int
		lk, sk string
	}{
		{"update after a request", moveStep("plan", "in_progress"), []step{requestStep(item.KindRequestOpened, "r1"), app(item.KindUpdated, item.Fields{Workflow: &workflow})}, at + 1, "item.updated", "transition plan → in_progress"},
		{"transition after an answer", moveStep("plan", "in_progress"), []step{requestStep(item.KindRequestOpened, "r1"), requestStep(item.KindRequestAnswered, "r1"), moveStep("plan", "blocked")}, at + 2, "transition plan → blocked", "transition plan → in_progress"},
		{"gate.run before a note", moveStep("plan", "in_progress"), []step{gateStep("accept"), requestStep(item.KindRequestNoted, "r1")}, at, "gate.run", "transition plan → in_progress"},
		{"attachment after a request", gateStep("accept"), []step{requestStep(item.KindRequestOpened, "r1"), attachStep(false)}, at + 1, "attachment.added", "gate.run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, b, o := forkWith(t, prefix, []step{tc.store}, tc.local)
			before := snapshot(t, b, o)
			res, out := syncOut(t, b, o)
			before.check(t, b, o, res)
			want := fmt.Sprintf("conflict: it at event %d: this runtime's %s does not commute with the store's %s (event %d)", tc.lseq, tc.lk, tc.sk, at)
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		})
	}
}

func TestPullReportsASameRequestFork(t *testing.T) {
	prefix := []step{storyCreated("plan"), bindStep("x"), requestStep(item.KindRequestOpened, "r1")}
	at := len(prefix)
	answerB := app(item.KindRequestAnswered, item.RequestAnswered{Request: "r1", Option: "b", Proof: item.AnswerProofUnverified})
	for _, tc := range []struct {
		name   string
		store  []step
		local  step
		sseq   int
		lk, sk string
	}{
		{"two answers", []step{answerB}, requestStep(item.KindRequestAnswered, "r1"), at, item.KindRequestAnswered, item.KindRequestAnswered},
		{"an answer past a withdrawal", []step{requestStep(item.KindRequestWithdrawn, "r1")}, requestStep(item.KindRequestAnswered, "r1"), at, item.KindRequestAnswered, item.KindRequestWithdrawn},
		{"an amendment past a transition and an answer", []step{moveStep("plan", "in_progress"), answerB}, requestStep(item.KindRequestAmended, "r1"), at + 1, item.KindRequestAmended, item.KindRequestAnswered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, b, o := forkWith(t, prefix, tc.store, []step{tc.local})
			before := snapshot(t, b, o)
			res, out := syncOut(t, b, o)
			before.check(t, b, o, res)
			want := fmt.Sprintf("conflict: it at event %d: this runtime's %s does not commute with the store's %s (event %d)", at, tc.lk, tc.sk, tc.sseq)
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
			if len(res.Pull.Diverged) != 1 {
				t.Fatalf("diverged %+v", res.Pull.Diverged)
			}
			c := res.Pull.Diverged[0].Conflict
			if c == nil || c.LocalKind != tc.lk || c.StoreKind != tc.sk || c.LocalSeq != at || c.StoreSeq != tc.sseq {
				t.Fatalf("conflict %+v", c)
			}
		})
	}
	t.Run("another request's answer re-bases", func(t *testing.T) {
		_, b, o := forkWith(t, prefix, []step{requestStep(item.KindRequestOpened, "r2"), requestStep(item.KindRequestAnswered, "r2")}, []step{requestStep(item.KindRequestAnswered, "r1")})
		res, out := pull(t, b, o)
		if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
			t.Fatalf("pull %+v\n%s", res, out)
		}
	})
}

var (
	attachPrefix = []step{storyCreated("plan"), bindStep("x"), attachNamed("plan-doc", false)}
	workerRun    = []step{moveStep("plan", "in_progress"), gateStep("accept"), attachNamed("review", false), moveStep("in_progress", "blocked"), moveStep("blocked", "in_progress"), releaseStep("x")}
	resolutions  = []step{attachNamed("block-resolution", false), attachNamed("block-resolution", false)}
)

func attachmentFork(t *testing.T) (a, b *ledger.Store, o Objects, tail []ledger.Event) {
	t.Helper()
	a, b, o = forkWith(t, attachPrefix, resolutions, workerRun)
	return a, b, o, slices.Clone(chain(t, b, "it")[len(attachPrefix):])
}

func keptWorkerRun(t *testing.T, a, b *ledger.Store, tail []ledger.Event, out string) {
	t.Helper()
	if !strings.Contains(out, "rebased: it:") {
		t.Errorf("output lacks the rebase:\n%s", out)
	}
	if got := forksDir(t, b); len(got) != 0 {
		t.Errorf("set aside %v", got)
	}
	theirs, mine := chain(t, a, "it"), chain(t, b, "it")
	if !slices.Equal(hashesOf(mine[:len(theirs)]), hashesOf(theirs)) {
		t.Error("B's chain does not start with the store's")
	}
	sameContent(t, mine[len(theirs):], tail)
	if err := ledger.VerifyChain("it", mine); err != nil {
		t.Fatal(err)
	}
	if it, err := item.Fold(mine); err != nil || it.Status != "in_progress" {
		t.Errorf("item folds to %q (%v), want in_progress", it.Status, err)
	}
	latest, _ := item.LatestAttachments(item.FoldAttachments(mine))
	var names []string
	for _, a := range latest {
		names = append(names, a.Name)
	}
	slices.Sort(names)
	if want := []string{"block-resolution", "plan-doc", "review"}; !slices.Equal(names, want) {
		t.Errorf("attachments %v, want %v", names, want)
	}
}

func TestPullRebasesAWorkerRunPastNewStoreAttachments(t *testing.T) {
	a, b, o, tail := attachmentFork(t)
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	keptWorkerRun(t, a, b, tail, out)
	if res, out := push(t, b, o); res.Failed() || res.Events != len(tail) {
		t.Fatalf("push %+v\n%s", res, out)
	}
	sameAsStore(t, "B", b, o)
}

func TestSyncRebasesAWorkerRunPastNewStoreAttachments(t *testing.T) {
	a, b, o, tail := attachmentFork(t)
	res, out := syncOut(t, b, o)
	if res.Failed() || !slices.Equal(res.Pull.Rebased, []string{"it"}) {
		t.Fatalf("sync %+v\n%s", res, out)
	}
	keptWorkerRun(t, a, b, tail, out)
	sameAsStore(t, "B", b, o)
}

func TestPullKeepsAConflictPastStoreAttachments(t *testing.T) {
	at := len(attachPrefix)
	toWork := moveStep("plan", "in_progress")
	resolution := attachNamed("block-resolution", false)
	for _, tc := range []struct {
		name       string
		store      []step
		local      []step
		lseq, sseq int
		lk, sk     string
	}{
		{"store transition", []step{resolution, moveStep("plan", "blocked")}, []step{toWork}, at, at + 1, "transition plan → in_progress", "transition plan → blocked"},
		{"store bind", []step{resolution, bindStep("y")}, []step{toWork}, at, at + 1, "transition plan → in_progress", item.KindSeatBound},
		{"store gate run", []step{resolution, gateStep("reject")}, []step{toWork}, at, at + 1, "transition plan → in_progress", "gate.run"},
		{"name on the prefix", []step{attachNamed("plan-doc", false)}, []step{toWork, gateStep("accept")}, at, at, "transition plan → in_progress", item.KindAttachmentAdd},
		{"name on the local tail", []step{attachNamed("review", false)}, []step{toWork, attachNamed("review", false)}, at + 1, at, item.KindAttachmentAdd, item.KindAttachmentAdd},
		{"operator name on the local tail", []step{attachNamed("review", true)}, []step{toWork, attachNamed("review", false)}, at + 1, at, item.KindAttachmentAdd, item.KindAttachmentAdd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, b, o := forkWith(t, attachPrefix, tc.store, tc.local)
			before := snapshot(t, b, o)
			res, out := pull(t, b, o)
			before.check(t, b, o, SyncResult{Pull: res})
			want := fmt.Sprintf("conflict: it at event %d: this runtime's %s does not commute with the store's %s (event %d)", tc.lseq, tc.lk, tc.sk, tc.sseq)
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
			if len(res.Diverged) != 1 {
				t.Fatalf("diverged %+v", res.Diverged)
			}
			c := res.Diverged[0].Conflict
			kind := func(shown string) string {
				if strings.HasPrefix(shown, "transition ") {
					return item.KindTransitioned
				}
				return shown
			}
			if c == nil || c.LocalKind != kind(tc.lk) || c.StoreKind != kind(tc.sk) || c.LocalSeq != tc.lseq || c.StoreSeq != tc.sseq {
				t.Fatalf("conflict %+v", c)
			}
		})
	}
}
