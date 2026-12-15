package kernel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
	"github.com/bobmcallan/satelle/internal/workflow"
)

func (k *Kernel) OpenRequest(itemID, class, body string, to []string, role, session, actor string) (item.Request, error) {
	r, _, err := k.OpenRequestAssessed(context.Background(), itemID, class, body, to, role, session, actor)
	return r, err
}

func (k *Kernel) OpenRequestAssessed(ctx context.Context, itemID, class, body string, to []string, role, session, actor string) (item.Request, Assessment, error) {
	return k.openAssessed(ctx, itemID, class, body, to, role, session, actor, nil)
}

func (k *Kernel) openAssessed(ctx context.Context, itemID, class, body string, to []string, role, session, actor string, tr *item.RequestTransition) (item.Request, Assessment, error) {
	c, ok := k.RequestClasses[class]
	if !ok {
		return item.Request{}, Assessment{}, k.undeclaredClass(class)
	}
	r, err := k.openRequest(ctx, c, itemID, class, body, to, role, session, actor, tr)
	if err != nil || c.Assess == nil {
		return r, Assessment{}, err
	}
	a := k.assessOpened(ctx, r, c, actor)
	if a.Recorded {
		if after, err := k.Request(r.ID); err == nil {
			r = after
		}
	}
	return r, a, nil
}

func (k *Kernel) openRequest(ctx context.Context, c *workflow.RequestClass, itemID, class, body string, to []string, role, session, actor string, tr *item.RequestTransition) (item.Request, error) {
	if c.DeclaresOptionAnswer() {
		if notJSON, missing := item.OptionBodyMissing(body); len(missing) > 0 {
			return item.Request{}, optionBodyRefusal(class, c.File, notJSON, missing)
		}
	}
	if c.DeclaresAct() {
		if err := actInputError(class, c, body); err != nil {
			return item.Request{}, err
		}
	}
	addressee, err := c.Addressee(to, role)
	if err != nil {
		return item.Request{}, err
	}
	it, err := k.Get(itemID)
	if err != nil {
		return item.Request{}, err
	}
	subject := reviewSubject{Verb: reviewOpening, Item: itemID, ItemTitle: it.Title, Session: session, Addressee: addressee, Text: body}
	if tr == nil && session != "" {
		if err := k.reviewChecks(ctx, c, subject); err != nil {
			return item.Request{}, err
		}
	}
	if c.JudgesReview() {
		if err := k.reviewChange(ctx, c, subject); err != nil {
			return item.Request{}, err
		}
	}
	rows, err := k.Requests()
	if err != nil {
		return item.Request{}, err
	}
	id := item.NewID(item.RequestPrefix)
	for slices.ContainsFunc(rows, func(r item.Request) bool { return r.ID == id }) {
		id = item.NewID(item.RequestPrefix)
	}
	p := item.RequestOpened{Request: id, Class: class, Body: body, Addressee: addressee, State: it.Status, Session: session, ClassTitle: c.Title, Answer: c.AnswerKind(), Accept: c.AcceptedKinds(), AcceptByRisk: c.Accept.KindsByRisk(), Blocks: c.DeclaresBlocking()}
	if tr != nil {
		p.Transition, p.Blocks = tr, true
	}
	if role := addressee.Role(); role != "" {
		p.RoleMembers = slices.Clone(c.Members(role))
	}
	if _, err := k.append(itemID, item.KindRequestOpened, actor, p); err != nil {
		return item.Request{}, err
	}
	return k.Request(id)
}

func (k *Kernel) UnplainRequestFields(class, body string) []item.UnplainField {
	c, ok := k.RequestClasses[class]
	if !ok || !c.DeclaresOptionAnswer() {
		return nil
	}
	return item.UnplainFields(body)
}

func optionBodyRefusal(class, file string, notJSON bool, missing []string) error {
	what := ""
	if notJSON {
		what = "the body is not JSON; "
	}
	return fmt.Errorf("request class %q declares answer = \"option\" (%s), so its body must be the request contract's JSON with a string question and at least one option; %smissing: %s",
		class, file, what, strings.Join(missing, ", "))
}

func (k *Kernel) undeclaredClass(class string) error {
	where := filepath.Join(".satelle", RequestsDir, "<class>.toml")
	names := sortedKeys(k.RequestClasses)
	if len(names) == 0 {
		return fmt.Errorf("request class %q is not declared; no class is declared (%s)", class, where)
	}
	return fmt.Errorf("request class %q is not declared; declared classes: %s (%s)", class, strings.Join(names, ", "), where)
}

func (k *Kernel) WithdrawRequest(id, session, actor string) (item.Request, error) {
	r, err := k.Request(id)
	if err != nil {
		return r, err
	}
	if r.AnsweredAt != nil {
		return r, answeredRefusal(r, "it can no longer be withdrawn")
	}
	if !r.Open() {
		return r, fmt.Errorf("request %s was withdrawn at %s", id, r.WithdrawnAt.UTC().Format(time.RFC3339))
	}
	if _, err := k.append(r.Item, item.KindRequestWithdrawn, actor, item.RequestWithdrawn{Request: id, Session: session}); err != nil {
		return item.Request{}, err
	}
	return k.Request(id)
}

func (k *Kernel) NoteRequest(id, body, session, actor string) (item.Request, error) {
	return k.noteRequest(id, body, session, actor, false)
}

func (k *Kernel) PersonNoteRequest(id, body, session, actor string) (item.Request, error) {
	return k.noteRequest(id, body, session, actor, true)
}

func (k *Kernel) noteRequest(id, body, session, actor string, person bool) (item.Request, error) {
	r, err := k.Request(id)
	if err != nil {
		return r, err
	}
	if r.AnsweredAt != nil {
		return r, answeredRefusal(r, "a note needs an open request")
	}
	if !r.Open() {
		return r, fmt.Errorf("request %s was withdrawn at %s; a note needs an open request", id, r.WithdrawnAt.UTC().Format(time.RFC3339))
	}
	if strings.TrimSpace(body) == "" {
		return r, fmt.Errorf("a note needs a body")
	}
	if person {
		if err := k.personNoteRefusal(r, session); err != nil {
			return r, err
		}
	} else if c := k.RequestClasses[r.Class]; c.JudgesReview() {
		if err := k.reviewChange(context.Background(), c, reviewSubject{Verb: reviewNote, Item: r.Item, Request: r.ID, Session: session, Addressee: r.Addressee, Current: r.Body, Text: body}); err != nil {
			return r, err
		}
	}
	if _, err := k.append(r.Item, item.KindRequestNoted, actor, item.RequestNoted{Request: id, Body: body, Session: session}); err != nil {
		return item.Request{}, err
	}
	return k.Request(id)
}

func (k *Kernel) personNoteRefusal(r item.Request, session string) error {
	if session != "" {
		return fmt.Errorf("a person's own note on request %s is a person's verb: an agent session (%s) may not write it; the person writes it from their own terminal with SATELLE_SESSION unset and no --session, or from the herdr Approvals tab; nothing was appended", r.ID, session)
	}
	if strings.TrimSpace(k.Identity) == "" {
		return errors.New("a person's own note on a request needs a satelle login: run satelle login")
	}
	if k.AddressedTo(r, k.Identity) {
		return nil
	}
	to := r.Addressee.String()
	if role := r.Addressee.Role(); role != "" {
		if c := k.RequestClasses[r.Class]; c != nil {
			to += " (members: " + strings.Join(c.Members(role), ", ") + ")"
		}
	}
	return fmt.Errorf("request %s is addressed to %s; %s is not, so it may not note it as the person addressed; nothing was appended", r.ID, to, k.Identity)
}

func (k *Kernel) AmendRequest(id, body, session, actor string) (item.Request, error) {
	r, err := k.Request(id)
	if err != nil {
		return r, err
	}
	if c, ok := k.RequestClasses[r.Class]; ok && c.DeclaresOptionAnswer() {
		if notJSON, missing := item.OptionBodyMissing(body); len(missing) > 0 {
			return r, optionBodyRefusal(r.Class, c.File, notJSON, missing)
		}
	}
	if c, ok := k.RequestClasses[r.Class]; ok && c.DeclaresAct() {
		if err := actInputError(r.Class, c, body); err != nil {
			return r, err
		}
	}
	if err := amendRefusal(r); err != nil {
		return r, err
	}
	c := k.RequestClasses[r.Class]
	subject := reviewSubject{Verb: reviewAmendment, Item: r.Item, Request: r.ID, Session: session, Addressee: r.Addressee, Current: r.Body, Text: body}
	if session != "" {
		if err := k.reviewChecks(context.Background(), c, subject); err != nil {
			return r, err
		}
	}
	if c.JudgesReview() {
		if err := k.reviewChange(context.Background(), c, subject); err != nil {
			return r, err
		}
	}
	return k.requestAppend(id, item.KindRequestAmended, actor, func(r item.Request) (any, error) {
		if err := amendRefusal(r); err != nil {
			return nil, err
		}
		return item.RequestAmended{Request: id, Body: body, Version: r.BodyVersion + 1, Session: session}, nil
	})
}

func amendRefusal(r item.Request) error {
	if t := r.Transition; t != nil {
		return fmt.Errorf("request %s gates the transition %s -> %s; satelle wrote its body and it cannot be amended; withdraw it and present the transition again", r.ID, t.From, t.To)
	}
	if r.AnsweredAt != nil {
		return answeredRefusal(r, "it can no longer be amended")
	}
	if !r.Open() {
		return fmt.Errorf("request %s was withdrawn at %s; it can no longer be amended", r.ID, stamp(r.WithdrawnAt))
	}
	return nil
}

const requestAppendAttempts = 3

func (k *Kernel) requestAppend(id, kind, actor string, build func(item.Request) (any, error)) (item.Request, error) {
	for range requestAppendAttempts {
		r, err := k.Request(id)
		if err != nil {
			return r, err
		}
		tail, err := k.Ledger.Head(r.Item)
		if err != nil {
			return item.Request{}, err
		}
		if r, err = k.Request(id); err != nil {
			return r, err
		}
		payload, err := build(r)
		if err != nil {
			return r, err
		}
		if k.requestTailHook != nil {
			k.requestTailHook(r.Item)
		}
		if _, err := k.appendAfter(r.Item, kind, actor, tail, payload); err != nil {
			var stale *ledger.StaleTail
			if errors.As(err, &stale) {
				continue
			}
			return item.Request{}, err
		}
		return k.Request(id)
	}
	return item.Request{}, fmt.Errorf("request %s: its item's chain kept moving while it was checked; nothing was appended, try again", id)
}

func (k *Kernel) RequestDetail(id string) (item.RequestDetail, error) {
	r, err := k.Request(id)
	if err != nil {
		return item.RequestDetail{}, err
	}
	evs, err := k.Cache.Events(r.Item, item.KindRequestNoted)
	if err != nil {
		return item.RequestDetail{}, err
	}
	return item.RequestDetail{Request: r, Notes: item.RequestNotes(r, evs)}, nil
}

func (k *Kernel) Request(id string) (item.Request, error) {
	rows, err := k.Requests()
	if err != nil {
		return item.Request{}, err
	}
	if i := slices.IndexFunc(rows, func(r item.Request) bool { return r.ID == id }); i >= 0 {
		return rows[i], nil
	}
	return item.Request{}, fmt.Errorf("no request %s", id)
}

func (k *Kernel) Requests() ([]item.Request, error) {
	if err := k.Cache.Sync(k.Ledger); err != nil {
		return nil, err
	}
	events, err := k.Cache.ChainEvents(item.RequestKinds...)
	if err != nil {
		return nil, err
	}
	rows := item.FoldRegister(events)
	items, err := k.Cache.Items(cache.Query{})
	if err != nil {
		return nil, err
	}
	titles := make(map[string]string, len(items))
	for _, it := range items {
		titles[it.ID] = it.Title
	}
	live, err := k.Cache.Seats("", "")
	if err != nil {
		return nil, err
	}
	seats := map[string]*item.RequestSeat{}
	for _, s := range live {
		seats[s.Item] = &item.RequestSeat{Machine: s.Machine, Location: s.Location, Session: s.Session}
	}
	for i := range rows {
		rows[i].ItemTitle = titles[rows[i].Item]
		rows[i].Seat = seats[rows[i].Item]
		if c, ok := k.RequestClasses[rows[i].Class]; ok {
			rows[i].ClassTitle = c.Title
			rows[i].Act = actRow(c, rows[i].Body)
		}
	}
	return rows, nil
}
