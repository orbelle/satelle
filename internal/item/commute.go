package item

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/bobmcallan/satelle/internal/ledger"
)

func Commutes(before []ledger.Event, fork int, local, store ledger.Event) (bool, error) {
	if fork < 0 || fork > len(before) {
		return false, fmt.Errorf("fork %d outside the %d events before the store event", fork, len(before))
	}
	switch {
	case local.Kind == KindSeatReleased:
		return releaseCommutes(local, store)
	case isRequestKind(local.Kind):
		return requestCommutes(before, local, store)
	case store.Kind == KindAttachmentAdd:
		return storeAttachmentCommutes(before[:fork], local, store)
	case descriptiveUpdate(store):
		return updateCommutes(local, store)
	case local.Kind == KindAttachmentAdd && (store.Kind == KindTransitioned || (store.Kind == KindUpdated && movedState(store) == "")):
		return newAttachmentCommutes(before, local)
	case local.Kind == KindQueueAdded:
		return queueAddCommutes(before, local, store)
	case store.Kind == KindRequestAnswered || store.Kind == KindRequestNoted:
		return storeAnswerCommutes(store)
	}
	return false, nil
}

var descriptiveFields = map[string]bool{
	"title": true, "body": true, "criteria": true, "tags": true,
	"category": true, "parent": true, "assignees": true, "assignee": true,
}

func UpdatedFields(e ledger.Event) ([]string, error) {
	if e.Kind != KindUpdated {
		return nil, nil
	}
	return fieldKeys(e)
}

func fieldKeys(e ledger.Event) ([]string, error) {
	var f Fields
	if err := e.Decode(&f); err != nil {
		return nil, err
	}
	b, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(keys)), nil
}

func descriptiveUpdate(e ledger.Event) bool {
	if e.Kind != KindUpdated || movedState(e) != "" || IsQueueFileEvent(e) {
		return false
	}
	fields, err := UpdatedFields(e)
	if err != nil || len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		if !descriptiveFields[f] {
			return false
		}
	}
	return true
}

func setFields(events []ledger.Event) map[string]bool {
	set := map[string]bool{}
	for _, e := range events {
		fields, err := UpdatedFields(e)
		if err != nil {
			continue
		}
		for _, f := range fields {
			set[f] = true
		}
	}
	return set
}

func SharedFields(local, store []ledger.Event) []string {
	l, s := setFields(local), setFields(store)
	var out []string
	for f := range l {
		if s[f] {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}

func updateCommutes(local, store ledger.Event) (bool, error) {
	if local.Kind != KindUpdated {
		return true, nil
	}
	if _, err := UpdatedFields(local); err != nil {
		return false, err
	}
	return len(SharedFields([]ledger.Event{local}, []ledger.Event{store})) == 0, nil
}

func storeAnswerCommutes(store ledger.Event) (bool, error) {
	if _, err := requestOf(store); err != nil {
		return false, err
	}
	return true, nil
}

func storeAttachmentCommutes(shared []ledger.Event, local, store ledger.Event) (bool, error) {
	var s Attachment
	if err := store.Decode(&s); err != nil {
		return false, err
	}
	onPrefix, err := nameAttached(shared, s.Name)
	if err != nil {
		return false, err
	}
	if local.Kind == KindAttachmentAdd {
		var l Attachment
		if err := local.Decode(&l); err != nil {
			return false, err
		}
		if l.Name == s.Name {
			return false, nil
		}
	}
	if onPrefix {
		return local.Kind != KindGateStart && local.Kind != KindGateRun, nil
	}
	return true, nil
}

func nameAttached(events []ledger.Event, name string) (bool, error) {
	found := false
	for _, e := range events {
		if e.Kind != KindAttachmentAdd {
			continue
		}
		var a Attachment
		if err := e.Decode(&a); err != nil {
			return false, err
		}
		if a.Name == name {
			found = true
		}
	}
	return found, nil
}

func newAttachmentCommutes(before []ledger.Event, local ledger.Event) (bool, error) {
	var l Attachment
	if err := local.Decode(&l); err != nil {
		return false, err
	}
	if l.Operator {
		return false, nil
	}
	on, err := nameAttached(before, l.Name)
	if err != nil {
		return false, err
	}
	return !on, nil
}

func isRequestKind(kind string) bool {
	switch kind {
	case KindRequestOpened, KindRequestAmended, KindRequestNoted, KindRequestWithdrawn, KindRequestAnswered, KindRequestActioned, KindRequestAssessed:
		return true
	}
	return false
}

func requestOf(e ledger.Event) (string, error) {
	var p struct {
		Request string `json:"request"`
	}
	if err := e.Decode(&p); err != nil {
		return "", err
	}
	return p.Request, nil
}

func requestCommutes(before []ledger.Event, local, store ledger.Event) (bool, error) {
	l, err := requestOf(local)
	if err != nil {
		return false, err
	}
	if l == "" {
		return false, nil
	}
	if !isRequestKind(store.Kind) {
		return true, nil
	}
	s, err := requestOf(store)
	if err != nil {
		return false, err
	}
	if s != l {
		return true, nil
	}
	return sameRequestCommutes(before, local, store)
}

func standingRequest(before []ledger.Event, id string) (Request, bool) {
	var opened, withdrawn, noted, answers []ledger.Event
	for _, e := range before {
		switch e.Kind {
		case KindRequestOpened:
			opened = append(opened, e)
		case KindRequestWithdrawn:
			withdrawn = append(withdrawn, e)
		case KindRequestNoted:
			noted = append(noted, e)
		case KindRequestAnswered, KindRequestActioned:
			answers = append(answers, e)
		}
	}
	for _, r := range FoldAnswers(FoldRequests(opened, withdrawn, noted), answers) {
		if r.ID == id {
			return r, true
		}
	}
	return Request{}, false
}

func sameRequestCommutes(before []ledger.Event, local, store ledger.Event) (bool, error) {
	switch store.Kind {
	case KindRequestNoted:
		switch local.Kind {
		case KindRequestNoted, KindRequestWithdrawn, KindRequestAnswered:
			return true, nil
		}
	case KindRequestAnswered:
		switch local.Kind {
		case KindRequestNoted:
			return true, nil
		case KindRequestWithdrawn:
			return local.At.After(store.At), nil
		case KindRequestAnswered:
			var l, s RequestAnswered
			if err := local.Decode(&l); err != nil {
				return false, err
			}
			if err := store.Decode(&s); err != nil {
				return false, err
			}
			return l.Option != "" && l.Option == s.Option && l.Proof == AnswerProofTerminal, nil
		case KindRequestActioned:
			var l RequestActioned
			if err := local.Decode(&l); err != nil {
				return false, err
			}
			s, o, ok := decodeAnswered(store)
			if !ok {
				return false, nil
			}
			r, ok := standingRequest(before, l.Request)
			return ok && l.Answer != "" && l.Answer == r.AnsweredEvent && repeatsStanding(r, s, o), nil
		}
	}
	return false, nil
}

func releaseCommutes(local, store ledger.Event) (bool, error) {
	var r SeatRelease
	if err := local.Decode(&r); err != nil {
		return false, err
	}
	var session string
	switch store.Kind {
	case KindSeatBound:
		var s Seat
		if err := store.Decode(&s); err != nil {
			return false, err
		}
		session = s.Session
	case KindSeatReleased:
		var s SeatRelease
		if err := store.Decode(&s); err != nil {
			return false, err
		}
		session = s.Session
	default:
		return true, nil
	}
	return session != r.Session, nil
}

func queueAddCommutes(before []ledger.Event, local, store ledger.Event) (bool, error) {
	var l QueueEntry
	if err := local.Decode(&l); err != nil {
		return false, err
	}
	switch store.Kind {
	case KindSeatBound, KindSeatReleased:
		return true, nil
	case KindQueueAdded:
		var s QueueEntry
		if err := store.Decode(&s); err != nil {
			return false, err
		}
		return s.Item != l.Item || s.Cause == l.Cause, nil
	case KindQueueRemoved:
		var s QueueEntry
		if err := store.Decode(&s); err != nil {
			return false, err
		}
		return s.Item != l.Item, nil
	case KindQueueFired:
		var f QueueFire
		if err := store.Decode(&f); err != nil {
			return false, err
		}
		if slices.Contains(f.Kept, l.Item) || slices.Contains(FoldQueue(before).Explicit, l.Item) {
			return false, nil
		}
		q, err := Fold(before)
		if err != nil {
			return false, err
		}
		return q.Inputs == nil, nil
	}
	return false, nil
}

type queueSettings struct {
	title      string
	inputs     Selection
	hasInputs  bool
	trigger    Trigger
	hasTrigger bool
}

func settingsOf(it Item) queueSettings {
	s := queueSettings{title: it.Title}
	if it.Inputs != nil {
		s.inputs, s.hasInputs = *it.Inputs, true
	}
	if it.Trigger != nil {
		s.trigger, s.hasTrigger = *it.Trigger, true
	}
	return s
}

var rewriteKeys = map[string]bool{"title": true, "inputs": true, "trigger": true, "cause": true}

func settingsRewrite(e ledger.Event) (queueSettings, bool) {
	if e.Kind != KindUpdated || !IsQueueFileEvent(e) {
		return queueSettings{}, false
	}
	var f Fields
	if e.Decode(&f) != nil || f.Title == nil || f.Inputs == nil || f.Trigger == nil {
		return queueSettings{}, false
	}
	var it Item
	f.Apply(&it)
	f.Title, f.Inputs, f.Trigger = nil, nil, nil
	if f != (Fields{}) {
		return queueSettings{}, false
	}
	var keys map[string]json.RawMessage
	if e.Decode(&keys) != nil {
		return queueSettings{}, false
	}
	for k := range keys {
		if !rewriteKeys[k] {
			return queueSettings{}, false
		}
	}
	return settingsOf(it), true
}

func QueueSettingsRewritesOnly(local []ledger.Event, fork int, newer []ledger.Event) bool {
	if len(newer) == 0 || fork < 0 || fork > len(local) {
		return false
	}
	if q, err := Fold(local); err != nil || q.Kind != QueueKind {
		return false
	}
	for _, e := range local[fork:] {
		if e.Kind == KindTransitioned {
			return false
		}
	}
	held := map[queueSettings]bool{}
	var run Item
	for _, e := range local {
		if e.Kind != KindCreated && e.Kind != KindUpdated {
			continue
		}
		var f Fields
		if e.Decode(&f) != nil {
			return false
		}
		f.Apply(&run)
		held[settingsOf(run)] = true
	}
	for _, s := range newer {
		set, ok := settingsRewrite(s)
		if !ok || !held[set] {
			return false
		}
	}
	return true
}
