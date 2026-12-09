package item

import (
	"encoding/json"
	"strconv"

	"github.com/bobmcallan/satelle/internal/ledger"
)

type RequestAnswered struct {
	Request   string `json:"request"`
	Option    string `json:"option,omitempty"`
	Body      string `json:"body,omitempty"`
	Comment   string `json:"comment,omitempty"`
	Proof     string `json:"proof"`
	Source    string `json:"source,omitempty"`
	Link      string `json:"link,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
	Session   string `json:"session"`
	Version   int    `json:"version"`

	ActIdentity string `json:"act_identity,omitempty"`
	ActResult   string `json:"act_result,omitempty"`
}

func FoldAnswers(rows []Request, events []ledger.Event) []Request {
	index := make(map[string]int, len(rows))
	for i, r := range rows {
		index[r.ID] = i
	}
	for _, e := range events {
		switch e.Kind {
		case KindRequestAnswered:
			foldAnswer(rows, index, e)
		case KindRequestActioned:
			foldActioned(rows, index, e)
		}
	}
	return rows
}

func foldAnswer(rows []Request, index map[string]int, e ledger.Event) {
	p, o, ok := decodeAnswered(e)
	if !ok {
		return
	}
	i, ok := index[p.Request]
	if !ok {
		return
	}
	r := &rows[i]
	if r.Item != e.Item || repeatsStanding(*r, p, o) {
		return
	}
	switch {
	case r.Status == RequestStatusAnswered:
	case r.Open():
	case r.Status == RequestStatusWithdrawn && r.WithdrawnAt != nil && r.WithdrawnAt.After(e.At):
		r.WithdrawnAt, r.WithdrawnBy = nil, nil
	default:
		return
	}
	at, by := e.At, o.Identity
	if r.firstAnsweredAt == nil {
		r.firstAnsweredAt = &at
	}
	r.Status, r.AnsweredAt, r.AnsweredBy, r.AnsweredOrigin, r.AnsweredEvent = RequestStatusAnswered, &at, &by, &o, e.ID
	r.AnsweredProof = answerProof(p)
	r.AnsweredSource, r.AnsweredLink, r.AnsweredReasoning = p.Source, p.Link, p.Reasoning
	r.AnswerOption, r.AnswerBody, r.AnswerComment = p.Option, p.Body, p.Comment
	r.ActIdentity, r.ActResult = p.ActIdentity, p.ActResult
	v := p.Version
	r.AnswerVersion = &v
}

func answerProof(p RequestAnswered) string {
	if p.Proof == "" {
		return AnswerProofUnverified
	}
	return p.Proof
}

func repeatsStanding(r Request, p RequestAnswered, o RequestOrigin) bool {
	return r.Status == RequestStatusAnswered && r.AnsweredBy != nil && o.Identity == *r.AnsweredBy &&
		p.Option == r.AnswerOption && p.Body == r.AnswerBody && p.Comment == r.AnswerComment &&
		answerProof(p) == r.AnsweredProof &&
		p.ActIdentity == "" && p.ActResult == "" && r.ActIdentity == "" && r.ActResult == ""
}

func foldActioned(rows []Request, index map[string]int, e ledger.Event) {
	p, o, ok := decodeActioned(e)
	if !ok {
		return
	}
	i, ok := index[p.Request]
	if !ok {
		return
	}
	r := &rows[i]
	if r.Item != e.Item || r.Status != RequestStatusAnswered || p.Answer == "" || p.Answer != r.AnsweredEvent {
		return
	}
	at, by := e.At, o.Identity
	r.Status, r.ActionedAt, r.ActionedBy, r.ActionedOrigin = RequestStatusActioned, &at, &by, &o
	r.ActionedEvent, r.ActionedAnswer = e.ID, p.Answer
}

func RequestOptions(body string) []string {
	var b struct {
		Question *string           `json:"question"`
		Options  []json.RawMessage `json:"options"`
	}
	if json.Unmarshal([]byte(body), &b) != nil || b.Question == nil || b.Options == nil {
		return nil
	}
	return optionIDs(b.Options)
}

func OptionBodyMissing(body string) (notJSON bool, missing []string) {
	if !json.Valid([]byte(body)) {
		return true, []string{"question", "options"}
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal([]byte(body), &fields)
	var q *string
	if raw, ok := fields["question"]; !ok || json.Unmarshal(raw, &q) != nil || q == nil {
		missing = append(missing, "question")
	}
	var opts []json.RawMessage
	if raw, ok := fields["options"]; !ok || json.Unmarshal(raw, &opts) != nil || len(optionIDs(opts)) == 0 {
		missing = append(missing, "options")
	}
	return false, missing
}

func optionIDs(entries []json.RawMessage) []string {
	var out []string
	for _, raw := range entries {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			out = append(out, s)
			continue
		}
		var o struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(raw, &o) != nil || len(o.ID) == 0 || string(o.ID) == "null" {
			continue
		}
		if json.Unmarshal(o.ID, &s) == nil {
			out = append(out, s)
			continue
		}
		var n float64
		if json.Unmarshal(o.ID, &n) == nil {
			out = append(out, strconv.FormatFloat(n, 'f', -1, 64))
			continue
		}
		out = append(out, string(o.ID))
	}
	return out
}
