package kernel

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/cache"
	"github.com/bobmcallan/satelle/internal/item"
)

func (k *Kernel) OpenRequest(itemID, class, body string, to []string, role, session, actor string) (item.Request, error) {
	c, ok := k.RequestClasses[class]
	if !ok {
		return item.Request{}, k.undeclaredClass(class)
	}
	if c.DeclaresOptionAnswer() {
		if notJSON, missing := item.OptionBodyMissing(body); len(missing) > 0 {
			return item.Request{}, optionBodyRefusal(class, c.File, notJSON, missing)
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
	rows, err := k.Requests()
	if err != nil {
		return item.Request{}, err
	}
	id := item.NewID(item.RequestPrefix)
	for slices.ContainsFunc(rows, func(r item.Request) bool { return r.ID == id }) {
		id = item.NewID(item.RequestPrefix)
	}
	p := item.RequestOpened{Request: id, Class: class, Body: body, Addressee: addressee, State: it.Status, Session: session}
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
	if r.Status == item.RequestStatusAnswered {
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
	r, err := k.Request(id)
	if err != nil {
		return r, err
	}
	if r.Status == item.RequestStatusAnswered {
		return r, answeredRefusal(r, "a note needs an open request")
	}
	if !r.Open() {
		return r, fmt.Errorf("request %s was withdrawn at %s; a note needs an open request", id, r.WithdrawnAt.UTC().Format(time.RFC3339))
	}
	if strings.TrimSpace(body) == "" {
		return r, fmt.Errorf("a note needs a body")
	}
	if _, err := k.append(r.Item, item.KindRequestNoted, actor, item.RequestNoted{Request: id, Body: body, Session: session}); err != nil {
		return item.Request{}, err
	}
	return k.Request(id)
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
	opened, err := k.Cache.Events("", item.KindRequestOpened)
	if err != nil {
		return nil, err
	}
	withdrawn, err := k.Cache.Events("", item.KindRequestWithdrawn)
	if err != nil {
		return nil, err
	}
	noted, err := k.Cache.Events("", item.KindRequestNoted)
	if err != nil {
		return nil, err
	}
	answered, err := k.Cache.Events("", item.KindRequestAnswered)
	if err != nil {
		return nil, err
	}
	rows := item.FoldAnswers(item.FoldRequests(opened, withdrawn, noted), answered)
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
		}
	}
	slices.SortStableFunc(rows, func(a, b item.Request) int {
		return cmp.Or(a.OpenedAt.Compare(b.OpenedAt), strings.Compare(a.ID, b.ID))
	})
	return rows, nil
}
