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
		[]step{fireStep(), bindStep("z")},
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
		{"gate run past an attachment of a name on the prefix", slices.Concat(sharedQueue, []step{attachStep(false)}), attachStep(false), gate("accept"), "gate.run", "attachment.added"},
		{"matching transition past a collect", sharedQueue, app("branch.collected", map[string]string{}), moveStep("plan", "in_progress"), "transition plan → in_progress", "branch.collected"},
		{"matching transition past a gate", sharedQueue, gate("accept"), moveStep("plan", "in_progress"), "transition plan → in_progress", "gate.run"},
		{"release past a bind of the session", sharedQueue, bindStep("x"), releaseStep("x"), "seat.released", "seat.bound"},
		{"release past a release of the session", sharedQueue, releaseStep("x"), releaseStep("x"), "seat.released", "seat.released"},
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

func createdKind(kind, status string) step {
	title := "s"
	return app(item.KindCreated, item.Fields{Kind: &kind, Title: &title, Status: &status})
}

func storyCreated(status string) step { return createdKind("story", status) }

func taskCreated(status string) step { return createdKind("task", status) }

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
	return recordedSteps(evs)
}

func recordedSteps(evs []recorded) []step {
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

func gateStartStep() step {
	return app("gate.start", map[string]any{"gate": "g", "attempt": "att_1", "seq": 1})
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
	case item.KindRequestActioned:
		return app(kind, item.RequestActioned{Request: id, Answer: "ans", Session: "s"})
	case item.KindRequestAssessed:
		return app(kind, item.RequestAssessed{Request: id, Risk: item.RiskLow, Reason: "r", By: item.AssessedByPerson})
	}
	return answerStep(id, "a", item.AnswerProofUnverified)
}

func answerStep(id, option, proof string) step {
	return app(item.KindRequestAnswered, item.RequestAnswered{Request: id, Option: option, Proof: proof})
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
	t.Run("same option terminal re-bases", func(t *testing.T) {
		_, b, o := forkWith(t, prefix, []step{answerStep("r1", "a", item.AnswerProofUnverified)}, []step{gateStep("accept"), answerStep("r1", "a", item.AnswerProofTerminal)})
		res, out := pull(t, b, o)
		if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
			t.Fatalf("pull %+v\n%s", res, out)
		}
		if r := requestByID(t, chain(t, b, "it"), "r1"); r.Status != item.RequestStatusAnswered || r.AnswerOption != "a" || r.AnsweredProof != item.AnswerProofTerminal {
			t.Errorf("r1 folds %+v", r)
		}
	})
	t.Run("a different option past a gate run", func(t *testing.T) {
		_, b, o := forkWith(t, prefix, []step{answerB}, []step{gateStep("accept"), answerStep("r1", "a", item.AnswerProofTerminal)})
		before := snapshot(t, b, o)
		res, out := syncOut(t, b, o)
		before.check(t, b, o, res)
		want := fmt.Sprintf("conflict: it at event %d: this runtime's request.answered does not commute with the store's request.answered (event %d)", at+1, at)
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	})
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

func rebasedOntoStore(t *testing.T, a, b *ledger.Store, tail []ledger.Event, out string) []ledger.Event {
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
	return mine
}

func attachmentNames(events []ledger.Event) []string {
	latest, _ := item.LatestAttachments(item.FoldAttachments(events))
	var names []string
	for _, a := range latest {
		names = append(names, a.Name)
	}
	slices.Sort(names)
	return names
}

func keptWorkerRun(t *testing.T, a, b *ledger.Store, tail []ledger.Event, out string) {
	t.Helper()
	mine := rebasedOntoStore(t, a, b, tail, out)
	if it, err := item.Fold(mine); err != nil || it.Status != "in_progress" {
		t.Errorf("item folds to %q (%v), want in_progress", it.Status, err)
	}
	if names, want := attachmentNames(mine), []string{"block-resolution", "plan-doc", "review"}; !slices.Equal(names, want) {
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
		{"name on the prefix", []step{attachNamed("plan-doc", false)}, []step{toWork, gateStep("accept")}, at + 1, at, "gate.run", item.KindAttachmentAdd},
		{"name on the prefix past a gate run first", []step{attachNamed("plan-doc", false)}, []step{gateStep("accept"), toWork}, at, at, "gate.run", item.KindAttachmentAdd},
		{"name on the prefix past an in-flight gate", []step{attachNamed("plan-doc", false)}, []step{toWork, gateStartStep()}, at + 1, at, "gate.start", item.KindAttachmentAdd},
		{"name on the prefix and the local tail", []step{attachNamed("plan-doc", false)}, []step{toWork, attachNamed("plan-doc", false)}, at + 1, at, item.KindAttachmentAdd, item.KindAttachmentAdd},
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

func TestSyncRebasesAHandoverPastAStoreUpdateAndMove(t *testing.T) {
	wf := "delivery"
	a, b, o := forkWith(t, attachPrefix,
		[]step{app(item.KindUpdated, item.Fields{Workflow: &wf}), moveStep("plan", "in_progress")},
		[]step{attachNamed("driver-note-handover", false), releaseStep("x")})
	tail := slices.Clone(chain(t, b, "it")[len(attachPrefix):])
	res, out := syncOut(t, b, o)
	if res.Failed() || !slices.Equal(res.Pull.Rebased, []string{"it"}) {
		t.Fatalf("sync %+v\n%s", res, out)
	}
	mine := rebasedOntoStore(t, a, b, tail, out)
	sameAsStore(t, "B", b, o)
	if it, err := item.Fold(mine); err != nil || it.Status != "in_progress" {
		t.Errorf("item folds to %q (%v), want in_progress", it.Status, err)
	}
	if seats := item.FoldSeats(mine); len(seats) != 0 {
		t.Errorf("seats %+v", seats)
	}
	if names, want := attachmentNames(mine), []string{"driver-note-handover", "plan-doc"}; !slices.Equal(names, want) {
		t.Errorf("attachments %v, want %v", names, want)
	}
}

func TestSyncReportsAHandoverReleaseBesideTheSessionsSeatEvent(t *testing.T) {
	at := len(attachPrefix)
	for _, tc := range []struct {
		name string
		seat step
		kind string
	}{
		{"already released", releaseStep("x"), item.KindSeatReleased},
		{"moved", bindStep("x"), item.KindSeatBound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, b, o := forkWith(t, attachPrefix,
				[]step{moveStep("plan", "in_progress"), tc.seat},
				[]step{releaseStep("x"), attachNamed("driver-note-handover", false)})
			before := snapshot(t, b, o)
			res, out := syncOut(t, b, o)
			before.check(t, b, o, res)
			if len(res.Pull.Diverged) != 1 {
				t.Fatalf("diverged %+v", res.Pull.Diverged)
			}
			c := res.Pull.Diverged[0].Conflict
			if c == nil || c.LocalKind != item.KindSeatReleased || c.LocalSeq != at || c.StoreKind != tc.kind || c.StoreSeq != at+1 {
				t.Fatalf("conflict %+v", c)
			}
			want := fmt.Sprintf("conflict: it at event %d: this runtime's seat.released does not commute with the store's %s (event %d)", at, tc.kind, at+1)
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		})
	}
}

func TestPullRebasesPastAStoreReattachWithoutALocalGate(t *testing.T) {
	a, b, o := forkWith(t, attachPrefix, []step{attachNamed("plan-doc", false)}, []step{moveStep("plan", "in_progress"), attachNamed("review", false)})
	tail := slices.Clone(chain(t, b, "it")[len(attachPrefix):])
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	mine := rebasedOntoStore(t, a, b, tail, out)
	if it, err := item.Fold(mine); err != nil || it.Status != "in_progress" {
		t.Errorf("item folds to %q (%v), want in_progress", it.Status, err)
	}
}

func TestPullRebasesTwoMachinesSweepReattaches(t *testing.T) {
	const work, home = "sweep-omarchy-bobmcallan-work", "sweep-omarchy-bobmcallan-home"
	prefix := []step{taskCreated("in_progress"), bindStep("x"), attachNamed(work, false), attachNamed(home, false)}
	a, b, o := forkWith(t, prefix, []step{attachNamed(work, false)}, []step{attachNamed(home, false)})
	if la, lb := len(chain(t, a, "it")), len(chain(t, b, "it")); la != len(prefix)+1 || lb != la {
		t.Fatalf("store holds %d events and B %d, want both at %d", la, lb, len(prefix)+1)
	}
	tail := slices.Clone(chain(t, b, "it")[len(prefix):])
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	mine := rebasedOntoStore(t, a, b, tail, out)
	if names, want := attachmentNames(mine), []string{home, work}; !slices.Equal(names, want) {
		t.Errorf("attachments %v, want %v", names, want)
	}
	if res, out := push(t, b, o); res.Failed() || res.Events != 1 {
		t.Fatalf("push %+v\n%s", res, out)
	}
	sameAsStore(t, "B", b, o)
}

func forkLocalFirst(t *testing.T, prefix, store, local []step) (a, b *ledger.Store, o Objects) {
	t.Helper()
	o = newMem()
	a, b = newStore(t), newStore(t)
	run(t, a, prefix)
	push(t, a, o)
	copyChain(t, a, b, "it")
	run(t, b, local)
	run(t, a, store)
	push(t, a, o)
	return a, b, o
}

func requestByID(t *testing.T, events []ledger.Event, id string) item.Request {
	t.Helper()
	for _, r := range requestsOf(events) {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no request %s", id)
	return item.Request{}
}

func lastOfKind(t *testing.T, events []ledger.Event, kind string) ledger.Event {
	t.Helper()
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind == kind {
			return events[i]
		}
	}
	t.Fatalf("no %s", kind)
	return ledger.Event{}
}

func movesFollowTheFold(t *testing.T, events []ledger.Event) {
	t.Helper()
	for i, e := range events {
		if e.Kind != item.KindTransitioned {
			continue
		}
		var m item.Move
		if err := e.Decode(&m); err != nil {
			t.Fatal(err)
		}
		it, err := item.Fold(events[:i])
		if err != nil {
			t.Fatal(err)
		}
		if m.From != it.Status {
			t.Errorf("event %d moves from %q, the fold before it is %q", i, m.From, it.Status)
		}
	}
}

func checkAnswerRebase(t *testing.T, a, b *ledger.Store, tail []ledger.Event, out string) {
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
	movesFollowTheFold(t, mine)
}

var (
	answerPrefix = []step{storyCreated("plan"), bindStep("x"), requestStep(item.KindRequestOpened, "r1"), requestStep(item.KindRequestOpened, "r2")}
	answerStore  = []step{answerStep("r2", "a", item.AnswerProofUnverified), requestStep(item.KindRequestNoted, "r2")}
	answerLocal  = []step{app("gate.start", map[string]any{"transition": "plan → in_progress", "gate": "g", "attempt": "att_1", "seq": 1}), moveStep("plan", "in_progress"), gateStep("accept"),
		requestStep(item.KindRequestOpened, "r3"), requestStep(item.KindRequestNoted, "r1"), answerStep("r1", "a", item.AnswerProofUnverified), moveStep("in_progress", "blocked")}
)

func checkLocalRunPastAnswers(t *testing.T, a, b *ledger.Store, tail []ledger.Event, out string) {
	t.Helper()
	checkAnswerRebase(t, a, b, tail, out)
	mine := chain(t, b, "it")
	if it, err := item.Fold(mine); err != nil || it.Status != "blocked" {
		t.Errorf("item folds to %q (%v), want blocked", it.Status, err)
	}
	got := map[string]string{}
	for _, r := range requestsOf(mine) {
		got[r.ID] = fmt.Sprintf("%s %s %d", r.Status, r.AnswerOption, r.Notes)
	}
	if want := map[string]string{"r1": "answered a 1", "r2": "answered a 1", "r3": "open  0"}; !maps.Equal(got, want) {
		t.Errorf("requests %v, want %v", got, want)
	}
}

func TestPullRebasesALocalRunPastStoreAnswersAndNotes(t *testing.T) {
	a, b, o := forkWith(t, answerPrefix, answerStore, answerLocal)
	tail := slices.Clone(chain(t, b, "it")[len(answerPrefix):])
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	checkLocalRunPastAnswers(t, a, b, tail, out)
	if res, out := push(t, b, o); res.Failed() || res.Events != len(tail) {
		t.Fatalf("push %+v\n%s", res, out)
	}
	sameAsStore(t, "B", b, o)
}

func TestSyncRebasesALocalRunPastStoreAnswersAndNotes(t *testing.T) {
	a, b, o := forkWith(t, answerPrefix, answerStore, answerLocal)
	tail := slices.Clone(chain(t, b, "it")[len(answerPrefix):])
	res, out := syncOut(t, b, o)
	if res.Failed() || !slices.Equal(res.Pull.Rebased, []string{"it"}) {
		t.Fatalf("sync %+v\n%s", res, out)
	}
	checkLocalRunPastAnswers(t, a, b, tail, out)
	sameAsStore(t, "B", b, o)
}

var r1Prefix = []step{storyCreated("plan"), bindStep("x"), requestStep(item.KindRequestOpened, "r1")}

func TestPullRebasesALaterWithdrawalPastTheStoreAnswer(t *testing.T) {
	a, b, o := forkWith(t, r1Prefix, []step{answerStep("r1", "a", item.AnswerProofUnverified)},
		[]step{gateStep("accept"), moveStep("plan", "in_progress"), gateStep("accept"), requestStep(item.KindRequestNoted, "r1"), requestStep(item.KindRequestWithdrawn, "r1"), moveStep("in_progress", "blocked")})
	storeAnswer := lastOfKind(t, chain(t, a, "it"), item.KindRequestAnswered)
	if w := lastOfKind(t, chain(t, b, "it"), item.KindRequestWithdrawn); !w.At.After(storeAnswer.At) {
		t.Fatalf("the local withdrawal at %v is not after the store answer at %v", w.At, storeAnswer.At)
	}
	tail := slices.Clone(chain(t, b, "it")[len(r1Prefix):])
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	checkAnswerRebase(t, a, b, tail, out)
	r := requestByID(t, chain(t, b, "it"), "r1")
	if r.Status != item.RequestStatusAnswered || r.AnswerOption != "a" || r.AnsweredEvent != storeAnswer.ID || r.Notes != 1 {
		t.Errorf("r1 folds %+v, want the store's answer with one note", r)
	}
}

func TestPullRefusesASameOptionAnswerThatIsNotThePersonsOwn(t *testing.T) {
	at := len(r1Prefix)
	for _, proof := range []string{item.AnswerProofRelayed, item.AnswerProofIndependent, item.AnswerProofUnverified, ""} {
		t.Run("proof "+proof, func(t *testing.T) {
			a, b, o := forkWith(t, r1Prefix, []step{answerStep("r1", "a", item.AnswerProofTerminal)}, []step{gateStep("accept"), answerStep("r1", "a", proof)})
			before := snapshot(t, b, o)
			res, out := syncOut(t, b, o)
			before.check(t, b, o, res)
			want := fmt.Sprintf("conflict: it at event %d: this runtime's request.answered does not commute with the store's request.answered (event %d)", at+1, at)
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
			theirs := chain(t, a, "it")
			r := requestByID(t, theirs, "r1")
			if r.Status != item.RequestStatusAnswered || r.AnsweredProof != item.AnswerProofTerminal || r.AnsweredEvent != lastOfKind(t, theirs, item.KindRequestAnswered).ID {
				t.Errorf("the store's r1 folds %+v", r)
			}
		})
	}
}

func TestPullRefusesAWithdrawalBeforeTheStoreAnswer(t *testing.T) {
	a, b, o := forkLocalFirst(t, r1Prefix, []step{answerStep("r1", "a", item.AnswerProofUnverified)}, []step{requestStep(item.KindRequestWithdrawn, "r1")})
	if w, s := lastOfKind(t, chain(t, b, "it"), item.KindRequestWithdrawn), lastOfKind(t, chain(t, a, "it"), item.KindRequestAnswered); !w.At.Before(s.At) {
		t.Fatalf("the local withdrawal at %v is not before the store answer at %v", w.At, s.At)
	}
	before := snapshot(t, b, o)
	res, out := syncOut(t, b, o)
	before.check(t, b, o, res)
	at := len(r1Prefix)
	if want := fmt.Sprintf("conflict: it at event %d: this runtime's request.withdrawn does not commute with the store's request.answered (event %d)", at, at); !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}

func TestPullRebasesPastAStoreNoteOfTheSameRequest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		local step
		want  string
	}{
		{"note", requestStep(item.KindRequestNoted, "r1"), "open  2"},
		{"withdrawal", requestStep(item.KindRequestWithdrawn, "r1"), "withdrawn  1"},
		{"answer", requestStep(item.KindRequestAnswered, "r1"), "answered a 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, o := forkWith(t, r1Prefix, []step{requestStep(item.KindRequestNoted, "r1")}, []step{tc.local, gateStep("accept")})
			tail := slices.Clone(chain(t, b, "it")[len(r1Prefix):])
			res, out := pull(t, b, o)
			if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
				t.Fatalf("pull %+v\n%s", res, out)
			}
			checkAnswerRebase(t, a, b, tail, out)
			r := requestByID(t, chain(t, b, "it"), "r1")
			if got := fmt.Sprintf("%s %s %d", r.Status, r.AnswerOption, r.Notes); got != tc.want {
				t.Errorf("r1 folds %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPullReportsALifecycleEventBesideAStoreAnswerOrNote(t *testing.T) {
	at := len(r1Prefix)
	for _, sk := range []string{item.KindRequestAnswered, item.KindRequestNoted} {
		for _, lk := range []string{item.KindRequestOpened, item.KindRequestAmended, item.KindRequestActioned, item.KindRequestAssessed} {
			t.Run(lk+" beside "+sk, func(t *testing.T) {
				_, b, o := forkWith(t, r1Prefix, []step{requestStep(sk, "r1")}, []step{requestStep(lk, "r1")})
				before := snapshot(t, b, o)
				res, out := syncOut(t, b, o)
				before.check(t, b, o, res)
				if want := fmt.Sprintf("conflict: it at event %d: this runtime's %s does not commute with the store's %s (event %d)", at, lk, sk, at); !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			})
		}
	}
}

func TestPullKeepsAConflictPastAStoreAnswerAndAnotherEvent(t *testing.T) {
	prefix := []step{storyCreated("plan"), bindStep("x"), requestStep(item.KindRequestOpened, "r1"), requestStep(item.KindRequestOpened, "r2")}
	at := len(prefix)
	for _, sc := range []struct {
		name string
		step step
	}{
		{"transition", moveStep("plan", "in_progress")},
		{"bind", bindStep("y")},
		{"gate run", gateStep("accept")},
		{"another request opened", requestStep(item.KindRequestOpened, "r3")},
		{"another request withdrawn", requestStep(item.KindRequestWithdrawn, "r2")},
	} {
		for _, lc := range []struct {
			name, kind string
			step       step
		}{
			{"transition", "transition plan → blocked", moveStep("plan", "blocked")},
			{"gate run", "gate.run", gateStep("accept")},
		} {
			t.Run(lc.name+" past an answer and a "+sc.name, func(t *testing.T) {
				_, b, o := forkWith(t, prefix, []step{answerStep("r1", "a", item.AnswerProofUnverified), sc.step}, []step{lc.step})
				before := snapshot(t, b, o)
				res, out := syncOut(t, b, o)
				before.check(t, b, o, res)
				if want := fmt.Sprintf("conflict: it at event %d: this runtime's %s does not commute", at, lc.kind); !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			})
		}
	}
}

type answerFork struct {
	Name    string     `json:"name"`
	Request string     `json:"request"`
	Prefix  []recorded `json:"prefix"`
	Store   []recorded `json:"store"`
	Local   []recorded `json:"local"`
}

func factoryForks(t *testing.T) []answerFork {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "forked-request-answer.json"))
	if err != nil {
		t.Fatal(err)
	}
	var forks []answerFork
	if err := json.Unmarshal(raw, &forks); err != nil {
		t.Fatal(err)
	}
	return forks
}

func TestPullRebasesTheFactoryAnswerForks(t *testing.T) {
	forks := factoryForks(t)
	if len(forks) != 3 {
		t.Fatalf("%d forks in the fixture", len(forks))
	}
	for _, f := range forks {
		t.Run(f.Name, func(t *testing.T) {
			prefix := slices.Concat([]step{storyCreated("plan"), bindStep("x")}, recordedSteps(f.Prefix))
			local := slices.Concat([]step{attachNamed("decision", false)}, recordedSteps(f.Local))
			a, b, o := forkWith(t, prefix, recordedSteps(f.Store), local)
			tail := slices.Clone(chain(t, b, "it")[len(prefix):])
			var opened []string
			for _, e := range tail {
				if e.Kind == item.KindRequestAnswered {
					t.Fatalf("the local side answers %s", e.Payload)
				}
				if e.Kind == item.KindRequestOpened {
					var p item.RequestOpened
					if err := e.Decode(&p); err != nil {
						t.Fatal(err)
					}
					opened = append(opened, p.Request)
				}
			}
			res, out := pull(t, b, o)
			if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
				t.Fatalf("pull %+v\n%s", res, out)
			}
			checkAnswerRebase(t, a, b, tail, out)
			mine := chain(t, b, "it")
			storeAnswer := lastOfKind(t, chain(t, a, "it"), item.KindRequestAnswered)
			if r := requestByID(t, mine, f.Request); r.Status != item.RequestStatusAnswered || r.AnswerOption != item.Acknowledge || r.AnsweredEvent != storeAnswer.ID {
				t.Errorf("%s folds %+v, want the store's ack", f.Request, r)
			}
			for _, id := range opened {
				if r := requestByID(t, mine, id); r.Status != item.RequestStatusOpen {
					t.Errorf("%s folds %s, want open", id, r.Status)
				}
			}
			if res, out := push(t, b, o); res.Failed() || res.Events != len(tail) {
				t.Fatalf("push %+v\n%s", res, out)
			}
			sameAsStore(t, "B", b, o)
		})
	}
}

func as(identity string, st step) step {
	return func(t *testing.T, s *ledger.Store) {
		t.Helper()
		was := s.Origin
		s.Origin = &ledger.Origin{Identity: identity}
		defer func() { s.Origin = was }()
		st(t, s)
	}
}

func actionLatestAnswer(id string) step {
	return func(t *testing.T, s *ledger.Store) {
		t.Helper()
		a := lastOfKind(t, chain(t, s, "it"), item.KindRequestAnswered)
		app(item.KindRequestActioned, item.RequestActioned{Request: id, Answer: a.ID, Session: "s"})(t, s)
	}
}

func registerWithActioned(events []ledger.Event) []item.Request {
	by := map[string][]ledger.Event{}
	var answers []ledger.Event
	for _, e := range events {
		by[e.Kind] = append(by[e.Kind], e)
		if e.Kind == item.KindRequestAnswered || e.Kind == item.KindRequestActioned {
			answers = append(answers, e)
		}
	}
	return item.FoldAnswers(item.FoldRequests(by[item.KindRequestOpened], by[item.KindRequestWithdrawn], by[item.KindRequestNoted]), answers)
}

var (
	repeatPrefix = []step{storyCreated("plan"), bindStep("x"), requestStep(item.KindRequestOpened, "r1"), answerStep("r1", "a", item.AnswerProofUnverified)}
	repeatLocal  = []step{actionLatestAnswer("r1"), attachNamed("plan", false), gateStep("accept"), moveStep("plan", "in_progress"),
		attachNamed("plan", false), gateStep("accept"), requestStep(item.KindRequestOpened, "r2"), moveStep("in_progress", "blocked")}
)

func repeatFork(t *testing.T) (a, b *ledger.Store, o Objects, tail []ledger.Event) {
	t.Helper()
	a, b, o = forkWith(t, repeatPrefix, []step{answerStep("r1", "a", item.AnswerProofUnverified)}, repeatLocal)
	return a, b, o, slices.Clone(chain(t, b, "it")[len(repeatPrefix):])
}

func checkRepeatRebase(t *testing.T, a, b *ledger.Store, tail []ledger.Event, out string) {
	t.Helper()
	checkAnswerRebase(t, a, b, tail, out)
	mine := chain(t, b, "it")
	first := lastOfKind(t, chain(t, a, "it")[:len(repeatPrefix)], item.KindRequestAnswered)
	got := map[string]item.Request{}
	for _, r := range registerWithActioned(mine) {
		got[r.ID] = r
	}
	if r := got["r1"]; r.Status != item.RequestStatusActioned || r.AnswerOption != "a" || r.AnsweredEvent != first.ID || r.ActionedAnswer != first.ID {
		t.Errorf("r1 folds %+v, want actioned on the first answer %s", r, first.ID)
	}
	if r := got["r2"]; r.Status != item.RequestStatusOpen {
		t.Errorf("r2 folds %+v, want open", r)
	}
	if it, err := item.Fold(mine); err != nil || it.Status != "blocked" {
		t.Errorf("item folds to %q (%v), want blocked", it.Status, err)
	}
}

func TestPullRebasesAnActionedRunPastARepeatedStoreAnswer(t *testing.T) {
	a, b, o, tail := repeatFork(t)
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	checkRepeatRebase(t, a, b, tail, out)
	if res, out := push(t, b, o); res.Failed() || res.Events != len(tail) {
		t.Fatalf("push %+v\n%s", res, out)
	}
	sameAsStore(t, "B", b, o)
}

func TestSyncRebasesAnActionedRunPastARepeatedStoreAnswer(t *testing.T) {
	a, b, o, tail := repeatFork(t)
	res, out := syncOut(t, b, o)
	if res.Failed() || !slices.Equal(res.Pull.Rebased, []string{"it"}) {
		t.Fatalf("sync %+v\n%s", res, out)
	}
	checkRepeatRebase(t, a, b, tail, out)
	sameAsStore(t, "B", b, o)
}

func TestPullRebasesARepeatedAnswerForkLeftByAnEarlierPull(t *testing.T) {
	a, b, o, tail := repeatFork(t)
	sts, err := repl(b, o, &bytes.Buffer{}).Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("diverged at %d", len(repeatPrefix)); len(sts) != 1 || sts[0].State != want {
		t.Fatalf("status %+v, want %s", sts, want)
	}
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) || len(res.Adopted) != 0 {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	checkRepeatRebase(t, a, b, tail, out)
	if res, out := push(t, b, o); res.Failed() || res.Events != len(tail) {
		t.Fatalf("push %+v\n%s", res, out)
	}
	sameAsStore(t, "B", b, o)
	if sts, err := repl(b, o, &bytes.Buffer{}).Status(ctx); err != nil || len(sts) != 1 || sts[0].State != InSync {
		t.Fatalf("status after the push %+v %v, want in sync", sts, err)
	}
}

func TestPullRefusesAnActionedPastADifferentStoreAnswer(t *testing.T) {
	at := len(repeatPrefix)
	for name, store := range map[string]step{
		"option":   answerStep("r1", "b", item.AnswerProofUnverified),
		"body":     app(item.KindRequestAnswered, item.RequestAnswered{Request: "r1", Option: "a", Body: "text", Proof: item.AnswerProofUnverified}),
		"comment":  app(item.KindRequestAnswered, item.RequestAnswered{Request: "r1", Option: "a", Comment: "again", Proof: item.AnswerProofUnverified}),
		"proof":    answerStep("r1", "a", item.AnswerProofTerminal),
		"act":      app(item.KindRequestAnswered, item.RequestAnswered{Request: "r1", Option: "a", Proof: item.AnswerProofUnverified, ActIdentity: "x", ActResult: "y"}),
		"answerer": as("bob@example.com", answerStep("r1", "a", item.AnswerProofUnverified)),
	} {
		t.Run(name, func(t *testing.T) {
			_, b, o := forkWith(t, repeatPrefix, []step{store}, []step{actionLatestAnswer("r1"), gateStep("accept")})
			before := snapshot(t, b, o)
			res, out := syncOut(t, b, o)
			before.check(t, b, o, res)
			if want := fmt.Sprintf("conflict: it at event %d: this runtime's %s does not commute with the store's %s (event %d)", at, item.KindRequestActioned, item.KindRequestAnswered, at); !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		})
	}
}

func statusOf(t *testing.T, s *ledger.Store, o Objects) string {
	t.Helper()
	sts, err := repl(s, o, &bytes.Buffer{}).Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sts) != 1 {
		t.Fatalf("status %+v", sts)
	}
	return sts[0].State
}

func descriptiveFork(t *testing.T) (a, b *ledger.Store, o Objects, tail []ledger.Event) {
	t.Helper()
	crit, title, body := []string{"store criteria"}, "store title", "local body"
	prefix := []step{storyCreated("plan")}
	a, b, o = forkWith(t, prefix,
		[]step{app(item.KindUpdated, item.Fields{Criteria: &crit}), app(item.KindUpdated, item.Fields{Title: &title})},
		[]step{app(item.KindUpdated, item.Fields{Body: &body}), bindStep("w"), moveStep("plan", "in_progress")})
	return a, b, o, slices.Clone(chain(t, b, "it")[len(prefix):])
}

func holdsBothSides(t *testing.T, events []ledger.Event) {
	t.Helper()
	it, err := item.Fold(events)
	if err != nil {
		t.Fatal(err)
	}
	if it.Title != "store title" || !slices.Equal(it.Criteria, []string{"store criteria"}) || it.Body != "local body" || it.Status != "in_progress" {
		t.Errorf("folds %+v, want the store's title and criteria, the local body and in_progress", it)
	}
	seats := item.FoldSeats(events)
	if !slices.ContainsFunc(seats, func(s item.Seat) bool { return s.Session == "w" }) {
		t.Errorf("seats %+v lack w", seats)
	}
}

func TestSyncRebasesPastDescriptiveStoreUpdates(t *testing.T) {
	a, b, o, tail := descriptiveFork(t)
	res, out := syncOut(t, b, o)
	if res.Failed() || !slices.Equal(res.Pull.Rebased, []string{"it"}) {
		t.Fatalf("sync %+v\n%s", res, out)
	}
	mine := rebasedOntoStore(t, a, b, tail, out)
	holdsBothSides(t, mine)
	sameAsStore(t, "B", b, o)
}

func TestPullRebasesPastADescriptiveStoreUpdate(t *testing.T) {
	a, b, o, tail := descriptiveFork(t)
	res, out := pull(t, b, o)
	if res.Failed() || !slices.Equal(res.Rebased, []string{"it"}) {
		t.Fatalf("pull %+v\n%s", res, out)
	}
	holdsBothSides(t, rebasedOntoStore(t, a, b, tail, out))
	if got := statusOf(t, b, o); got != Ahead {
		t.Errorf("status %q, want %q", got, Ahead)
	}
}

func TestSyncNamesTheFieldBothUpdatesSet(t *testing.T) {
	ours, theirs := []string{"a"}, []string{"b"}
	_, b, o := forkWith(t, []step{storyCreated("plan")},
		[]step{app(item.KindUpdated, item.Fields{Criteria: &ours})},
		[]step{moveStep("plan", "in_progress"), app(item.KindUpdated, item.Fields{Criteria: &theirs})})
	before := snapshot(t, b, o)
	res, out := syncOut(t, b, o)
	before.check(t, b, o, res)
	if want := "conflict: it at event 2: this runtime's item.updated does not commute with the store's item.updated (event 1): both set criteria; nothing re-based"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	if len(res.Pull.Diverged) != 1 || res.Pull.Diverged[0].Conflict == nil || !slices.Equal(res.Pull.Diverged[0].Conflict.Fields, []string{"criteria"}) {
		t.Fatalf("diverged %+v", res.Pull.Diverged)
	}
	if got, want := statusOf(t, b, o), "diverged at 1: both set criteria"; got != want {
		t.Errorf("status %q, want %q", got, want)
	}
}

func TestStatusKeepsOtherForksPlain(t *testing.T) {
	workflow, title := "triage", "t"
	gate := app("gate.run", map[string]string{"gate": "g", "verdict": "accept"})
	for name, tc := range map[string]struct{ store, local []step }{
		"update past a gate":           {[]step{gate}, []step{app(item.KindUpdated, item.Fields{Workflow: &workflow})}},
		"update past a transition":     {[]step{moveStep("plan", "in_progress")}, []step{app(item.KindUpdated, item.Fields{Title: &title})}},
		"workflow update past a title": {[]step{app(item.KindUpdated, item.Fields{Title: &title})}, []step{app(item.KindUpdated, item.Fields{Workflow: &workflow})}},
	} {
		t.Run(name, func(t *testing.T) {
			_, b, o := forkWith(t, sharedQueue, tc.store, tc.local)
			if got, want := statusOf(t, b, o), fmt.Sprintf("diverged at %d", len(sharedQueue)); got != want {
				t.Errorf("status %q, want %q", got, want)
			}
		})
	}
}
