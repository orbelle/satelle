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
	KindRequestNoted     = "request.noted"
	KindRequestAnswered  = "request.answered"
	KindRequestAmended   = "request.amended"
	KindRequestActioned  = "request.actioned"
	KindRequestAssessed  = "request.assessed"
)

const (
	RequestStatusOpen      = "open"
	RequestStatusWithdrawn = "withdrawn"
	RequestStatusAnswered  = "answered"
	RequestStatusActioned  = "actioned"
)

const RejectAll = "reject"

const Acknowledge = "ack"

const (
	AnswerProofTerminal    = "terminal"
	AnswerProofUnverified  = "unverified"
	AnswerProofRelayed     = "relayed"
	AnswerProofIndependent = "independent"
)

const (
	AcceptPerson      = "person"
	AcceptRelayed     = "relayed"
	AcceptIndependent = "independent"
)

var AcceptKinds = []string{AcceptPerson, AcceptRelayed, AcceptIndependent}

func AcceptsKind(r Request, kind string) bool { return slices.Contains(r.Accept, kind) }

const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

var Risks = []string{RiskLow, RiskMedium, RiskHigh}

func RiskRank(risk string) int { return slices.Index(Risks, risk) }

const (
	AssessedByGate   = "gate"
	AssessedByRaise  = "raise"
	AssessedByPerson = "person"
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
	Request     string    `json:"request"`
	Class       string    `json:"class"`
	Body        string    `json:"body"`
	Addressee   Addressee `json:"addressee"`
	State       string    `json:"state"`
	Session     string    `json:"session"`
	RoleMembers []string  `json:"role_members,omitempty"`
	ClassTitle  string    `json:"class_title"`
	Answer      string    `json:"answer"`
	Accept      []string  `json:"accept,omitempty"`
	Blocks      bool      `json:"blocks,omitempty"`

	AcceptByRisk map[string][]string `json:"accept_by_risk,omitempty"`
	Transition   *RequestTransition  `json:"transition,omitempty"`
}

type RequestTransition struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type RequestAssessed struct {
	Request string   `json:"request"`
	Risk    string   `json:"risk"`
	Reason  string   `json:"reason"`
	By      string   `json:"by"`
	Session string   `json:"session"`
	Binding string   `json:"binding,omitempty"`
	Skill   string   `json:"skill,omitempty"`
	Model   string   `json:"model,omitempty"`
	Accept  []string `json:"accept"`
}

type RequestWithdrawn struct {
	Request string `json:"request"`
	Session string `json:"session"`
}

type RequestNoted struct {
	Request string `json:"request"`
	Body    string `json:"body"`
	Session string `json:"session"`
}

type RequestAmended struct {
	Request string `json:"request"`
	Body    string `json:"body"`
	Version int    `json:"version"`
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
	ID           string             `json:"id"`
	Item         string             `json:"item"`
	ItemTitle    string             `json:"item_title"`
	Class        string             `json:"class"`
	ClassTitle   string             `json:"class_title"`
	Addressee    Addressee          `json:"addressee"`
	State        string             `json:"state"`
	Accept       []string           `json:"accept"`
	Blocks       bool               `json:"blocks"`
	Transition   *RequestTransition `json:"transition,omitempty"`
	Risk         string             `json:"risk,omitempty"`
	RiskReason   string             `json:"risk_reason,omitempty"`
	RiskBy       string             `json:"risk_by,omitempty"`
	Status       string             `json:"status"`
	Body         string             `json:"body"`
	AmendedAt    *time.Time         `json:"amended_at,omitempty"`
	Amendments   int                `json:"amendments"`
	BodyVersion  int                `json:"body_version"`
	OpenedAt     time.Time          `json:"opened_at"`
	OpenedBy     string             `json:"opened_by"`
	OpenedOrigin RequestOrigin      `json:"opened_origin"`
	OpenedEvent  string             `json:"opened_event"`
	WithdrawnAt  *time.Time         `json:"withdrawn_at,omitempty"`
	WithdrawnBy  *string            `json:"withdrawn_by,omitempty"`
	Seat         *RequestSeat       `json:"seat"`
	Notes        int                `json:"notes"`
	LastNoteBy   *string            `json:"last_note_by,omitempty"`
	LastNoteAt   *time.Time         `json:"last_note_at,omitempty"`

	AnsweredAt        *time.Time     `json:"answered_at,omitempty"`
	AnsweredBy        *string        `json:"answered_by,omitempty"`
	AnsweredOrigin    *RequestOrigin `json:"answered_origin,omitempty"`
	AnsweredEvent     string         `json:"answered_event,omitempty"`
	AnsweredProof     string         `json:"answered_proof,omitempty"`
	AnsweredSource    string         `json:"answered_source,omitempty"`
	AnsweredLink      string         `json:"answered_link,omitempty"`
	AnsweredReasoning string         `json:"answered_reasoning,omitempty"`
	AnswerOption      string         `json:"answer_option,omitempty"`
	AnswerBody        string         `json:"answer_body,omitempty"`
	AnswerComment     string         `json:"answer_comment,omitempty"`
	AnswerVersion     *int           `json:"answer_version,omitempty"`

	ActionedAt     *time.Time     `json:"actioned_at,omitempty"`
	ActionedBy     *string        `json:"actioned_by,omitempty"`
	ActionedOrigin *RequestOrigin `json:"actioned_origin,omitempty"`
	ActionedEvent  string         `json:"actioned_event,omitempty"`
	ActionedAnswer string         `json:"actioned_answer,omitempty"`

	Act          *RequestAct `json:"act,omitempty"`
	ActIdentity  string      `json:"act_identity,omitempty"`
	ActResult    string      `json:"act_result,omitempty"`
	acceptByRisk map[string][]string

	firstAnsweredAt *time.Time
}

func (r Request) Open() bool { return r.Status == RequestStatusOpen }

func (r Request) Holds() bool { return r.Open() && r.Blocks }

func (r Request) PerRisk() bool {
	for _, risk := range Risks {
		if len(r.acceptByRisk[risk]) == 0 {
			return false
		}
	}
	return true
}

func (r Request) KindsForRisk(risk string) ([]string, bool) {
	kinds, ok := r.acceptByRisk[risk]
	if !ok || !r.PerRisk() {
		return nil, false
	}
	return slices.Clone(kinds), true
}

func (r Request) CurrentRisk() string {
	switch {
	case !r.PerRisk():
		return ""
	case r.Risk != "":
		return r.Risk
	}
	return RiskHigh
}

type RequestNote struct {
	Event  string        `json:"event"`
	At     time.Time     `json:"at"`
	By     string        `json:"by"`
	Body   string        `json:"body"`
	Origin RequestOrigin `json:"origin"`
}

type RequestDetail struct {
	Request
	Notes []RequestNote `json:"notes"`
}

func decodeNote(e ledger.Event) (string, RequestNote, bool) {
	var p struct {
		RequestNoted
		Origin *ledger.Origin `json:"origin"`
	}
	if e.Kind != KindRequestNoted || e.Decode(&p) != nil || p.Request == "" {
		return "", RequestNote{}, false
	}
	o := requestOrigin(p.Origin, p.Session)
	return p.Request, RequestNote{Event: e.ID, At: e.At, By: o.Identity, Body: p.Body, Origin: o}, true
}

func decodeAnswered(e ledger.Event) (RequestAnswered, RequestOrigin, bool) {
	var p struct {
		RequestAnswered
		Origin *ledger.Origin `json:"origin"`
	}
	if e.Kind != KindRequestAnswered || e.Decode(&p) != nil || p.Request == "" {
		return RequestAnswered{}, RequestOrigin{}, false
	}
	return p.RequestAnswered, requestOrigin(p.Origin, p.Session), true
}

func decodeActioned(e ledger.Event) (RequestActioned, RequestOrigin, bool) {
	var p struct {
		RequestActioned
		Origin *ledger.Origin `json:"origin"`
	}
	if e.Kind != KindRequestActioned || e.Decode(&p) != nil || p.Request == "" {
		return RequestActioned{}, RequestOrigin{}, false
	}
	return p.RequestActioned, requestOrigin(p.Origin, p.Session), true
}

func RequestNotes(r Request, noted []ledger.Event) []RequestNote {
	out := []RequestNote{}
	for _, e := range noted {
		if id, n, ok := decodeNote(e); ok && id == r.ID && e.Item == r.Item {
			out = append(out, n)
		}
	}
	return out
}

func FoldRequests(opened, withdrawn, noted []ledger.Event) []Request {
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
		r.Accept = p.Accept
		r.Blocks = p.Blocks
		r.Transition = p.Transition
		r.acceptByRisk = p.AcceptByRisk
		if high, ok := r.KindsForRisk(RiskHigh); ok {
			r.Accept = high
		}
		if len(r.Accept) == 0 {
			r.Accept = []string{AcceptPerson}
		}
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
	for _, e := range noted {
		id, n, ok := decodeNote(e)
		if !ok {
			continue
		}
		i, ok := index[id]
		if !ok || out[i].Item != e.Item {
			continue
		}
		at, by := n.At, n.By
		out[i].Notes++
		out[i].LastNoteBy, out[i].LastNoteAt = &by, &at
	}
	return out
}
