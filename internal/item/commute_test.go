package item

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
)

var commuteAt = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

func ev(t *testing.T, kind string, payload any) ledger.Event {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return ledger.Event{ID: kind, Item: "q", Kind: kind, At: commuteAt, Actor: "me", Payload: b}
}

func raw(kind, payload string) ledger.Event {
	return ledger.Event{ID: kind, Item: "q", Kind: kind, At: commuteAt, Actor: "me", Payload: json.RawMessage(payload)}
}

func queueCreated(t *testing.T, inputs *Selection) ledger.Event {
	kind, title := QueueKind, "q"
	return ev(t, KindCreated, Fields{Kind: &kind, Title: &title, Trigger: &Trigger{Workflow: "triage"}, Inputs: inputs})
}

func released(t *testing.T, s string) ledger.Event {
	return ev(t, KindSeatReleased, SeatRelease{Session: s})
}

func bound(t *testing.T, s string) ledger.Event {
	return ev(t, KindSeatBound, Seat{Session: s, Location: "local:/x"})
}

func added(t *testing.T, id, cause string) ledger.Event {
	return ev(t, KindQueueAdded, QueueEntry{Item: id, Cause: cause})
}

func removed(t *testing.T, id string) ledger.Event {
	return ev(t, KindQueueRemoved, QueueEntry{Item: id})
}

func fired(t *testing.T, kept ...string) ledger.Event {
	return ev(t, KindQueueFired, QueueFire{Run: "exe_1", Workflow: "triage", Kept: kept})
}

func moved(t *testing.T, from, to string) ledger.Event {
	return ev(t, KindTransitioned, Move{From: from, To: to})
}

func cat(parts ...[]ledger.Event) []ledger.Event { return slices.Concat(parts...) }

func one(e ...ledger.Event) []ledger.Event { return e }

func sameQueue(a, b QueueState) bool {
	x, y := slices.Clone(a.Explicit), slices.Clone(b.Explicit)
	slices.Sort(x)
	slices.Sort(y)
	if !slices.Equal(x, y) || !maps.Equal(a.Causes, b.Causes) || !maps.Equal(a.added, b.added) {
		return false
	}
	return len(a.Fires) == len(b.Fires)
}

func TestCommutesAllowlist(t *testing.T) {
	op := ev(t, KindAttachmentAdd, Attachment{Name: "n", SHA256: "x", Operator: true})
	att := ev(t, KindAttachmentAdd, Attachment{Name: "n", SHA256: "x"})
	upd := ev(t, KindUpdated, Fields{Title: new(string)})
	gate := ev(t, "gate.run", map[string]string{"gate": "g", "verdict": "accept"})

	seatPrefix := cat(one(queueCreated(t, nil)), one(bound(t, "S"), bound(t, "T")))
	for name, s := range map[string]ledger.Event{
		"release T": released(t, "T"), "bind T": bound(t, "T"),
		"transition": moved(t, "a", "b"), "update": upd, "gate": gate,
		"operator attachment": op, "attachment": att, "fire": fired(t),
	} {
		l := released(t, "S")
		ok, err := Commutes(seatPrefix, len(seatPrefix), l, s)
		if err != nil || !ok {
			t.Errorf("seat.released{S} beside %s: %v %v", name, ok, err)
			continue
		}
		if a, b := FoldSeats(cat(seatPrefix, one(l, s))), FoldSeats(cat(seatPrefix, one(s, l))); !slices.Equal(a, b) {
			t.Errorf("seat.released{S} beside %s folds %v one way and %v the other", name, a, b)
		}
	}

	queuePrefix := one(queueCreated(t, nil), added(t, "x", "c0"))
	for name, s := range map[string]ledger.Event{
		"add other": added(t, "id2", "c"), "add same": added(t, "id", "c"), "remove other": removed(t, "x"),
		"bind": bound(t, "S"), "release": released(t, "S"),
	} {
		l := added(t, "id", "c")
		ok, err := Commutes(queuePrefix, len(queuePrefix), l, s)
		if err != nil || !ok {
			t.Errorf("queue.added{id} beside %s: %v %v", name, ok, err)
			continue
		}
		if a, b := FoldQueue(cat(queuePrefix, one(l, s))), FoldQueue(cat(queuePrefix, one(s, l))); !sameQueue(a, b) {
			t.Errorf("queue.added{id} beside %s folds %+v one way and %+v the other", name, a, b)
		}
	}
}

func judge(t *testing.T, before []ledger.Event, newer []ledger.Event, l ledger.Event) (bool, error) {
	t.Helper()
	for j, s := range newer {
		ok, err := Commutes(cat(before, newer[:j]), len(before), l, s)
		if err != nil || !ok {
			return ok, err
		}
	}
	return true, nil
}

func TestCommutesQueueAddAfterFire(t *testing.T) {
	created := queueCreated(t, nil)
	withX := one(created, added(t, "x", "c"))

	t.Run("new id is re-based", func(t *testing.T) {
		fire, l := fired(t), added(t, "y", "c")
		ok, err := Commutes(withX, len(withX), l, fire)
		if err != nil || !ok {
			t.Fatalf("Commutes %v %v", ok, err)
		}
		after, rebased := FoldQueue(cat(withX, one(fire))), FoldQueue(cat(withX, one(fire, l)))
		if len(after.Fires) != len(rebased.Fires) || after.LastFire.Run != rebased.LastFire.Run || !slices.Equal(after.LastFire.Kept, rebased.LastFire.Kept) {
			t.Errorf("the add changed the fire: %+v vs %+v", after, rebased)
		}
		if !slices.Equal(rebased.Explicit, []string{"y"}) || rebased.Causes["y"] != "c" {
			t.Errorf("rebased queue %+v", rebased)
		}
	})

	for _, tc := range []struct {
		name   string
		before []ledger.Event
		newer  []ledger.Event
		local  ledger.Event
	}{
		{"same id claimed", withX, one(fired(t)), added(t, "x", "c")},
		{"same id kept", withX, one(fired(t, "x")), added(t, "x", "c2")},
		{"kept id not explicit", one(created), one(fired(t, "x")), added(t, "x", "c")},
		{"filtered queue", one(queueCreated(t, &Selection{Kind: "story"})), one(fired(t)), added(t, "y", "c")},
		{"filter set by update", one(created, ev(t, KindUpdated, Fields{Inputs: &Selection{Tag: "t"}})), one(fired(t)), added(t, "y", "c")},
		{"add then fire on the store", one(created), one(added(t, "x", "c"), fired(t)), added(t, "x", "c")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := judge(t, tc.before, tc.newer, tc.local)
			if err != nil || ok {
				t.Fatalf("judged %v %v, want false", ok, err)
			}
		})
	}

	t.Run("add then fire pairs", func(t *testing.T) {
		add, l := added(t, "x", "c"), added(t, "x", "c")
		if ok, err := Commutes(one(created), 1, l, add); err != nil || !ok {
			t.Fatalf("add beside add %v %v", ok, err)
		}
		if ok, err := Commutes(one(created, add), 1, l, fired(t)); err != nil || ok {
			t.Fatalf("add beside the fire that claimed it %v %v", ok, err)
		}
	})

	t.Run("undecodable fire", func(t *testing.T) {
		if _, err := Commutes(withX, len(withX), added(t, "y", "c"), raw(KindQueueFired, `{"kept":7}`)); err == nil {
			t.Fatal("an undecodable fire did not error")
		}
	})
}

func TestCommutesRefuses(t *testing.T) {
	prefix := one(queueCreated(t, nil), bound(t, "S"), added(t, "id", "c"))
	store := moved(t, "plan", "in_progress")
	l := added(t, "id", "c")
	for _, tc := range []struct {
		name     string
		local    ledger.Event
		store    ledger.Event
		wantsErr bool
	}{
		{"transition, matching from", moved(t, "backlog", "plan"), ev(t, KindUpdated, Fields{}), false},
		{"transition, mismatched from", moved(t, "plan", "blocked"), store, false},
		{"gate.run", ev(t, "gate.run", map[string]string{"gate": "g"}), store, false},
		{"seat.bound", bound(t, "T"), released(t, "S"), false},
		{"item.updated", ev(t, KindUpdated, Fields{}), store, false},
		{"operator attachment", ev(t, KindAttachmentAdd, Attachment{Name: "n", Operator: true}), store, false},
		{"queue.fired", fired(t), released(t, "S"), false},
		{"queue.removed", removed(t, "id"), released(t, "S"), false},
		{"branch.collected", ev(t, "branch.collected", map[string]string{}), released(t, "S"), false},
		{"unknown kind", ev(t, "mystery", map[string]string{}), released(t, "S"), false},
		{"add past transition", l, store, false},
		{"add past update", l, ev(t, KindUpdated, Fields{}), false},
		{"add past gate.run", l, ev(t, "gate.run", map[string]string{}), false},
		{"add past branch.collected", l, ev(t, "branch.collected", map[string]string{}), false},
		{"add past add of another cause", l, added(t, "id", "c2"), false},
		{"add past remove of it", l, removed(t, "id"), false},
		{"release past bind of the session", released(t, "S"), bound(t, "S"), false},
		{"release past a release of the session", released(t, "S"), released(t, "S"), false},
		{"release past an undecodable store release", released(t, "S"), raw(KindSeatReleased, `{"session":1}`), true},
		{"transition past an update setting workflow", moved(t, "plan", "in_progress"), ev(t, KindUpdated, Fields{Workflow: new(string)}), false},
		{"transition past an update setting status", moved(t, "plan", "in_progress"), ev(t, KindUpdated, Fields{Status: new(string)}), false},
		{"transition past an update setting repo", moved(t, "plan", "in_progress"), ev(t, KindUpdated, Fields{Repo: new(string)}), false},
		{"transition past an update setting a title and inputs", moved(t, "plan", "in_progress"), ev(t, KindUpdated, Fields{Title: new(string), Inputs: &Selection{}}), false},
		{"transition past a migration setting a title", moved(t, "plan", "in_progress"), ev(t, KindUpdated, map[string]string{"title": "t", "moved_state": "build"}), false},
		{"transition past a queue-file rewrite", moved(t, "plan", "in_progress"), mirrored(t, "q", Selection{}, Trigger{Workflow: "triage"}), false},
		{"transition past a queue-file title rewrite", moved(t, "plan", "in_progress"), titleRewrite(t), false},
		{"update past an update of the same field", ev(t, KindUpdated, Fields{Title: new(string)}), ev(t, KindUpdated, Fields{Title: new(string), Body: new(string)}), false},
		{"undecodable update past a descriptive update", raw(KindUpdated, `{"title":1}`), ev(t, KindUpdated, Fields{Title: new(string)}), true},
		{"undecodable release", raw(KindSeatReleased, `{"session":1}`), store, true},
		{"undecodable store add", l, raw(KindQueueAdded, `{"item":1}`), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := Commutes(prefix, len(prefix), tc.local, tc.store)
			if ok {
				t.Fatal("commutes")
			}
			if (err != nil) != tc.wantsErr {
				t.Fatalf("error %v, want one: %v", err, tc.wantsErr)
			}
		})
	}
}

type rewrite struct {
	Fields
	Cause string `json:"cause"`
}

func mirrored(t *testing.T, title string, in Selection, tr Trigger) ledger.Event {
	e := ev(t, KindUpdated, rewrite{Fields: Fields{Title: &title, Inputs: &in, Trigger: &tr}, Cause: QueueFileCause + ".satelle/queues/q.toml"})
	e.Actor = QueueFileActor
	return e
}

func TestQueueSettingsRewritesOnly(t *testing.T) {
	s1 := func() ledger.Event { return mirrored(t, "q1", Selection{}, Trigger{Workflow: "triage"}) }
	s2 := func() ledger.Event {
		return mirrored(t, "q2", Selection{Kind: "story"}, Trigger{Workflow: "triage", MinSize: 2})
	}
	prefix := one(queueCreated(t, nil), s1(), s2())
	local := cat(prefix, one(added(t, "s2", "c"), fired(t), added(t, "s3", "c")))
	fork := len(prefix)

	tailOnly := mirrored(t, "q3", Selection{Tag: "x"}, Trigger{Task: "t"})
	asCreated := mirrored(t, "q", Selection{}, Trigger{Workflow: "triage"})
	for name, tc := range map[string]struct {
		local []ledger.Event
		newer []ledger.Event
	}{
		"rewrites of prefix settings":         {local, one(s1(), s2(), s1())},
		"rewrite only the local tail held":    {cat(local, one(tailOnly)), one(tailOnly)},
		"empty inputs match nil inputs":       {local, one(asCreated)},
		"local tail with its own mirror":      {cat(local, one(s2())), one(s1())},
		"local tail with seats and a removal": {cat(local, one(bound(t, "S"), released(t, "S"), removed(t, "s3"))), one(s2())},
	} {
		t.Run(name, func(t *testing.T) {
			if !QueueSettingsRewritesOnly(tc.local, fork, tc.newer) {
				t.Fatal("not re-based")
			}
		})
	}

	notMirror := s1()
	notMirror.Actor = "me"
	shaped := func(cause string, edit func(f *Fields)) ledger.Event {
		title, tr := "q1", Trigger{Workflow: "triage"}
		f := Fields{Title: &title, Inputs: &Selection{}, Trigger: &tr}
		edit(&f)
		e := ev(t, KindUpdated, rewrite{Fields: f, Cause: cause})
		e.Actor = QueueFileActor
		return e
	}
	body, wf := "b", "triage"
	badCause := shaped("elsewhere", func(*Fields) {})
	withBody := shaped(QueueFileCause+"x", func(f *Fields) { f.Body = &body })
	withWorkflow := shaped(QueueFileCause+"x", func(f *Fields) { f.Workflow = &wf })
	noTrigger := shaped(QueueFileCause+"x", func(f *Fields) { f.Trigger = nil })
	movedTitle, movedTrigger := "q1", Trigger{Workflow: "triage"}
	withMovedState := ev(t, KindUpdated, struct {
		rewrite
		MovedState string `json:"moved_state"`
	}{rewrite{Fields: Fields{Title: &movedTitle, Inputs: &Selection{}, Trigger: &movedTrigger}, Cause: QueueFileCause + "x"}, "done"})
	withMovedState.Actor = QueueFileActor
	if !QueueSettingsRewritesOnly(local, fork, one(shaped(QueueFileCause+"x", func(*Fields) {}))) {
		t.Fatal("the unedited shape is not re-based")
	}
	story := ev(t, KindCreated, Fields{Kind: new(string), Title: new(string)})
	for name, tc := range map[string]struct {
		local []ledger.Event
		newer []ledger.Event
	}{
		"settings not on the chain":     {local, one(s1(), mirrored(t, "q9", Selection{}, Trigger{Workflow: "triage"}))},
		"actor not satelle":             {local, one(notMirror)},
		"cause not a queue file":        {local, one(badCause)},
		"rewrite also sets body":        {local, one(withBody)},
		"rewrite also sets workflow":    {local, one(withWorkflow)},
		"rewrite missing trigger":       {local, one(noTrigger)},
		"rewrite carries moved_state":   {local, one(withMovedState)},
		"store holds a release":         {local, one(s1(), released(t, "S"))},
		"store holds an add":            {local, one(added(t, "s9", "c"))},
		"no store events":               {local, nil},
		"local tail holds a transition": {cat(local, one(moved(t, "plan", "blocked"))), one(s1())},
		"not a queue":                   {one(story, s1()), one(s1())},
	} {
		t.Run(name, func(t *testing.T) {
			fork := fork
			if fork > len(tc.local) {
				fork = len(tc.local)
			}
			if QueueSettingsRewritesOnly(tc.local, fork, tc.newer) {
				t.Fatal("re-based")
			}
		})
	}
}

func requestEvents(t *testing.T, id string) map[string]ledger.Event {
	return map[string]ledger.Event{
		KindRequestOpened: ev(t, KindRequestOpened, RequestOpened{Request: id, Class: "decision", Body: "b", Addressee: RoleAddressee("operator"),
			AcceptByRisk: map[string][]string{RiskLow: {AcceptPerson, AcceptRelayed}, RiskMedium: {AcceptPerson}, RiskHigh: {AcceptPerson}}}),
		KindRequestAssessed:  ev(t, KindRequestAssessed, RequestAssessed{Request: id, Risk: RiskLow, Reason: "r", By: AssessedByPerson}),
		KindRequestAmended:   ev(t, KindRequestAmended, RequestAmended{Request: id, Body: "b2", Version: 1}),
		KindRequestNoted:     ev(t, KindRequestNoted, RequestNoted{Request: id, Body: "n"}),
		KindRequestWithdrawn: ev(t, KindRequestWithdrawn, RequestWithdrawn{Request: id}),
		KindRequestAnswered:  ev(t, KindRequestAnswered, RequestAnswered{Request: id, Option: "a", Proof: AnswerProofUnverified}),
		KindRequestActioned:  ev(t, KindRequestActioned, RequestActioned{Request: id, Answer: "ans", Session: "s"}),
	}
}

func ofKind(events []ledger.Event, kinds ...string) []ledger.Event {
	var out []ledger.Event
	for _, e := range events {
		if slices.Contains(kinds, e.Kind) {
			out = append(out, e)
		}
	}
	return out
}

func registerOf(events []ledger.Event) []Request {
	rows := FoldAssessments(FoldRequests(ofKind(events, KindRequestOpened), ofKind(events, KindRequestWithdrawn), ofKind(events, KindRequestNoted)),
		ofKind(events, KindRequestAssessed))
	return FoldAnswers(FoldAmendments(rows, ofKind(events, KindRequestAmended)), ofKind(events, KindRequestAnswered, KindRequestActioned))
}

func TestCommutesRequestEvents(t *testing.T) {
	kind := "story"
	prefix := one(ev(t, KindCreated, Fields{Kind: &kind, Title: new(string)}), bound(t, "S"), requestEvents(t, "r1")[KindRequestOpened])
	stores := map[string]ledger.Event{
		"transition":          moved(t, "", "in_progress"),
		"gate":                ev(t, "gate.run", map[string]string{"gate": "g", "verdict": "accept"}),
		"update":              ev(t, KindUpdated, Fields{Title: new(string)}),
		"operator attachment": ev(t, KindAttachmentAdd, Attachment{Name: "n", SHA256: "x", Operator: true}),
		"attachment":          ev(t, KindAttachmentAdd, Attachment{Name: "n", SHA256: "x"}),
		"bind":                bound(t, "T"),
		"release":             released(t, "S"),
		"queue add":           added(t, "id", "c"),
		"fire":                fired(t),
	}
	for k, e := range requestEvents(t, "r2") {
		stores[k+" r2"] = e
	}
	for lk, l := range requestEvents(t, "r1") {
		for name, s := range stores {
			ok, err := Commutes(prefix, len(prefix), l, s)
			if err != nil || !ok {
				t.Errorf("%s{r1} beside %s: %v %v", lk, name, ok, err)
				continue
			}
			ab, ba := cat(prefix, one(l, s)), cat(prefix, one(s, l))
			x, errA := Fold(ab)
			y, errB := Fold(ba)
			if errA != nil || errB != nil || !reflect.DeepEqual(x, y) {
				t.Errorf("%s{r1} beside %s folds the item %+v one way and %+v the other", lk, name, x, y)
			}
			if a, b := registerOf(ab), registerOf(ba); !reflect.DeepEqual(a, b) {
				t.Errorf("%s{r1} beside %s folds the requests %+v one way and %+v the other", lk, name, a, b)
			}
			if a, b := FoldSeats(ab), FoldSeats(ba); !slices.Equal(a, b) {
				t.Errorf("%s{r1} beside %s folds the seats %v one way and %v the other", lk, name, a, b)
			}
		}
	}
}

type registerRow struct {
	status, option, proof string
	notes                 int
}

func registerRows(events []ledger.Event) map[string]registerRow {
	out := map[string]registerRow{}
	for _, r := range registerOf(events) {
		out[r.ID] = registerRow{r.Status, r.AnswerOption, r.AnsweredProof, r.Notes}
	}
	return out
}

func answered(t *testing.T, id, option, proof string, at time.Time) ledger.Event {
	e := ev(t, KindRequestAnswered, RequestAnswered{Request: id, Option: option, Proof: proof})
	e.At = at
	return e
}

func withdrawn(t *testing.T, id string, at time.Time) ledger.Event {
	e := ev(t, KindRequestWithdrawn, RequestWithdrawn{Request: id})
	e.At = at
	return e
}

func sameRegisterBothWays(t *testing.T, prefix []ledger.Event, name string, l, s ledger.Event) {
	t.Helper()
	ab, ba := cat(prefix, one(l, s)), cat(prefix, one(s, l))
	if a, b := registerRows(ab), registerRows(ba); !maps.Equal(a, b) {
		t.Errorf("%s folds the requests %+v one way and %+v the other", name, a, b)
	}
}

func TestCommutesPastAStoreAnswerOrNote(t *testing.T) {
	prefix := storyPrefix(t, requestEvents(t, "r1")[KindRequestOpened], requestEvents(t, "r2")[KindRequestOpened])
	locals := map[string]ledger.Event{
		"transition":          moved(t, "plan", "in_progress"),
		"gate.start":          ev(t, "gate.start", map[string]string{"gate": "g"}),
		"gate.run":            ev(t, "gate.run", map[string]string{"gate": "g", "verdict": "accept"}),
		"update":              ev(t, KindUpdated, Fields{Title: new(string)}),
		"bind":                bound(t, "T"),
		"release":             released(t, "S"),
		"attachment":          attached(t, "m", false),
		"operator attachment": attached(t, "m", true),
		"collect":             ev(t, "branch.collected", map[string]string{}),
		"unknown kind":        ev(t, "mystery", map[string]string{}),
	}
	for k, e := range requestEvents(t, "r1") {
		locals[k+" r1"] = e
	}
	stores := map[string]ledger.Event{
		"answered r2": requestEvents(t, "r2")[KindRequestAnswered],
		"noted r2":    requestEvents(t, "r2")[KindRequestNoted],
	}
	for sname, s := range stores {
		for lname, l := range locals {
			name := lname + " beside a store " + sname
			ok, err := Commutes(prefix, len(prefix), l, s)
			if err != nil || !ok {
				t.Errorf("%s: %v %v", name, ok, err)
				continue
			}
			ab, ba := cat(prefix, one(l, s)), cat(prefix, one(s, l))
			x, errA := Fold(ab)
			y, errB := Fold(ba)
			if errA != nil || errB != nil || !reflect.DeepEqual(x, y) {
				t.Errorf("%s folds %+v (%v) one way and %+v (%v) the other", name, x, errA, y, errB)
			}
			if a, b := FoldSeats(ab), FoldSeats(ba); !slices.Equal(a, b) {
				t.Errorf("%s folds the seats %v one way and %v the other", name, a, b)
			}
			sameRegisterBothWays(t, prefix, name, l, s)
		}
	}
}

func TestCommutesRefusesASameRequestEvent(t *testing.T) {
	prefix := one(requestEvents(t, "r1")[KindRequestOpened])
	commutes := map[[2]string]bool{
		{KindRequestNoted, KindRequestNoted}:     true,
		{KindRequestWithdrawn, KindRequestNoted}: true,
		{KindRequestAnswered, KindRequestNoted}:  true,
		{KindRequestNoted, KindRequestAnswered}:  true,
	}
	for lk, l := range requestEvents(t, "r1") {
		for sk, s := range requestEvents(t, "r1") {
			want := commutes[[2]string{lk, sk}]
			ok, err := Commutes(prefix, len(prefix), l, s)
			if ok != want || err != nil {
				t.Errorf("%s{r1} beside the store's %s{r1}: %v %v, want %v", lk, sk, ok, err, want)
			}
			if want {
				sameRegisterBothWays(t, prefix, lk+" beside the store's "+sk, l, s)
			}
		}
	}

	storeAnswer := answered(t, "r1", "a", AnswerProofUnverified, commuteAt)
	personAnswer := answered(t, "r1", "a", AnswerProofTerminal, commuteAt)
	later := commuteAt.Add(time.Minute)
	for _, tc := range []struct {
		name  string
		local ledger.Event
		store ledger.Event
		want  bool
	}{
		{"withdrawal after the answer", withdrawn(t, "r1", later), storeAnswer, true},
		{"withdrawal before the answer", withdrawn(t, "r1", commuteAt.Add(-time.Minute)), storeAnswer, false},
		{"withdrawal at the answer's instant", withdrawn(t, "r1", commuteAt), storeAnswer, false},
		{"same option, terminal, beside an unverified answer", answered(t, "r1", "a", AnswerProofTerminal, later), storeAnswer, true},
		{"same option, terminal, beside a terminal answer", answered(t, "r1", "a", AnswerProofTerminal, later), personAnswer, true},
		{"same option, relayed", answered(t, "r1", "a", AnswerProofRelayed, later), personAnswer, false},
		{"same option, independent", answered(t, "r1", "a", AnswerProofIndependent, later), personAnswer, false},
		{"same option, unverified", answered(t, "r1", "a", AnswerProofUnverified, later), personAnswer, false},
		{"same option, no proof", answered(t, "r1", "a", "", later), personAnswer, false},
		{"different option, terminal", answered(t, "r1", "b", AnswerProofTerminal, later), storeAnswer, false},
		{"no option, terminal", answered(t, "r1", "", AnswerProofTerminal, later), answered(t, "r1", "", AnswerProofTerminal, commuteAt), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := Commutes(prefix, len(prefix), tc.local, tc.store)
			if err != nil || ok != tc.want {
				t.Fatalf("Commutes %v %v, want %v", ok, err, tc.want)
			}
			if tc.want {
				sameRow := func(events []ledger.Event) registerRow { return registerRows(events)["r1"] }
				got := sameRow(cat(prefix, one(tc.store, tc.local)))
				if got.status != RequestStatusAnswered || got.option != "a" {
					t.Fatalf("re-based r1 folds %+v, want answered a", got)
				}
				if tc.local.Kind == KindRequestWithdrawn {
					sameRegisterBothWays(t, prefix, tc.name, tc.local, tc.store)
				}
			}
		})
	}
	t.Run("a later withdrawal keeps the store's answer", func(t *testing.T) {
		rows := registerOf(cat(prefix, one(storeAnswer, withdrawn(t, "r1", later))))
		if r := rows[0]; r.Status != RequestStatusAnswered || r.AnswerOption != "a" || r.AnsweredProof != AnswerProofUnverified {
			t.Fatalf("r1 folds %+v", r)
		}
	})

	store := moved(t, "plan", "in_progress")
	r2 := requestEvents(t, "r2")
	for _, tc := range []struct {
		name     string
		local    ledger.Event
		store    ledger.Event
		wantsErr bool
	}{
		{"undecodable local request", raw(KindRequestAnswered, `{"request":1}`), store, true},
		{"undecodable store request", requestEvents(t, "r1")[KindRequestNoted], raw(KindRequestAnswered, `{"request":1}`), true},
		{"undecodable local answer of the same request", raw(KindRequestAnswered, `{"request":"r1","option":1}`), storeAnswer, true},
		{"undecodable store answer beside a transition", moved(t, "plan", "blocked"), raw(KindRequestAnswered, `{"request":1}`), true},
		{"undecodable store note beside a gate run", ev(t, "gate.run", map[string]string{}), raw(KindRequestNoted, `{"request":1}`), true},
		{"local request with no id", raw(KindRequestAnswered, `{"option":"a"}`), store, false},
		{"update past a store request", ev(t, KindUpdated, Fields{}), r2[KindRequestOpened], false},
		{"transition past a store request", moved(t, "plan", "blocked"), r2[KindRequestOpened], false},
		{"queue add past a store answer", added(t, "id", "c"), r2[KindRequestAnswered], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := Commutes(prefix, len(prefix), tc.local, tc.store)
			if ok {
				t.Fatal("commutes")
			}
			if (err != nil) != tc.wantsErr {
				t.Fatalf("error %v, want one: %v", err, tc.wantsErr)
			}
		})
	}

	stores := map[string]ledger.Event{
		"transition": store,
		"seat.bound": bound(t, "T"),
		"gate.run":   ev(t, "gate.run", map[string]string{"gate": "g", "verdict": "accept"}),
	}
	for _, k := range []string{KindRequestOpened, KindRequestAmended, KindRequestWithdrawn, KindRequestActioned, KindRequestAssessed} {
		stores[k+" r2"] = r2[k]
	}
	for lname, l := range map[string]ledger.Event{"transition": moved(t, "plan", "blocked"), "gate.run": ev(t, "gate.run", map[string]string{"gate": "g"})} {
		for sname, s := range stores {
			if ok, err := Commutes(prefix, len(prefix), l, s); ok || err != nil {
				t.Errorf("%s beside a store %s: %v %v", lname, sname, ok, err)
			}
		}
	}
}

func attached(t *testing.T, name string, operator bool) ledger.Event {
	return ev(t, KindAttachmentAdd, Attachment{Name: name, SHA256: name, Operator: operator})
}

func latestByName(events []ledger.Event) map[string]string {
	latest, _ := LatestAttachments(FoldAttachments(events))
	out := map[string]string{}
	for _, a := range latest {
		out[a.Name] = a.SHA256
	}
	return out
}

func storyPrefix(t *testing.T, more ...ledger.Event) []ledger.Event {
	kind, status := "story", "plan"
	return cat(one(ev(t, KindCreated, Fields{Kind: &kind, Title: new(string), Status: &status}), bound(t, "S")), more)
}

func commutesPastStoreAttachmentBothWays(t *testing.T, where string, prefix, queuePrefix []ledger.Event, locals, queueLocals map[string]ledger.Event) {
	t.Helper()
	fork := len(prefix)
	for sname, s := range map[string]ledger.Event{"attachment": attached(t, "n", false), "operator attachment": attached(t, "n", true)} {
		for lname, l := range locals {
			ok, err := Commutes(prefix, fork, l, s)
			if err != nil || !ok {
				t.Errorf("%s beside a store %s n %s: %v %v", lname, sname, where, ok, err)
				continue
			}
			ab, ba := cat(prefix, one(l, s)), cat(prefix, one(s, l))
			x, errA := Fold(ab)
			y, errB := Fold(ba)
			if errA != nil || errB != nil || !reflect.DeepEqual(x, y) {
				t.Errorf("%s beside a store %s n %s folds %+v (%v) one way and %+v (%v) the other", lname, sname, where, x, errA, y, errB)
			}
			if a, b := FoldSeats(ab), FoldSeats(ba); !slices.Equal(a, b) {
				t.Errorf("%s beside a store %s n %s folds the seats %v one way and %v the other", lname, sname, where, a, b)
			}
			if a, b := latestByName(ab), latestByName(ba); !maps.Equal(a, b) {
				t.Errorf("%s beside a store %s n %s holds %v one way and %v the other", lname, sname, where, a, b)
			}
		}
		for lname, l := range queueLocals {
			ok, err := Commutes(queuePrefix, len(queuePrefix), l, s)
			if err != nil || !ok {
				t.Errorf("%s beside a store %s n %s: %v %v", lname, sname, where, ok, err)
				continue
			}
			if a, b := FoldQueue(cat(queuePrefix, one(l, s))), FoldQueue(cat(queuePrefix, one(s, l))); !sameQueue(a, b) {
				t.Errorf("%s beside a store %s n %s folds %+v one way and %+v the other", lname, sname, where, a, b)
			}
		}
	}
}

func TestCommutesPastANewStoreAttachment(t *testing.T) {
	prefix := storyPrefix(t, attached(t, "old", false))
	fork := len(prefix)
	locals := map[string]ledger.Event{
		"transition":          moved(t, "plan", "in_progress"),
		"gate":                ev(t, "gate.run", map[string]string{"gate": "g", "verdict": "accept"}),
		"update":              ev(t, KindUpdated, Fields{Title: new(string)}),
		"bind":                bound(t, "T"),
		"release":             released(t, "S"),
		"collect":             ev(t, "branch.collected", map[string]string{}),
		"unknown kind":        ev(t, "mystery", map[string]string{}),
		"attachment":          attached(t, "m", false),
		"operator attachment": attached(t, "m", true),
	}
	for k, e := range requestEvents(t, "r1") {
		locals[k] = e
	}
	queueLocals := map[string]ledger.Event{"queue add": added(t, "id", "c"), "fire": fired(t), "queue remove": removed(t, "x")}
	queuePrefix := one(queueCreated(t, nil), added(t, "x", "c0"), attached(t, "old", false))
	commutesPastStoreAttachmentBothWays(t, "new to the chain", prefix, queuePrefix, locals, queueLocals)

	t.Run("two store attachments of one new name", func(t *testing.T) {
		before := cat(prefix, one(attached(t, "n", false)))
		if ok, err := Commutes(before, fork, moved(t, "plan", "in_progress"), attached(t, "n", false)); err != nil || !ok {
			t.Fatalf("Commutes %v %v", ok, err)
		}
	})
}

func TestCommutesPastARepeatedStoreAttachmentWithoutAGate(t *testing.T) {
	prefix := storyPrefix(t, attached(t, "n", false))
	locals := map[string]ledger.Event{
		"transition":          moved(t, "plan", "in_progress"),
		"update":              ev(t, KindUpdated, Fields{Title: new(string)}),
		"bind":                bound(t, "T"),
		"collect":             ev(t, "branch.collected", map[string]string{}),
		"unknown kind":        ev(t, "mystery", map[string]string{}),
		"attachment":          attached(t, "m", false),
		"operator attachment": attached(t, "m", true),
	}
	queuePrefix := one(queueCreated(t, nil), added(t, "x", "c0"), attached(t, "n", false))
	queueLocals := map[string]ledger.Event{"queue add": added(t, "id", "c")}
	commutesPastStoreAttachmentBothWays(t, "already on the prefix", prefix, queuePrefix, locals, queueLocals)
}

func TestCommutesRefusesBesideAStoreAttachment(t *testing.T) {
	onPrefix := storyPrefix(t, attached(t, "n", false))
	locals := map[string]ledger.Event{
		"gate":       ev(t, "gate.run", map[string]string{"gate": "g", "verdict": "accept"}),
		"gate.start": ev(t, "gate.start", map[string]string{"gate": "g"}),
	}
	for _, op := range []bool{false, true} {
		s := attached(t, "n", op)
		for lname, l := range locals {
			if ok, err := Commutes(onPrefix, len(onPrefix), l, s); ok || err != nil {
				t.Errorf("%s beside a store attachment (operator %v) of a name on the prefix: %v %v", lname, op, ok, err)
			}
		}
		if ok, err := Commutes(onPrefix, len(onPrefix), released(t, "S"), s); !ok || err != nil {
			t.Errorf("a release beside a store attachment of a name on the prefix: %v %v", ok, err)
		}
		for lk, l := range requestEvents(t, "r1") {
			if ok, err := Commutes(onPrefix, len(onPrefix), l, s); !ok || err != nil {
				t.Errorf("%s beside a store attachment of a name on the prefix: %v %v", lk, ok, err)
			}
		}
	}
	for _, lop := range []bool{false, true} {
		for _, sop := range []bool{false, true} {
			if ok, err := Commutes(onPrefix, len(onPrefix), attached(t, "n", lop), attached(t, "n", sop)); ok || err != nil {
				t.Errorf("local attachment n (operator %v) beside the store's (operator %v) of a name on the prefix: %v %v", lop, sop, ok, err)
			}
		}
	}

	prefix := storyPrefix(t, attached(t, "old", false))
	for _, lop := range []bool{false, true} {
		for _, sop := range []bool{false, true} {
			if ok, err := Commutes(prefix, len(prefix), attached(t, "n", lop), attached(t, "n", sop)); ok || err != nil {
				t.Errorf("local attachment n (operator %v) beside the store's (operator %v): %v %v", lop, sop, ok, err)
			}
		}
	}

	undecodable := raw(KindAttachmentAdd, `{"name":1}`)
	for _, tc := range []struct {
		name   string
		before []ledger.Event
		fork   int
		local  ledger.Event
		store  ledger.Event
	}{
		{"undecodable store attachment", prefix, len(prefix), moved(t, "plan", "in_progress"), undecodable},
		{"undecodable prefix attachment", storyPrefix(t, undecodable), len(prefix), moved(t, "plan", "in_progress"), attached(t, "n", false)},
		{"undecodable local attachment", prefix, len(prefix), undecodable, attached(t, "n", false)},
		{"fork past the events before", prefix, len(prefix) + 1, moved(t, "plan", "in_progress"), attached(t, "n", false)},
		{"negative fork", prefix, -1, moved(t, "plan", "in_progress"), attached(t, "n", false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := Commutes(tc.before, tc.fork, tc.local, tc.store)
			if ok || err == nil {
				t.Fatalf("Commutes %v %v, want false with an error", ok, err)
			}
		})
	}
}

func TestCommutesANewLocalAttachmentPastAStoreMove(t *testing.T) {
	prefix := storyPrefix(t, attached(t, "old", false))
	l := attached(t, "m", false)
	for name, s := range map[string]ledger.Event{
		"transition":         moved(t, "plan", "in_progress"),
		"update of workflow": ev(t, KindUpdated, Fields{Workflow: new(string)}),
		"update of status":   ev(t, KindUpdated, Fields{Status: new(string)}),
		"update of repo":     ev(t, KindUpdated, Fields{Repo: new(string)}),
		"empty update":       ev(t, KindUpdated, Fields{}),
		"queue-file rewrite": titleRewrite(t),
		"descriptive update": ev(t, KindUpdated, Fields{Title: new(string)}),
	} {
		ok, err := Commutes(prefix, len(prefix), l, s)
		if err != nil || !ok {
			t.Errorf("a new attachment beside a store %s: %v %v", name, ok, err)
			continue
		}
		ab, ba := cat(prefix, one(l, s)), cat(prefix, one(s, l))
		x, errA := Fold(ab)
		y, errB := Fold(ba)
		if errA != nil || errB != nil || !reflect.DeepEqual(x, y) {
			t.Errorf("a new attachment beside a store %s folds %+v (%v) one way and %+v (%v) the other", name, x, errA, y, errB)
		}
		if a, b := FoldSeats(ab), FoldSeats(ba); !slices.Equal(a, b) {
			t.Errorf("a new attachment beside a store %s folds the seats %v one way and %v the other", name, a, b)
		}
		if a, b := latestByName(ab), latestByName(ba); !maps.Equal(a, b) {
			t.Errorf("a new attachment beside a store %s holds %v one way and %v the other", name, a, b)
		}
	}
}

func TestCommutesRefusesALocalAttachmentPastAStoreMove(t *testing.T) {
	prefix := storyPrefix(t, attached(t, "old", false))
	toWork := moved(t, "plan", "in_progress")
	m := attached(t, "m", false)
	withN := storyPrefix(t, attached(t, "n", false))
	for _, tc := range []struct {
		name   string
		before []ledger.Event
		fork   int
		local  ledger.Event
		store  ledger.Event
	}{
		{"name on the chain past a transition", withN, len(withN), attached(t, "n", false), toWork},
		{"name an earlier store event attached", cat(prefix, one(m)), len(prefix), m, toWork},
		{"past a migration update", prefix, len(prefix), m, ev(t, KindUpdated, map[string]string{"title": "t", "moved_state": "build"})},
		{"operator attachment past a workflow update", prefix, len(prefix), attached(t, "m", true), ev(t, KindUpdated, Fields{Workflow: new(string)})},
		{"operator attachment past a transition", prefix, len(prefix), attached(t, "m", true), toWork},
		{"past a store release", prefix, len(prefix), m, released(t, "T")},
		{"past a store bind", prefix, len(prefix), m, bound(t, "T")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ok, err := Commutes(tc.before, tc.fork, tc.local, tc.store); ok || err != nil {
				t.Fatalf("Commutes %v %v, want false with no error", ok, err)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		before []ledger.Event
		local  ledger.Event
	}{
		{"undecodable local attachment", prefix, raw(KindAttachmentAdd, `{"name":1}`)},
		{"undecodable chain attachment", storyPrefix(t, raw(KindAttachmentAdd, `{"name":1}`)), m},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ok, err := Commutes(tc.before, len(tc.before), tc.local, toWork); ok || err == nil {
				t.Fatalf("Commutes %v %v, want false with an error", ok, err)
			}
		})
	}
}

func withID(e ledger.Event, id string) ledger.Event {
	e.ID = id
	return e
}

func TestCommutesAnActionedPastARepeatedStoreAnswer(t *testing.T) {
	ada := map[string]any{"identity": "ada@example.com"}
	answer := func(id string, over map[string]any) ledger.Event {
		p := map[string]any{"request": "r1", "option": "a", "proof": AnswerProofUnverified, "session": "s", "origin": ada}
		maps.Copy(p, over)
		return withID(ev(t, KindRequestAnswered, p), id)
	}
	opened := requestEvents(t, "r1")[KindRequestOpened]
	a1 := answer("ans_1", nil)
	prefix := storyPrefix(t, opened, a1)
	actioned := func(answer string) ledger.Event {
		return ev(t, KindRequestActioned, RequestActioned{Request: "r1", Answer: answer, Session: "s"})
	}

	a2 := answer("ans_2", nil)
	l := actioned("ans_1")
	if ok, err := Commutes(prefix, len(prefix), l, a2); err != nil || !ok {
		t.Fatalf("an actioned of the standing answer beside a store repeat: %v %v", ok, err)
	}
	x, y := registerOf(cat(prefix, one(l, a2))), registerOf(cat(prefix, one(a2, l)))
	if !reflect.DeepEqual(x, y) {
		t.Fatalf("the register folds %+v one way and %+v the other", x, y)
	}
	if r := y[0]; r.Status != RequestStatusActioned || r.AnsweredEvent != "ans_1" || r.ActionedAnswer != "ans_1" || r.AnswerOption != "a" {
		t.Fatalf("the re-based register %+v", r)
	}

	for name, over := range map[string]map[string]any{
		"option":   {"option": "b"},
		"body":     {"body": "text"},
		"comment":  {"comment": "again"},
		"answerer": {"origin": map[string]any{"identity": "bob@example.com"}},
		"proof":    {"proof": AnswerProofTerminal},
		"act":      {"act_identity": "x", "act_result": "y"},
	} {
		if ok, err := Commutes(prefix, len(prefix), l, answer("ans_2", over)); ok || err != nil {
			t.Errorf("an actioned beside a store answer that differs in %s: %v %v", name, ok, err)
		}
	}

	openOnly := storyPrefix(t, opened)
	if ok, err := Commutes(openOnly, len(openOnly), l, a2); ok || err != nil {
		t.Errorf("an actioned beside a store answer with no standing answer: %v %v", ok, err)
	}
	if ok, err := Commutes(prefix, len(prefix), actioned("ans_other"), a2); ok || err != nil {
		t.Errorf("an actioned naming another answer beside a store repeat: %v %v", ok, err)
	}
	if ok, err := Commutes(prefix, len(prefix), raw(KindRequestActioned, `{"request":"r1","answer":1}`), a2); ok || err == nil {
		t.Errorf("an undecodable actioned beside a store repeat: %v %v, want false with an error", ok, err)
	}
}

func titleRewrite(t *testing.T) ledger.Event {
	title := "q"
	e := ev(t, KindUpdated, rewrite{Fields: Fields{Title: &title}, Cause: QueueFileCause + ".satelle/queues/q.toml"})
	e.Actor = QueueFileActor
	return e
}

func descriptiveUpdates(t *testing.T) map[string]ledger.Event {
	text, list := "s", []string{"s"}
	return map[string]ledger.Event{
		"title": ev(t, KindUpdated, Fields{Title: &text}), "body": ev(t, KindUpdated, Fields{Body: &text}),
		"criteria": ev(t, KindUpdated, Fields{Criteria: &list}), "tags": ev(t, KindUpdated, Fields{Tags: &list}),
		"category": ev(t, KindUpdated, Fields{Category: &text}), "parent": ev(t, KindUpdated, Fields{Parent: &text}),
		"assignees": ev(t, KindUpdated, Fields{Assignees: &list}), "assignee": ev(t, KindUpdated, Fields{Assignee: &text}),
	}
}

func TestCommutesPastADescriptiveUpdate(t *testing.T) {
	prefix := storyPrefix(t, requestEvents(t, "r1")[KindRequestOpened])
	queuePrefix := one(queueCreated(t, nil), bound(t, "S"), added(t, "x", "c0"))
	local := "l"
	for field, s := range descriptiveUpdates(t) {
		other := ev(t, KindUpdated, Fields{Owner: &local})
		if field != "body" {
			other = ev(t, KindUpdated, Fields{Body: &local})
		}
		locals := map[string]ledger.Event{
			"transition":          moved(t, "plan", "in_progress"),
			"bind":                bound(t, "T"),
			"release":             released(t, "S"),
			"gate.start":          ev(t, "gate.start", map[string]string{"gate": "g"}),
			"gate.run":            ev(t, "gate.run", map[string]string{"gate": "g", "verdict": "accept"}),
			"attachment":          attached(t, "m", false),
			"operator attachment": attached(t, "m", true),
			"collect":             ev(t, "branch.collected", map[string]string{}),
			"update of another":   other,
		}
		for k, e := range requestEvents(t, "r1") {
			locals[k+" r1"] = e
		}
		for lname, l := range locals {
			name := lname + " beside a store update of " + field
			ok, err := Commutes(prefix, len(prefix), l, s)
			if err != nil || !ok {
				t.Errorf("%s: %v %v", name, ok, err)
				continue
			}
			ab, ba := cat(prefix, one(l, s)), cat(prefix, one(s, l))
			x, errA := Fold(ab)
			y, errB := Fold(ba)
			if errA != nil || errB != nil || !reflect.DeepEqual(x, y) {
				t.Errorf("%s folds %+v (%v) one way and %+v (%v) the other", name, x, errA, y, errB)
			}
			if a, b := FoldSeats(ab), FoldSeats(ba); !slices.Equal(a, b) {
				t.Errorf("%s folds the seats %v one way and %v the other", name, a, b)
			}
		}
		l := added(t, "id", "c")
		ok, err := Commutes(queuePrefix, len(queuePrefix), l, s)
		if err != nil || !ok {
			t.Errorf("queue.added beside a store update of %s: %v %v", field, ok, err)
			continue
		}
		if a, b := FoldQueue(cat(queuePrefix, one(l, s))), FoldQueue(cat(queuePrefix, one(s, l))); !sameQueue(a, b) {
			t.Errorf("queue.added beside a store update of %s folds %+v one way and %+v the other", field, a, b)
		}
	}
}

func withProvenance(t *testing.T, e ledger.Event) ledger.Event {
	t.Helper()
	p, err := ledger.WithOrigin(e.Payload, &ledger.Origin{Machine: "m", Role: ledger.RoleSession, Worktree: "/w"})
	if err != nil {
		t.Fatal(err)
	}
	e.Payload = p
	return e
}

func TestCommutesPastAnUpdateCarryingProvenance(t *testing.T) {
	prefix := storyPrefix(t)
	crit, title := []string{"c"}, "t"
	s := withProvenance(t, ev(t, KindUpdated, Fields{Criteria: &crit}))
	fields, err := UpdatedFields(s)
	if err != nil || !slices.Equal(fields, []string{"criteria"}) {
		t.Fatalf("the store update sets %v (%v), want criteria alone", fields, err)
	}
	for name, tc := range map[string]struct {
		local ledger.Event
		want  bool
	}{
		"transition":             {moved(t, "plan", "in_progress"), true},
		"update of another":      {withProvenance(t, ev(t, KindUpdated, Fields{Title: &title})), true},
		"update of the same one": {withProvenance(t, ev(t, KindUpdated, Fields{Criteria: &crit})), false},
	} {
		ok, err := Commutes(prefix, len(prefix), tc.local, s)
		if err != nil || ok != tc.want {
			t.Errorf("%s: %v %v, want %v", name, ok, err, tc.want)
		}
	}
	if got := SharedFields(one(withProvenance(t, ev(t, KindUpdated, Fields{Criteria: &crit, Title: &title}))), one(s)); !slices.Equal(got, []string{"criteria"}) {
		t.Errorf("shared fields %v, want criteria", got)
	}
}
