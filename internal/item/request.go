package item

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/ledger"
)

const (
	KindRequestOpened    = "request.opened"
	KindRequestWithdrawn = "request.withdrawn"
)

const (
	RequestStatusOpen      = "open"
	RequestStatusWithdrawn = "withdrawn"
)

const RequestPrefix = "req"

type Addressee struct {
	role       string
	identities []string
}

func RoleAddressee(role string) Addressee { return Addressee{role: role} }

func IdentityAddressee(identities []string) Addressee {
	return Addressee{identities: slices.Clone(identities)}
}

func (a Addressee) Role() string { return a.role }

func (a Addressee) Identities() []string { return slices.Clone(a.identities) }

func (a Addressee) Names(identity string) bool {
	return identity != "" && slices.ContainsFunc(a.identities, func(i string) bool { return strings.EqualFold(i, identity) })
}

func (a Addressee) String() string {
	if a.role != "" {
		return "role:" + a.role
	}
	return strings.Join(a.identities, ",")
}

func (a Addressee) MarshalJSON() ([]byte, error) {
	if a.role != "" {
		return json.Marshal(a.role)
	}
	if a.identities == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(a.identities)
}

func (a *Addressee) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case len(b) > 0 && b[0] == '"':
		var role string
		if err := json.Unmarshal(b, &role); err != nil {
			return err
		}
		*a = Addressee{role: role}
	case len(b) > 0 && b[0] == '[':
		var ids []string
		if err := json.Unmarshal(b, &ids); err != nil {
			return err
		}
		*a = Addressee{identities: ids}
	case string(b) == "null":
		*a = Addressee{}
	default:
		return errors.New("a request's addressee is a list of identities or a role name")
	}
	return nil
}

type RequestOpened struct {
	Request   string    `json:"request"`
	Class     string    `json:"class"`
	Body      string    `json:"body"`
	Addressee Addressee `json:"addressee"`
	State     string    `json:"state"`
	Session   string    `json:"session"`
}

type RequestWithdrawn struct {
	Request string `json:"request"`
	Session string `json:"session"`
}

type RequestOrigin struct {
	Machine   string `json:"machine"`
	Role      string `json:"role"`
	Harness   string `json:"harness"`
	Worktree  string `json:"worktree"`
	Identity  string `json:"identity"`
	Principal string `json:"principal"`
	Session   string `json:"session"`
}

func requestOrigin(o *ledger.Origin, session string) RequestOrigin {
	r := RequestOrigin{Session: session}
	if o != nil {
		r.Machine, r.Role, r.Harness, r.Worktree, r.Identity, r.Principal = o.Machine, o.Role, o.Harness, o.Worktree, o.Identity, o.Principal
	}
	return r
}

type RequestSeat struct {
	Machine  string `json:"machine"`
	Location string `json:"location"`
	Session  string `json:"session"`
}

type Request struct {
	ID           string        `json:"id"`
	Item         string        `json:"item"`
	ItemTitle    string        `json:"item_title"`
	Class        string        `json:"class"`
	Addressee    Addressee     `json:"addressee"`
	State        string        `json:"state"`
	Status       string        `json:"status"`
	Body         string        `json:"body"`
	OpenedAt     time.Time     `json:"opened_at"`
	OpenedBy     string        `json:"opened_by"`
	OpenedOrigin RequestOrigin `json:"opened_origin"`
	OpenedEvent  string        `json:"opened_event"`
	WithdrawnAt  *time.Time    `json:"withdrawn_at,omitempty"`
	WithdrawnBy  *string       `json:"withdrawn_by,omitempty"`
	Seat         *RequestSeat  `json:"seat"`
}

func (r Request) Open() bool { return r.Status == RequestStatusOpen }

func FoldRequests(opened, withdrawn []ledger.Event) []Request {
	var out []Request
	index := map[string]int{}
	for _, e := range opened {
		var p struct {
			RequestOpened
			Origin *ledger.Origin `json:"origin"`
		}
		if e.Kind != KindRequestOpened || e.Decode(&p) != nil || p.Request == "" {
			continue
		}
		if _, dup := index[p.Request]; dup {
			continue
		}
		r := Request{
			ID: p.Request, Item: e.Item, Class: p.Class, Addressee: p.Addressee, State: p.State,
			Status: RequestStatusOpen, Body: p.Body, OpenedAt: e.At, OpenedEvent: e.ID,
			OpenedOrigin: requestOrigin(p.Origin, p.Session),
		}
		r.OpenedBy = r.OpenedOrigin.Identity
		index[p.Request] = len(out)
		out = append(out, r)
	}
	for _, e := range withdrawn {
		var p struct {
			RequestWithdrawn
			Origin *ledger.Origin `json:"origin"`
		}
		if e.Kind != KindRequestWithdrawn || e.Decode(&p) != nil {
			continue
		}
		i, ok := index[p.Request]
		if !ok || !out[i].Open() || out[i].Item != e.Item {
			continue
		}
		at, by := e.At, requestOrigin(p.Origin, "").Identity
		out[i].Status, out[i].WithdrawnAt, out[i].WithdrawnBy = RequestStatusWithdrawn, &at, &by
	}
	return out
}
