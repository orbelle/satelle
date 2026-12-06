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
		"release S": released(t, "S"), "release T": released(t, "T"), "bind T": bound(t, "T"),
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
		{"attachment", ev(t, KindAttachmentAdd, Attachment{Name: "n"}), store, false},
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

func TestCommutesRefusesASameRequestEvent(t *testing.T) {
	prefix := one(requestEvents(t, "r1")[KindRequestOpened])
	for lk, l := range requestEvents(t, "r1") {
		for sk, s := range requestEvents(t, "r1") {
			if ok, err := Commutes(prefix, len(prefix), l, s); ok || err != nil {
				t.Errorf("%s{r1} beside the store's %s{r1}: %v %v", lk, sk, ok, err)
			}
		}
	}
	store := moved(t, "plan", "in_progress")
	for _, tc := range []struct {
		name     string
		local    ledger.Event
		store    ledger.Event
		wantsErr bool
	}{
		{"undecodable local request", raw(KindRequestAnswered, `{"request":1}`), store, true},
		{"undecodable store request", requestEvents(t, "r1")[KindRequestNoted], raw(KindRequestAnswered, `{"request":1}`), true},
		{"local request with no id", raw(KindRequestAnswered, `{"option":"a"}`), store, false},
		{"update past a store request", ev(t, KindUpdated, Fields{}), requestEvents(t, "r2")[KindRequestOpened], false},
		{"gate.run past a store request", ev(t, "gate.run", map[string]string{}), requestEvents(t, "r2")[KindRequestAnswered], false},
		{"transition past a store request", moved(t, "plan", "blocked"), requestEvents(t, "r2")[KindRequestOpened], false},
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
	for sname, s := range map[string]ledger.Event{"attachment": attached(t, "n", false), "operator attachment": attached(t, "n", true)} {
		for lname, l := range locals {
			ok, err := Commutes(prefix, fork, l, s)
			if err != nil || !ok {
				t.Errorf("%s beside a store %s n: %v %v", lname, sname, ok, err)
				continue
			}
			ab, ba := cat(prefix, one(l, s)), cat(prefix, one(s, l))
			x, errA := Fold(ab)
			y, errB := Fold(ba)
			if errA != nil || errB != nil || !reflect.DeepEqual(x, y) {
				t.Errorf("%s beside a store %s n folds %+v (%v) one way and %+v (%v) the other", lname, sname, x, errA, y, errB)
			}
			if a, b := FoldSeats(ab), FoldSeats(ba); !slices.Equal(a, b) {
				t.Errorf("%s beside a store %s n folds the seats %v one way and %v the other", lname, sname, a, b)
			}
			if a, b := latestByName(ab), latestByName(ba); !maps.Equal(a, b) {
				t.Errorf("%s beside a store %s n holds %v one way and %v the other", lname, sname, a, b)
			}
		}
		for lname, l := range queueLocals {
			ok, err := Commutes(queuePrefix, len(queuePrefix), l, s)
			if err != nil || !ok {
				t.Errorf("%s beside a store %s n: %v %v", lname, sname, ok, err)
				continue
			}
			if a, b := FoldQueue(cat(queuePrefix, one(l, s))), FoldQueue(cat(queuePrefix, one(s, l))); !sameQueue(a, b) {
				t.Errorf("%s beside a store %s n folds %+v one way and %+v the other", lname, sname, a, b)
			}
		}
	}

	t.Run("two store attachments of one new name", func(t *testing.T) {
		before := cat(prefix, one(attached(t, "n", false)))
		if ok, err := Commutes(before, fork, moved(t, "plan", "in_progress"), attached(t, "n", false)); err != nil || !ok {
			t.Fatalf("Commutes %v %v", ok, err)
		}
	})
}

func TestCommutesRefusesBesideAStoreAttachment(t *testing.T) {
	onPrefix := storyPrefix(t, attached(t, "n", false))
	locals := map[string]ledger.Event{
		"transition":   moved(t, "plan", "in_progress"),
		"gate":         ev(t, "gate.run", map[string]string{"gate": "g", "verdict": "accept"}),
		"update":       ev(t, KindUpdated, Fields{Title: new(string)}),
		"bind":         bound(t, "T"),
		"queue add":    added(t, "id", "c"),
		"attachment":   attached(t, "m", false),
		"unknown kind": ev(t, "mystery", map[string]string{}),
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
